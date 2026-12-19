package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"math/big"
)

const currentSchema = 5

// The unique index is authoritative. Generate inside the same transaction
// as registration so a collision never replaces an existing identity.
func newPublicID(ctx context.Context, tx *sql.Tx) (string, error) {
	for {
		n, err := rand.Int(rand.Reader, big.NewInt(1_000_000_000_000))
		if err != nil {
			return "", err
		}
		id := fmt.Sprintf("%012d", n.Int64())
		var exists bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM devices WHERE public_id=?)", id).Scan(&exists); err != nil {
			return "", err
		}
		if !exists {
			return id, nil
		}
	}
}

// Preserve access requests while rebuilding their parent. Never turn off
// foreign keys, even temporarily. Reinstall both access triggers afterwards.
const rebuildDevices = `
CREATE TEMP TABLE saved_access AS SELECT id,device_id,session_id,lease_id,expires_at,started FROM access_requests;
DROP TRIGGER invalidate_access;
DROP TRIGGER audit_lease_removal;
DROP TABLE access_requests;
DROP INDEX device_address;
ALTER TABLE devices RENAME TO devices_v4;
CREATE TABLE devices (
 id TEXT PRIMARY KEY, public_key BLOB NOT NULL UNIQUE,
 name TEXT NOT NULL, host TEXT, port INTEGER,
 platform TEXT NOT NULL, version TEXT NOT NULL, last_seen INTEGER NOT NULL,
 pending_host TEXT NOT NULL DEFAULT '', pending_port INTEGER NOT NULL DEFAULT 0,
 revoked INTEGER NOT NULL DEFAULT 0, released INTEGER NOT NULL DEFAULT 0,
 pin_salt BLOB, pin_hash BLOB, pin_version INTEGER NOT NULL DEFAULT 0,
 public_id TEXT NOT NULL UNIQUE CHECK(length(public_id)=12 AND public_id NOT GLOB '*[^0-9]*'),
 mode TEXT NOT NULL DEFAULT 'tailscale',
 CHECK((mode='tailscale' AND host IS NOT NULL AND port IS NOT NULL)
    OR (mode='server' AND host IS NULL AND port IS NULL AND pending_host='' AND pending_port=0))
);
CREATE UNIQUE INDEX device_address ON devices(host,port) WHERE mode='tailscale' AND released=0;
`

const legacyColumns = `id,public_key,name,host,port,platform,version,last_seen,pending_host,pending_port,revoked,released,pin_salt,pin_hash,pin_version`

func migrateDevices(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, rebuildDevices); err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, "SELECT id FROM devices_v4")
	if err != nil {
		return err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range ids {
		code, err := newPublicID(ctx, tx)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO devices("+legacyColumns+",public_id) SELECT "+legacyColumns+",? FROM devices_v4 WHERE id=?", code, id); err != nil {
			return err
		}
	}
	// A mode change also covers NULL transitions that <> cannot detect.
	_, err = tx.ExecContext(ctx, "DROP TABLE devices_v4;"+accessSchema+`
INSERT INTO access_requests(id,device_id,session_id,lease_id,expires_at,started) SELECT * FROM saved_access;
DROP TABLE saved_access;
CREATE TRIGGER immutable_public_id BEFORE UPDATE OF public_id ON devices
WHEN NEW.public_id IS NOT OLD.public_id BEGIN
 SELECT RAISE(ABORT,'public ID is immutable');
END;
CREATE TRIGGER invalidate_mode AFTER UPDATE OF mode ON devices
WHEN NEW.mode IS NOT OLD.mode BEGIN
 DELETE FROM access_requests WHERE device_id=NEW.id;
END;
PRAGMA user_version=5;`)
	if err != nil {
		return err
	}
	return checkForeignKeys(ctx, tx)
}

func checkForeignKeys(ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}) error {
	var broken bool
	if err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM pragma_foreign_key_check)").Scan(&broken); err != nil {
		return err
	}
	if broken {
		return errors.New("SQLite foreign key violation")
	}
	return nil
}
