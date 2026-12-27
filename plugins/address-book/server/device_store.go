package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

const heartbeatTTL = 90

const deviceSchema = `
CREATE TABLE devices (
 id TEXT PRIMARY KEY, public_key BLOB NOT NULL UNIQUE,
 name TEXT NOT NULL, host TEXT NOT NULL, port INTEGER NOT NULL,
 platform TEXT NOT NULL, version TEXT NOT NULL, last_seen INTEGER NOT NULL,
 pending_host TEXT NOT NULL DEFAULT '', pending_port INTEGER NOT NULL DEFAULT 0,
 revoked INTEGER NOT NULL DEFAULT 0, released INTEGER NOT NULL DEFAULT 0,
 pin_salt BLOB, pin_hash BLOB, pin_version INTEGER NOT NULL DEFAULT 0
);
CREATE UNIQUE INDEX device_address ON devices(host,port) WHERE released=0;
CREATE TABLE device_nonces (
 key BLOB NOT NULL, nonce TEXT NOT NULL, expires INTEGER NOT NULL,
 PRIMARY KEY(key,nonce)
) WITHOUT ROWID;
CREATE INDEX nonce_expiry ON device_nonces(expires);
ALTER TABLE audit_events ADD COLUMN device_id TEXT NOT NULL DEFAULT '';
PRAGMA user_version=3;
`

type registeredDevice struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Host        string `json:"host"`
	Port        int    `json:"port"`
	Platform    string `json:"platform"`
	Version     string `json:"version"`
	LastSeen    int64  `json:"lastSeen"`
	PendingHost string `json:"pendingHost,omitempty"`
	PendingPort int    `json:"pendingPort,omitempty"`
	PINSet      bool   `json:"pinSet"`
	Revoked     bool   `json:"revoked"`
	Online      bool   `json:"online"`
}

const publicDeviceSQL = `SELECT id,name,coalesce(host,''),coalesce(port,0),platform,version,last_seen,pending_host,pending_port,pin_hash IS NOT NULL,revoked FROM devices`

func scanDevice(row interface{ Scan(...any) error }, now int64) (registeredDevice, error) {
	var d registeredDevice
	err := row.Scan(&d.ID, &d.Name, &d.Host, &d.Port, &d.Platform, &d.Version, &d.LastSeen, &d.PendingHost, &d.PendingPort, &d.PINSet, &d.Revoked)
	d.Online = !d.Revoked && d.LastSeen > 0 && d.LastSeen > now-heartbeatTTL
	return d, err
}

func listDevices(ctx context.Context, db *sql.DB, now int64) ([]registeredDevice, error) {
	rows, err := db.QueryContext(ctx, publicDeviceSQL+" WHERE mode='tailscale' ORDER BY name,id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	devices := []registeredDevice{}
	for rows.Next() {
		d, err := scanDevice(rows, now)
		if err != nil {
			return nil, err
		}
		devices = append(devices, d)
	}
	return devices, rows.Err()
}

func deviceEvent(ctx context.Context, tx executor, id, kind string, now int64) error {
	_, err := tx.ExecContext(ctx, "INSERT INTO audit_events(kind,created_at,device_id) VALUES(?,?,?)", kind, now, id)
	return err
}

func validEndpoint(host string, port int) bool {
	return port > 0 && port <= 65535 && strings.HasSuffix(host, ".ts.net") && validHost(host)
}

func addressAvailable(ctx context.Context, tx *sql.Tx, host string, port int) error {
	var inUse bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM devices WHERE host=? AND port=? AND released=0)", host, port).Scan(&inUse); err != nil {
		return err
	}
	if inUse {
		return problem(409, "address_in_use")
	}
	return nil
}

// Registration and the first book link commit together. Retrying with the
// same key never recreates a deleted link or resets the PIN.
func enroll(ctx context.Context, tx *sql.Tx, key []byte, in enrollment, mode string, now int64) (string, int, error) {
	var id, storedMode string
	var revoked bool
	err := tx.QueryRowContext(ctx, "SELECT id,revoked,mode FROM devices WHERE public_key=?", key).Scan(&id, &revoked, &storedMode)
	if err == nil {
		if revoked {
			return "", 0, problem(403, "device_revoked")
		}
		if mode != storedMode {
			return "", 0, problem(409, "mode_conflict")
		}
		if mode == serverMode {
			_, err = tx.ExecContext(ctx, "UPDATE devices SET version=? WHERE id=?", in.Version, id)
			return id, 200, err
		}
		return id, 200, heartbeat(ctx, tx, id, in.deviceReport, now)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", 0, err
	}
	publicID, err := newPublicID(ctx, tx)
	if err != nil {
		return "", 0, err
	}
	id = rand.Text()
	link := entryDetails{DeviceID: id, Tags: []string{}}
	var host, port any
	var lastSeen int64
	switch mode {
	case legacyMode:
		if err = addressAvailable(ctx, tx, in.Host, in.Port); err != nil {
			return "", 0, err
		}
		link.Scheme, link.Host, link.Port = "https", in.Host, in.Port
		host, port, lastSeen = in.Host, in.Port, now
	case serverMode:
		link.PublicID = publicID
	default:
		return "", 0, problem(400, "invalid_mode")
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO devices(id,public_id,mode,public_key,name,host,port,platform,version,last_seen)
 VALUES(?,?,?,?,?,?,?,?,?,?)`, id, publicID, mode, key, in.Name, host, port, in.Platform, in.Version, lastSeen)
	if err != nil {
		return "", 0, err
	}
	details, err := json.Marshal(link)
	if err != nil {
		return "", 0, err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO book_items(id,kind,name,details) VALUES(?,'entries',?,?)", rand.Text(), in.Name, string(details)); err != nil {
		return "", 0, err
	}
	if err = trimChanges(ctx, tx); err != nil {
		return "", 0, err
	}
	return id, 201, deviceEvent(ctx, tx, id, "device_registered", now)
}

func heartbeat(ctx context.Context, tx *sql.Tx, id string, in deviceReport, now int64) error {
	// A changed DNS name is a proposal only. The source IP is never an identifier.
	_, err := tx.ExecContext(ctx, `UPDATE devices SET last_seen=?,version=?,
 pending_host=CASE WHEN host=? AND port=? THEN '' ELSE ? END,
 pending_port=CASE WHEN host=? AND port=? THEN 0 ELSE ? END WHERE id=? AND revoked=0`,
		now, in.Version, in.Host, in.Port, in.Host, in.Host, in.Port, in.Port, id)
	return err
}

// Book links have independent names, folders and notes, but their endpoint
// can only be changed through the local administrator command.
func checkDeviceLink(ctx context.Context, tx *sql.Tx, item *bookItem, previous string) error {
	var d, old entryDetails
	if err := json.Unmarshal([]byte(item.details), &d); err != nil {
		return err
	}
	if previous != "" {
		if err := json.Unmarshal([]byte(previous), &old); err != nil {
			return err
		}
		if d.DeviceID != "" && d.DeviceID != old.DeviceID {
			return problem(409, "device_link_locked")
		}
		d.DeviceID = old.DeviceID
		if old.PublicID != "" {
			// The registration owns both IDs. Only the card metadata is editable.
			d.PublicID = old.PublicID
			encoded, err := json.Marshal(d)
			item.details = string(encoded)
			return err
		}
	}
	if d.DeviceID == "" {
		return nil
	}
	var host string
	var port int
	var revoked bool
	if err := tx.QueryRowContext(ctx, "SELECT host,port,revoked FROM devices WHERE id=? AND mode='tailscale'", d.DeviceID).Scan(&host, &port, &revoked); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return problem(404, "not_found")
		}
		return err
	}
	if revoked && previous == "" {
		return problem(403, "device_revoked")
	}
	if d.Scheme != "https" || d.Host != host || d.Port != port {
		return problem(409, "device_link_locked")
	}
	encoded, err := json.Marshal(d)
	item.details = string(encoded)
	return err
}

func revokeDevice(ctx context.Context, tx *sql.Tx, id string, now int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE devices SET revoked=1,pending_host='',pending_port=0,
 pin_hash=NULL,pin_salt=NULL,pin_version=pin_version+1 WHERE id=?`, id)
	if err != nil {
		return err
	}
	return deviceEvent(ctx, tx, id, "device_revoked", now)
}

func administer(ctx context.Context, db *sql.DB, args []string, now int64) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	cmd, id := args[0], args[1]
	d, err := scanDevice(tx.QueryRowContext(ctx, publicDeviceSQL+" WHERE id=?", id), now)
	if err != nil {
		return fmt.Errorf("device lookup: %w", err)
	}
	if d.Revoked && cmd != "allow-replacement" {
		return errors.New("device already revoked")
	}
	switch cmd {
	case "revoke":
		err = revokeDevice(ctx, tx, id, now)
	case "reset-pin":
		_, err = tx.ExecContext(ctx, "UPDATE devices SET pin_hash=NULL,pin_salt=NULL,pin_version=pin_version+1 WHERE id=?", id)
	case "allow-replacement":
		if !d.Revoked {
			return errors.New("first revoke the old key")
		}
		_, err = tx.ExecContext(ctx, "UPDATE devices SET released=1 WHERE id=?", id)
	case "approve-address":
		host := strings.ToLower(args[2])
		port, e := strconv.Atoi(args[3])
		if e != nil || !validEndpoint(host, port) || d.PendingHost != host || d.PendingPort != port {
			return errors.New("address does not match the pending request")
		}
		if err = addressAvailable(ctx, tx, host, port); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, "UPDATE devices SET host=?,port=?,pending_host='',pending_port=0 WHERE id=?", host, port, id)
		if err == nil {
			_, err = tx.ExecContext(ctx, `UPDATE book_items SET details=json_set(details,'$.host',?,'$.port',?),version=version+1
 WHERE kind='entries' AND json_extract(details,'$.deviceId')=?`, host, port, id)
		}
		if err == nil {
			err = trimChanges(ctx, tx)
		}
	default:
		return errors.New("unknown device command")
	}
	if err != nil {
		return err
	}
	if cmd != "revoke" {
		if err = deviceEvent(ctx, tx, id, strings.ReplaceAll(cmd, "-", "_"), now); err != nil {
			return err
		}
	}
	return tx.Commit()
}
