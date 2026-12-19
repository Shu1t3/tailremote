package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/crypto/argon2"
)

var platforms = []string{"macos", "windows", "linux"}

const devicePath = "/api/v1/devices"

type deviceReport struct {
	Host    string `json:"host"`
	Port    int    `json:"port"`
	Version string `json:"version"`
}

type enrollment struct {
	deviceReport
	Name      string `json:"name"`
	Platform  string `json:"platform"`
	PublicKey string `json:"publicKey"`
	Secret    string `json:"secret"`
}

type pinChange struct {
	PIN          string `json:"pin"`
	Confirmation string `json:"confirmation"`
	Current      string `json:"currentPin"`
}

var validNonce = regexp.MustCompile(`^[a-zA-Z0-9_-]{16,128}$`)
var validPIN = regexp.MustCompile(`^[0-9]{6}$`)

func deviceRoute(path string) (id, action, allowed string) {
	if path == devicePath {
		return "", "register", "GET, POST"
	}
	rest, ok := strings.CutPrefix(path, devicePath+"/")
	id, action, _ = strings.Cut(rest, "/")
	if ok && id != "" && len(id) <= 128 && (action == "heartbeat" || action == "pin" || action == "revoke" || accessAction(action)) {
		return id, action, "POST"
	}
	return "", "", ""
}

func decodeDeviceBody(data []byte, to any) bool {
	data = bytes.TrimSpace(data)
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	return len(data) > 0 && data[0] == '{' && d.Decode(to) == nil && d.Decode(new(any)) == io.EOF
}

func (a *api) devicePost(w http.ResponseWriter, r *http.Request, id, action string) {
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		fail(w, 415, "json_required")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 16384))
	if err != nil {
		fail(w, 400, "invalid_body")
		return
	}
	now := a.now().Unix()
	ctx := r.Context()
	var in enrollment
	var pin pinChange
	var key []byte
	switch action {
	case "register":
		if wait := a.attempts.allow(r.RemoteAddr, now); wait > 0 {
			w.Header().Set("Retry-After", strconv.FormatInt(wait, 10))
			fail(w, 429, "rate_limited")
			return
		}
		if !decodeDeviceBody(body, &in) {
			fail(w, 400, "invalid_body")
			return
		}
		key, err = base64.StdEncoding.DecodeString(in.PublicKey)
		if err != nil || len(key) != ed25519.PublicKeySize || subtle.ConstantTimeCompare(digest(in.Secret), a.secret) != 1 {
			fail(w, 401, "unauthorized")
			return
		}
		in.Name = strings.TrimSpace(in.Name)
		if !validText(in.Name, 100) || !slices.Contains(platforms, in.Platform) {
			fail(w, 400, "invalid_body")
			return
		}
	case "heartbeat":
		if !decodeDeviceBody(body, &in.deviceReport) {
			fail(w, 400, "invalid_body")
			return
		}
	case "pin":
		if !decodeDeviceBody(body, &pin) {
			fail(w, 400, "invalid_body")
			return
		}
	case "revoke":
		if !decodeDeviceBody(body, &struct{}{}) {
			fail(w, 400, "invalid_body")
			return
		}
	}
	if action == "register" || action == "heartbeat" {
		in.Host = strings.ToLower(in.Host)
		if !validEndpoint(in.Host, in.Port) || !validText(in.Version, 80) {
			fail(w, 400, "invalid_address")
			return
		}
	}
	if id != "" {
		err = a.db.QueryRowContext(ctx, "SELECT public_key FROM devices WHERE id=?", id).Scan(&key)
		if errors.Is(err, sql.ErrNoRows) {
			fail(w, 401, "unauthorized")
			return
		}
		if err != nil {
			unavailable(w)
			return
		}
	}
	if err = authenticateDevice(r, a.db, key, body, now); err != nil {
		reportBookError(w, err)
		return
	}
	if action == "pin" {
		for _, source := range []string{r.RemoteAddr, "device-" + id} {
			if wait := a.pinAttempts.allow(source, now); wait > 0 {
				w.Header().Set("Retry-After", strconv.FormatInt(wait, 10))
				fail(w, 429, "rate_limited")
				return
			}
		}
	}
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		unavailable(w)
		return
	}
	defer tx.Rollback()
	if accessAction(action) {
		status, result, err := hostAccess(ctx, tx, id, action, body, a.now().Unix())
		if err != nil {
			var p bookProblem
			if errors.As(err, &p) && p.status == 403 {
				tx.Rollback()
				if deviceEvent(ctx, a.db, id, action+"_"+p.code, now) != nil {
					unavailable(w)
					return
				}
			}
			reportBookError(w, err)
			return
		}
		if err = tx.Commit(); err != nil {
			unavailable(w)
			return
		}
		reply(w, status, result)
		return
	}
	status := 200
	if id != "" {
		var revoked bool
		if err = tx.QueryRowContext(ctx, "SELECT revoked FROM devices WHERE id=?", id).Scan(&revoked); err != nil {
			unavailable(w)
			return
		}
		if revoked {
			fail(w, 403, "device_revoked")
			return
		}
	}
	switch action {
	case "register":
		id, status, err = enroll(ctx, tx, key, in, now)
	case "heartbeat":
		err = heartbeat(ctx, tx, id, in.deviceReport, now)
	case "pin":
		err = assignPIN(ctx, tx, id, pin, now)
	case "revoke":
		err = revokeDevice(ctx, tx, id, now)
	}
	if err != nil {
		reportBookError(w, err)
		return
	}
	device, err := scanDevice(tx.QueryRowContext(ctx, publicDeviceSQL+" WHERE id=?", id), now)
	if err != nil || tx.Commit() != nil {
		unavailable(w)
		return
	}
	reply(w, status, device)
}

// Verify the exact bytes sent, never a re-encoded object. Commit the nonce
// independently so a rejected PIN change cannot be replayed after a reset.
func authenticateDevice(r *http.Request, db *sql.DB, key, body []byte, now int64) error {
	ts, nonce := r.Header.Get("X-Device-Time"), r.Header.Get("X-Device-Nonce")
	sent, err := strconv.ParseInt(ts, 10, 64)
	denied := problem(401, "unauthorized")
	if err != nil || sent < now-120 || sent > now+120 || !validNonce.MatchString(nonce) || len(key) != ed25519.PublicKeySize {
		return denied
	}
	sig, err := base64.StdEncoding.DecodeString(r.Header.Get("X-Device-Signature"))
	message := []byte(r.Method + "\n" + r.URL.Path + "\n" + ts + "\n" + nonce + "\n")
	if err != nil || !ed25519.Verify(key, append(message, body...), sig) {
		return denied
	}
	ctx := r.Context()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "DELETE FROM device_nonces WHERE expires<?", now); err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, "INSERT INTO device_nonces(key,nonce,expires) VALUES(?,?,?) ON CONFLICT DO NOTHING", key, nonce, sent+120)
	if err != nil {
		return err
	}
	if count, err := result.RowsAffected(); err != nil || count != 1 {
		return denied
	}
	return tx.Commit()
}

func pinDigest(pin string, salt []byte) []byte {
	return argon2.IDKey([]byte(pin), salt, 3, 64*1024, 1, 32)
}

func assignPIN(ctx context.Context, tx *sql.Tx, id string, in pinChange, now int64) error {
	if !validPIN.MatchString(in.PIN) || in.Confirmation != in.PIN {
		return problem(400, "invalid_pin")
	}
	var old, salt []byte
	if err := tx.QueryRowContext(ctx, "SELECT pin_hash,pin_salt FROM devices WHERE id=?", id).Scan(&old, &salt); err != nil {
		return err
	}
	kind := "pin_set"
	if old != nil {
		if in.Current == "" {
			return problem(409, "pin_already_set")
		}
		if !validPIN.MatchString(in.Current) || subtle.ConstantTimeCompare(pinDigest(in.Current, salt), old) != 1 {
			return problem(401, "unauthorized")
		}
		kind = "pin_changed"
	} else if in.Current != "" {
		return problem(409, "pin_not_set")
	}
	salt = make([]byte, 16)
	rand.Read(salt)
	if _, err := tx.ExecContext(ctx, "UPDATE devices SET pin_salt=?,pin_hash=?,pin_version=pin_version+1 WHERE id=?", salt, pinDigest(in.PIN, salt), id); err != nil {
		return err
	}
	return deviceEvent(ctx, tx, id, kind, now)
}
