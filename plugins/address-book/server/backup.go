package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
)

// VACUUM INTO takes a consistent snapshot including committed WAL pages.
func backup(ctx context.Context, db *sql.DB, destination string) error {
	return publishSnapshot(ctx, destination, func(file *os.File) error {
		_, err := db.ExecContext(ctx, "VACUUM INTO ?", file.Name())
		return err
	}, false)
}

// Restore only standalone snapshots, never a live database or an existing volume.
func restore(ctx context.Context, source, destination string) error {
	if err := rejectSidecars(source); err != nil {
		return err
	}
	return publishSnapshot(ctx, destination, func(file *os.File) error {
		in, err := os.Open(source)
		if err != nil {
			return err
		}
		defer in.Close()
		info, err := in.Stat()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || info.Size() == 0 {
			return errors.New("expected a nonempty SQLite snapshot")
		}
		_, err = io.Copy(file, in)
		return err
	}, true)
}

func rejectSidecars(path string) error {
	for _, suffix := range []string{"-journal", "-wal", "-shm"} {
		if _, err := os.Lstat(path + suffix); !errors.Is(err, os.ErrNotExist) {
			if err != nil {
				return err
			}
			return fmt.Errorf("unexpected SQLite sidecar %q", path+suffix)
		}
	}
	return nil
}

// Validate and sync privately, then atomically publish without replacing a path
// even if another process created it while the snapshot was being prepared.
func publishSnapshot(ctx context.Context, destination string, write func(*os.File) error, restoring bool) error {
	dir, err := filepath.Abs(filepath.Dir(destination))
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".snapshot-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	if err := write(file); err != nil {
		return err
	}
	if err := checkSnapshot(ctx, file.Name(), restoring); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := rejectSidecars(destination); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return os.Link(file.Name(), destination)
}

func checkSnapshot(ctx context.Context, path string, restoring bool) error {
	uri := url.URL{Scheme: "file", Path: path, RawQuery: "mode=rw"}
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	var appID, version int
	if err := db.QueryRowContext(ctx, "PRAGMA application_id").Scan(&appID); err != nil {
		return err
	}
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if appID != 0x54524D54 || (version < 1 || version > currentSchema) {
		return errors.New("unsupported TailRemote snapshot")
	}
	if version >= 2 {
		rows, err := db.QueryContext(ctx, "SELECT b.id,c.seq FROM book_items b JOIN book_changes c ON b.id=c.item LIMIT 0")
		if err != nil {
			return err
		}
		rows.Close()
	}
	if version >= 3 {
		rows, err := db.QueryContext(ctx, `SELECT d.last_seen,d.pin_hash,d.pin_salt,d.pin_version,d.released,n.expires,a.device_id
 FROM devices d, device_nonces n, audit_events a LIMIT 0`)
		if err != nil {
			return err
		}
		rows.Close()
	}
	if version >= 4 {
		rows, err := db.QueryContext(ctx, "SELECT id,device_id,session_id,lease_id,expires_at,started FROM access_requests LIMIT 0")
		if err != nil {
			return err
		}
		rows.Close()
	}
	if version >= 5 {
		rows, err := db.QueryContext(ctx, "SELECT public_id,mode FROM devices LIMIT 0")
		if err != nil {
			return err
		}
		rows.Close()
	}
	if err := checkForeignKeys(ctx, db); err != nil {
		return err
	}
	var result string
	if err := db.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&result); err != nil {
		return err
	}
	if result != "ok" {
		return errors.New("SQLite snapshot failed integrity check")
	}
	if restoring {
		if version >= 4 {
			if _, err = db.ExecContext(ctx, "PRAGMA trusted_schema=OFF; PRAGMA secure_delete=ON; DELETE FROM access_requests"); err != nil {
				return err
			}
		}
		if version >= 3 {
			if _, err = db.ExecContext(ctx, "PRAGMA trusted_schema=OFF; UPDATE devices SET last_seen=0"); err != nil {
				return err
			}
		}
		// All writes affect only the temporary copy. Keep it a single file.
		_, err = db.ExecContext(ctx, `
			PRAGMA journal_mode=DELETE;
			PRAGMA trusted_schema=OFF;
			PRAGMA secure_delete=ON;
			BEGIN;
			DELETE FROM sessions;
			INSERT INTO audit_events(kind,created_at) VALUES ('restore',unixepoch());
			COMMIT;`)
	}
	return err
}
