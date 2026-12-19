package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"
)

// A request transitions from pending to approved to leased. Changing the
// approved endpoint, registration or PIN invalidates all three states, even
// when made by a separate local administration process.
const accessSchema = `
CREATE TABLE access_requests (
 id TEXT PRIMARY KEY, device_id TEXT NOT NULL REFERENCES devices(id),
 session_id TEXT REFERENCES sessions(id) ON DELETE CASCADE,
 lease_id TEXT UNIQUE, expires_at INTEGER NOT NULL, started INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX access_device ON access_requests(device_id,expires_at);
CREATE INDEX access_session ON access_requests(session_id);
CREATE INDEX access_expiry ON access_requests(expires_at);
CREATE TRIGGER invalidate_access AFTER UPDATE OF host,port,pin_version,revoked,pending_host ON devices
WHEN NEW.host<>OLD.host OR NEW.port<>OLD.port OR NEW.pin_version<>OLD.pin_version
 OR NEW.revoked<>OLD.revoked OR NEW.pending_host<>OLD.pending_host
BEGIN
 DELETE FROM access_requests WHERE device_id=NEW.id;
END;
CREATE TRIGGER audit_lease_removal AFTER DELETE ON access_requests WHEN OLD.lease_id IS NOT NULL
BEGIN
 INSERT INTO audit_events(kind,created_at,device_id,session_id)
 VALUES(CASE WHEN OLD.expires_at<=unixepoch() THEN 'lease_expired' ELSE 'lease_revoked' END,unixepoch(),OLD.device_id,OLD.session_id);
END;
PRAGMA user_version=4;
`

const accessTTL = 120

func accessAction(action string) bool {
	switch action {
	case "access-requests", "redeem", "renew", "started", "end":
		return true
	}
	return false
}

func accessEvent(ctx context.Context, tx *sql.Tx, deviceID, sessionID, kind string, now int64) error {
	_, err := tx.ExecContext(ctx, "INSERT INTO audit_events(device_id,session_id,kind,created_at) VALUES(?,?,?,?)", deviceID, sessionID, kind, now)
	return err
}

func hostAccess(ctx context.Context, tx *sql.Tx, id, action string, body []byte, now int64) (int, any, error) {
	invalid := problem(400, "invalid_body")
	denied := problem(403, "access_denied")
	d, err := scanDevice(tx.QueryRowContext(ctx, publicDeviceSQL+" WHERE id=?", id), now)
	if err != nil {
		return 0, nil, err
	}
	if d.Revoked {
		return 0, nil, problem(403, "device_revoked")
	}
	if !d.PINSet {
		return 0, nil, denied
	}

	if action == "access-requests" {
		var in struct {
			Host string `json:"host"`
			Port int    `json:"port"`
		}
		if !decodeDeviceBody(body, &in) {
			return 0, nil, invalid
		}
		if d.Host != in.Host || d.Port != in.Port || d.PendingHost != "" {
			return 0, nil, denied
		}
		var count int
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM access_requests WHERE device_id=? AND expires_at>?", id, now).Scan(&count); err != nil {
			return 0, nil, err
		}
		if count >= 64 {
			return 0, nil, problem(429, "rate_limited")
		}
		requestID := rand.Text()
		_, err := tx.ExecContext(ctx, "INSERT INTO access_requests(id,device_id,expires_at) VALUES(?,?,?)", requestID, id, now+accessTTL)
		if err != nil {
			return 0, nil, err
		}
		return 200, map[string]any{"id": requestID, "expiresAt": now + accessTTL}, deviceEvent(ctx, tx, id, "access_requested", now)
	}

	var leaseID, sessionID, requestID, reason string
	if action == "redeem" {
		var in struct {
			RequestID string `json:"requestId"`
		}
		if !decodeDeviceBody(body, &in) || in.RequestID == "" {
			return 0, nil, invalid
		}
		requestID = in.RequestID
	} else {
		var in struct {
			LeaseID string `json:"leaseId"`
			Reason  string `json:"reason"`
		}
		if !decodeDeviceBody(body, &in) || in.LeaseID == "" || len(in.Reason) > 64 || action != "end" && in.Reason != "" {
			return 0, nil, invalid
		}
		leaseID, reason = in.LeaseID, in.Reason
	}
	var sessionExpiry int64
	var started bool
	err = tx.QueryRowContext(ctx, `SELECT a.id,coalesce(a.session_id,''),coalesce(s.expires_at,0),a.started
 FROM access_requests a LEFT JOIN sessions s ON a.session_id=s.id
 WHERE a.device_id=? AND a.expires_at>? AND
 ((a.id=? AND a.lease_id IS NULL) OR a.lease_id=?)`, id, now, requestID, leaseID).Scan(&requestID, &sessionID, &sessionExpiry, &started)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil, denied
	}
	if err != nil {
		return 0, nil, err
	}
	if sessionID == "" {
		return 202, map[string]bool{"pending": true}, nil
	}
	if sessionExpiry <= now {
		return 0, nil, denied
	}
	switch action {
	case "redeem", "renew":
		expires := min(now+accessTTL, sessionExpiry)
		if action == "redeem" {
			leaseID = rand.Text()
			if err = accessEvent(ctx, tx, id, sessionID, "lease_issued", now); err != nil {
				return 0, nil, err
			}
		}
		_, err = tx.ExecContext(ctx, "UPDATE access_requests SET lease_id=?,expires_at=? WHERE id=?", leaseID, expires, requestID)
		return 200, map[string]any{"leaseId": leaseID, "expiresAt": expires}, err
	case "started":
		if started {
			// A signed retry after a lost response must not duplicate the event.
			return 200, struct{}{}, nil
		}
		if _, err = tx.ExecContext(ctx, "UPDATE access_requests SET started=1 WHERE id=?", requestID); err != nil {
			return 0, nil, err
		}
		return 200, struct{}{}, accessEvent(ctx, tx, id, sessionID, "session_started", now)
	default:
		switch reason {
		case "closed", "expired", "revoked", "failed", "test", "cancelled", "disconnected":
		default:
			reason = "closed"
		}
		// An explicit end carries a reason instead of the invalidation trigger.
		if _, err = tx.ExecContext(ctx, "UPDATE access_requests SET lease_id=NULL WHERE id=?", requestID); err != nil {
			return 0, nil, err
		}
		if _, err = tx.ExecContext(ctx, "DELETE FROM access_requests WHERE id=?", requestID); err != nil {
			return 0, nil, err
		}
		return 200, struct{}{}, accessEvent(ctx, tx, id, sessionID, "lease_ended_"+reason, now)
	}
}

func (a *api) portalAccess(w http.ResponseWriter, r *http.Request, s session, requestID string) {
	var input struct {
		PIN string `json:"pin"`
	}
	if r.Method == "POST" {
		if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
			fail(w, 415, "json_required")
			return
		}
		data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1024))
		if err != nil || !decodeDeviceBody(data, &input) || !validPIN.MatchString(input.PIN) {
			fail(w, 400, "invalid_pin")
			return
		}
	}
	ctx := r.Context()
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		unavailable(w)
		return
	}
	defer tx.Rollback()
	now := a.now().Unix()
	var id, name, host string
	var port int
	var expires int64
	var salt, hash []byte
	err = tx.QueryRowContext(ctx, `SELECT d.id,d.name,d.host,d.port,d.pin_salt,d.pin_hash,a.expires_at
 FROM access_requests a JOIN devices d ON a.device_id=d.id JOIN sessions s ON s.id=?
 WHERE a.id=? AND a.session_id IS NULL AND a.expires_at>? AND s.expires_at>?
 AND d.mode='tailscale' AND d.revoked=0 AND d.pin_hash IS NOT NULL AND d.pending_host=''`, s.ID, requestID, now, now).Scan(&id, &name, &host, &port, &salt, &hash, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		fail(w, 403, "access_denied")
		return
	}
	if err != nil {
		unavailable(w)
		return
	}
	if r.Method == "GET" {
		reply(w, 200, map[string]any{"id": requestID, "name": name, "host": host, "port": port, "expiresAt": expires})
		return
	}
	for _, source := range []string{r.RemoteAddr, "device-" + id} {
		if wait := a.approvalAttempts.allow(source, now); wait > 0 {
			w.Header().Set("Retry-After", strconv.FormatInt(wait, 10))
			fail(w, 429, "rate_limited")
			return
		}
	}
	if subtle.ConstantTimeCompare(pinDigest(input.PIN, salt), hash) != 1 {
		if accessEvent(ctx, tx, id, s.ID, "access_invalid_pin", now) != nil || tx.Commit() != nil {
			unavailable(w)
			return
		}
		fail(w, 403, "invalid_pin")
		return
	}
	now = a.now().Unix()
	if now >= expires || now >= s.Expires {
		fail(w, 403, "access_denied")
		return
	}
	if _, err = tx.ExecContext(ctx, "UPDATE access_requests SET session_id=? WHERE id=?", s.ID, requestID); err != nil || accessEvent(ctx, tx, id, s.ID, "access_approved", now) != nil || tx.Commit() != nil {
		unavailable(w)
		return
	}
	reply(w, 200, struct{}{})
}
