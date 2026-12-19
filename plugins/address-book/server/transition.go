package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Both commands work on private, sanitized copies. Nothing can open server.db
// until all comparisons succeed. Rollback deliberately preserves its old schema.
func transition(ctx context.Context, target string, sources []string, secret string, out io.Writer) error {
	rollback := len(sources) == 2
	if !rollback && (strings.TrimSpace(secret) == "" || len(secret) > 1024) {
		return errors.New("transition requires TAILREMOTE_SERVER_SECRET (max 1024 bytes)")
	}
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	work, err := os.MkdirTemp(dir, ".transition-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	base, current := filepath.Join(work, "base.db"), filepath.Join(work, "current.db")
	if err = restore(ctx, sources[0], base); err != nil {
		return err
	}
	db, err := openDB(base, false)
	if err != nil {
		return err
	}
	defer db.Close()
	var version int
	if err = db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version != 4 && version != 5 {
		return errors.New("transition requires schema 4 or 5")
	}
	if rollback {
		if err = restore(ctx, sources[1], current); err != nil {
			return err
		}
	} else {
		if err = backup(ctx, db, current); err != nil {
			return err
		}
		if err = upgradeCopy(ctx, current, secret); err != nil {
			return err
		}
	}
	if _, err = db.ExecContext(ctx, "PRAGMA trusted_schema=OFF; PRAGMA secure_delete=ON; ATTACH DATABASE ? AS fresh", current); err != nil {
		return err
	}
	var fresh int
	if err = db.QueryRowContext(ctx, "PRAGMA fresh.user_version").Scan(&fresh); err != nil {
		return err
	}
	if fresh != 5 {
		return errors.New("latest snapshot must use schema 5")
	}
	if err = compareTransition(ctx, db, version, rollback); err != nil {
		return err
	}
	if _, err = db.ExecContext(ctx, "DETACH DATABASE fresh"); err != nil {
		return err
	}
	result := db
	if !rollback {
		result, err = openDB(current, false)
		if err != nil {
			return err
		}
		defer result.Close()
	}
	var schema, devices, revoked, entries, folders, links, pins, independent int
	if err = result.QueryRowContext(ctx, `SELECT (SELECT user_version FROM pragma_user_version),
 (SELECT count(*) FROM devices),(SELECT count(*) FROM devices WHERE revoked),
 (SELECT count(*) FROM book_items WHERE kind='entries'),(SELECT count(*) FROM book_items WHERE kind='folders'),
 (SELECT count(*) FROM book_items WHERE json_extract(details,'$.deviceId') IS NOT NULL),
 (SELECT count(*) FROM devices WHERE pin_hash IS NOT NULL)`).Scan(&schema, &devices, &revoked, &entries, &folders, &links, &pins); err != nil {
		return err
	}
	if schema == 5 {
		if err = result.QueryRowContext(ctx, "SELECT count(*) FROM devices WHERE mode='server'").Scan(&independent); err != nil {
			return err
		}
	}
	if err = backup(ctx, result, target); err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "schema=%d devices=%d byID=%d revoked=%d entries=%d folders=%d links=%d pins=%d\n", schema, devices, independent, revoked, entries, folders, links, pins)
	return err
}

func upgradeCopy(ctx context.Context, path, secret string) error {
	db, err := openDB(path, false)
	if err != nil {
		return err
	}
	defer db.Close()
	if _, err = db.ExecContext(ctx, "PRAGMA trusted_schema=OFF"); err != nil {
		return err
	}
	return migrate(ctx, db, secret, time.Now().Unix())
}

func compareTransition(ctx context.Context, db *sql.DB, version int, rollback bool) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// No inferred identity from names, addresses, or a coincidentally similar
	// database. The installation salt survives changes of the shared secret.
	protected := `(SELECT salt FROM main.settings WHERE singleton=1) IS NULL
 OR (SELECT salt FROM main.settings WHERE singleton=1) IS NOT (SELECT salt FROM fresh.settings WHERE singleton=1)
 OR EXISTS(SELECT 1 FROM main.sessions) OR EXISTS(SELECT 1 FROM main.access_requests)
 OR EXISTS(SELECT 1 FROM fresh.sessions) OR EXISTS(SELECT 1 FROM fresh.access_requests)
 OR (SELECT count(*) FROM main.devices)<>(SELECT count(*) FROM fresh.devices)`
	mode := "'tailscale'"
	if version == 5 {
		mode = "b.mode"
	}
	drift := `f.id IS NULL OR b.public_key IS NOT f.public_key OR b.platform IS NOT f.platform
 OR b.revoked>f.revoked OR b.released>f.released OR b.pin_version>f.pin_version
 OR (b.pin_version=f.pin_version AND (b.pin_hash IS NOT f.pin_hash OR b.pin_salt IS NOT f.pin_salt))
 OR (f.mode='tailscale' AND (b.host IS NOT f.host OR b.port IS NOT f.port OR b.pending_host IS NOT f.pending_host OR b.pending_port IS NOT f.pending_port))`
	if version == 5 {
		drift += " OR b.public_id IS NOT f.public_id"
	}
	if rollback {
		drift += " OR (" + mode + "='server' AND f.mode<>'server')"
	} else {
		drift += " OR " + mode + "<>f.mode OR b.pin_version<>f.pin_version OR b.revoked<>f.revoked OR b.released<>f.released"
	}
	// The only allowed book change is the exact projection produced by
	// switchToServer. Never silently discard new devices, moves or edited notes.
	switched := "(" + mode + "='tailscale' AND f.mode='server')"
	book := `(SELECT count(*) FROM main.book_items)<>(SELECT count(*) FROM fresh.book_items)
 OR EXISTS(SELECT 1 FROM main.book_items i LEFT JOIN fresh.book_items j ON j.id=i.id
 LEFT JOIN main.devices b ON b.id=json_extract(i.details,'$.deviceId')
 LEFT JOIN fresh.devices f ON f.id=b.id
 WHERE j.id IS NULL OR i.kind<>j.kind OR i.parent IS NOT j.parent OR i.name<>j.name
 OR (json_extract(i.details,'$.deviceId') IS NOT NULL AND b.id IS NULL)
 OR CASE WHEN i.kind='entries' AND ` + switched + `
 THEN j.version<>i.version+1 OR j.details<>json_set(json_remove(i.details,'$.host','$.port','$.scheme'),'$.publicId',f.public_id)
 ELSE i.version<>j.version OR i.details<>j.details END)`
	for _, check := range []struct{ query, reason string }{
		{protected, "installation, session state or device count differs"},
		{"EXISTS(SELECT 1 FROM main.devices b LEFT JOIN fresh.devices f ON f.id=b.id WHERE " + drift + ")", "device identity, address or credential history differs"},
		{book, "book changed or contains missing device links; reconcile snapshots offline"},
	} {
		var conflict bool
		if err = tx.QueryRowContext(ctx, "SELECT "+check.query).Scan(&conflict); err != nil {
			return err
		}
		if conflict {
			return errors.New(check.reason)
		}
	}
	if rollback {
		_, err = tx.ExecContext(ctx, `UPDATE main.devices AS b SET
 (pin_version,pin_hash,pin_salt,revoked,released)=(SELECT pin_version,pin_hash,pin_salt,revoked,released FROM fresh.devices f WHERE f.id=b.id);
 INSERT INTO main.device_nonces SELECT * FROM fresh.device_nonces WHERE true
 ON CONFLICT(key,nonce) DO UPDATE SET expires=max(expires,excluded.expires);
 INSERT INTO main.audit_events(kind,created_at) VALUES('rollback',unixepoch());`)
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}
