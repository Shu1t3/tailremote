package main

import (
	"bytes"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"
)

func snapshotFixture(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := db.Exec(`
		PRAGMA journal_mode=WAL;
		PRAGMA user_version=1;
		PRAGMA application_id=0x54524D54;
		CREATE TABLE sessions(id TEXT);
		CREATE TABLE audit_events(kind TEXT,created_at INTEGER);
		INSERT INTO sessions VALUES ('old');
		INSERT INTO audit_events VALUES ('login',1);`); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestSnapshotRoundTrip(t *testing.T) {
	dir := t.TempDir()
	db := snapshotFixture(t, filepath.Join(dir, "live.db"))
	save := filepath.Join(dir, "save.db")
	target := filepath.Join(dir, "server.db")
	if err := backup(t.Context(), db, save); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(save)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("DELETE FROM audit_events"); err != nil {
		t.Fatal(err)
	}
	if err := backup(t.Context(), db, save); !errors.Is(err, os.ErrExist) {
		t.Fatalf("overwrite backup: %v", err)
	}
	if err := restore(t.Context(), save, target); err != nil {
		t.Fatal(err)
	}
	if err := restore(t.Context(), save, target); !errors.Is(err, os.ErrExist) {
		t.Fatalf("overwrite database: %v", err)
	}
	for _, path := range []string{save, target} {
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm() != 0600 {
			t.Fatalf("snapshot permissions: %v %v", info, err)
		}
	}
	after, err := os.ReadFile(save)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("snapshot changed")
	}
	restored, err := sql.Open("sqlite", target)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	var sessions, logins, restores int
	err = restored.QueryRow(`SELECT (SELECT count(*) FROM sessions),
		count(*) FILTER (WHERE kind='login'),count(*) FILTER (WHERE kind='restore') FROM audit_events`).Scan(&sessions, &logins, &restores)
	if err != nil || sessions != 0 || logins != 1 || restores != 1 {
		t.Fatalf("sessions=%d login=%d restore=%d: %v", sessions, logins, restores, err)
	}
}

func TestRestoreRejectsInvalidSnapshots(t *testing.T) {
	for _, stmt := range []string{"PRAGMA application_id=0", "PRAGMA user_version=2", "DROP TABLE sessions", "corrupt", "stale WAL"} {
		t.Run(stmt, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "snapshot.db")
			target := filepath.Join(dir, "server.db")
			db := snapshotFixture(t, path)
			if stmt != "corrupt" && stmt != "stale WAL" {
				if _, err := db.Exec(stmt); err != nil {
					t.Fatal(err)
				}
			}
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			if stmt == "corrupt" || stmt == "stale WAL" {
				dest := path
				if stmt == "stale WAL" {
					dest = target + "-wal"
				}
				if err := os.WriteFile(dest, []byte("broken"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if err := restore(t.Context(), path, target); err == nil {
				t.Fatal("accepted invalid snapshot")
			}
			if _, err := os.Stat(target); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("published invalid snapshot: %v", err)
			}
		})
	}
}
