package main

import (
	"context"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"

	_ "modernc.org/sqlite"
)

const sessionTTL = 86400
const retention = 30 * 86400

type session struct {
	ID      string `json:"id"`
	Created int64  `json:"createdAt"`
	Expires int64  `json:"expiresAt"`
}

type event struct {
	Device  string `json:"deviceId,omitempty"`
	ID      int64  `json:"id"`
	Kind    string `json:"kind"`
	Created int64  `json:"createdAt"`
	Session string `json:"sessionId,omitempty"`
}

type auditPage struct {
	Events []event `json:"events"`
	Next   int64   `json:"nextBefore,omitempty"`
}

const schema = `
CREATE TABLE settings (
 singleton INTEGER PRIMARY KEY CHECK(singleton=1),
 salt TEXT NOT NULL, verifier BLOB NOT NULL
);
CREATE TABLE sessions (
 id TEXT PRIMARY KEY, digest BLOB NOT NULL UNIQUE,
 created_at INTEGER NOT NULL, expires_at INTEGER NOT NULL
);
CREATE INDEX session_expiry ON sessions(expires_at);
CREATE TABLE audit_events (
 id INTEGER PRIMARY KEY AUTOINCREMENT, kind TEXT NOT NULL,
 created_at INTEGER NOT NULL, session_id TEXT NOT NULL DEFAULT ''
);
CREATE INDEX audit_time ON audit_events(created_at);
CREATE INDEX audit_kind ON audit_events(kind,id);
PRAGMA application_id=0x54524D54;
PRAGMA user_version=1;
`

func openDB(path string, create bool) (*sql.DB, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if create {
		f, err := os.OpenFile(abs, os.O_CREATE|os.O_RDWR, 0600)
		if err != nil {
			return nil, err
		}
		if err = f.Close(); err != nil {
			return nil, err
		}
	}
	u := url.URL{Scheme: "file", Path: abs, RawQuery: "mode=rw&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

func migrate(ctx context.Context, db *sql.DB, secret string, now int64) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var version, app int
	if err = tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if err = tx.QueryRowContext(ctx, "PRAGMA application_id").Scan(&app); err != nil {
		return err
	}
	switch {
	case version == 0 && app == 0:
		var n int
		if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema").Scan(&n); err != nil {
			return err
		}
		if n != 0 {
			return errors.New("refusing to initialize a nonempty database")
		}
		if _, err = tx.ExecContext(ctx, schema); err != nil {
			return err
		}
	case (version >= 1 && version <= currentSchema) && app == 0x54524D54:
	default:
		return fmt.Errorf("unsupported database (application %d, schema %d)", app, version)
	}
	if version < 2 {
		if _, err = tx.ExecContext(ctx, bookSchema); err != nil {
			return err
		}
	}
	if version < 3 {
		if _, err = tx.ExecContext(ctx, deviceSchema); err != nil {
			return err
		}
	}
	if version < 4 {
		if _, err = tx.ExecContext(ctx, accessSchema); err != nil {
			return err
		}
	}
	if version < 5 {
		if err = migrateDevices(ctx, tx); err != nil {
			return fmt.Errorf("migrate devices: %w", err)
		}
	}
	// Only derive a slow verifier at startup. Changing the environment must
	// invalidate existing sessions even when the previous secret is later reused.
	var salt string
	var previous []byte
	if version == 0 {
		salt = rand.Text()
	} else if err = tx.QueryRowContext(ctx, "SELECT salt,verifier FROM settings WHERE singleton=1").Scan(&salt, &previous); err != nil {
		return err
	}
	verifier, err := pbkdf2.Key(sha256.New, secret, []byte(salt), 600000, 32)
	if err != nil {
		return err
	}
	if subtle.ConstantTimeCompare(verifier, previous) != 1 {
		if _, err = tx.ExecContext(ctx, "INSERT OR REPLACE INTO settings VALUES(1,?,?)", salt, verifier); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, "DELETE FROM access_requests; DELETE FROM sessions"); err != nil {
			return err
		}
		kind := "secret_rotated"
		if version == 0 {
			kind = "initialized"
		}
		if err = record(ctx, tx, kind, "", now); err != nil {
			return err
		}
	}
	if err = cleanup(ctx, tx, now); err != nil {
		return err
	}
	return tx.Commit()
}

type executor interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func cleanup(ctx context.Context, db executor, now int64) error {
	if _, err := db.ExecContext(ctx, "DELETE FROM access_requests WHERE expires_at<=?", now); err != nil {
		return err
	}
	if _, err := db.ExecContext(ctx, "DELETE FROM sessions WHERE expires_at<=?", now); err != nil {
		return err
	}
	_, err := db.ExecContext(ctx, "DELETE FROM audit_events WHERE created_at<?", now-retention)
	return err
}

func record(ctx context.Context, db executor, kind, id string, now int64) error {
	_, err := db.ExecContext(ctx, "INSERT INTO audit_events(kind,session_id,created_at) VALUES(?,?,?)", kind, id, now)
	return err
}

func digest(value string) []byte {
	h := sha256.Sum256([]byte(value))
	return h[:]
}

func issue(ctx context.Context, db *sql.DB, now int64) (session, string, error) {
	s := session{rand.Text(), now, now + sessionTTL}
	token := rand.Text() + rand.Text()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return session{}, "", err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "INSERT INTO sessions VALUES(?,?,?,?)", s.ID, digest(token), now, s.Expires); err != nil {
		return session{}, "", err
	}
	if err = record(ctx, tx, "login", s.ID, now); err != nil {
		return session{}, "", err
	}
	return s, token, tx.Commit()
}

func current(ctx context.Context, db *sql.DB, token string, now int64) (session, error) {
	var s session
	err := db.QueryRowContext(ctx, "SELECT id,created_at,expires_at FROM sessions WHERE digest=? AND expires_at>?", digest(token), now).Scan(&s.ID, &s.Created, &s.Expires)
	return s, err
}

func revoke(ctx context.Context, db *sql.DB, id string, all bool, now int64) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	kind := "logout"
	if all {
		kind = "revoke_all"
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM sessions WHERE id=? OR ?", id, all); err != nil {
		return err
	}
	if err = record(ctx, tx, kind, id, now); err != nil {
		return err
	}
	return tx.Commit()
}

func audit(ctx context.Context, db *sql.DB, before int64, limit int, kind string) (auditPage, error) {
	page := auditPage{Events: []event{}}
	rows, err := db.QueryContext(ctx, `SELECT id,kind,created_at,session_id,device_id FROM audit_events
 WHERE id<? AND (?='' OR kind=?) ORDER BY id DESC LIMIT ?`, before, kind, kind, limit+1)
	if err != nil {
		return page, err
	}
	defer rows.Close()
	for rows.Next() {
		if len(page.Events) == limit {
			page.Next = page.Events[limit-1].ID
			break
		}
		var e event
		if err = rows.Scan(&e.ID, &e.Kind, &e.Created, &e.Session, &e.Device); err != nil {
			return page, err
		}
		page.Events = append(page.Events, e)
	}
	return page, rows.Err()
}
