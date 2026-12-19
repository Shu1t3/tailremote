package main

import (
	"crypto/ed25519"
	"crypto/pbkdf2"
	"crypto/sha256"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
)

func TestUpgradeSchema4CopyAndRollback(t *testing.T) {
	dir := t.TempDir()
	ctx := t.Context()
	const secret = "old password"
	const now = 1700000000
	open := func(file string) *sql.DB {
		t.Helper()
		db, err := openDB(filepath.Join(dir, file), true)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		return db
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	assert := func(db *sql.DB, query string, args ...any) {
		t.Helper()
		var ok bool
		must(db.QueryRow("SELECT "+query, args...).Scan(&ok))
		if !ok {
			t.Fatalf("expected %s", query)
		}
	}

	// Use the actual v4 DDL, not the current schema with its version lowered.
	live := open("live.db")
	_, err := live.Exec(schema + bookSchema + deviceSchema + accessSchema)
	must(err)
	verifier, err := pbkdf2.Key(sha256.New, secret, []byte("salt"), 600000, 32)
	must(err)
	_, err = live.Exec("INSERT INTO settings VALUES(1,'salt',?)", verifier)
	must(err)
	key, _, err := ed25519.GenerateKey(nil)
	must(err)
	salt := []byte("originaltestsalt")
	_, err = live.Exec(`INSERT INTO devices(id,public_key,name,host,port,platform,version,last_seen,pin_salt,pin_hash,pin_version)
 VALUES('device',?,'Mac','mac.example.ts.net',7443,'macos','1',?, ?,?,7)`, []byte(key), now, salt, pinDigest("000123", salt))
	must(err)
	_, err = live.Exec(`
 INSERT INTO devices(id,public_key,name,host,port,platform,version,last_seen,revoked,released)
 VALUES('retired',randomblob(32),'Old','mac.example.ts.net',7443,'macos','1',0,1,1);
 INSERT INTO book_items(id,kind,name,details) VALUES('folder','folders','Team','{}');
 INSERT INTO book_items(id,parent,kind,name,details) VALUES('link','folder','entries','Mac','{"deviceId":"device","scheme":"https","host":"mac.example.ts.net","port":7443,"tags":[]}');
 INSERT INTO audit_events(kind,created_at,device_id) VALUES('pin_set',1700000000,'device');
 INSERT INTO sessions VALUES('session',randomblob(32),1700000000,1700000300);
 INSERT INTO access_requests VALUES('request','device','session','lease',1700000120,1);`)
	must(err)
	saved := filepath.Join(dir, "before.db")
	must(backup(ctx, live, saved))
	must(backup(ctx, live, filepath.Join(dir, "candidate.db")))
	db := open("candidate.db")
	must(migrate(ctx, db, secret, now))
	assert(live, "(SELECT user_version FROM pragma_user_version)=4")
	assert(db, "(SELECT user_version FROM pragma_user_version)=5")
	assert(db, `count(*)=2 AND count(DISTINCT public_id)=2 AND min(length(public_id))=12 AND min(mode='tailscale') FROM devices`)
	assert(db, `revoked AND released FROM devices WHERE id='retired'`)
	assert(db, `parent='folder' AND json_extract(details,'$.deviceId')='device' FROM book_items WHERE id='link'`)
	assert(db, `count(*)=2 FROM book_changes`)
	assert(db, `count(*)=1 FROM audit_events WHERE kind='pin_set' AND device_id='device'`)
	assert(db, `public_key=? AND pin_salt=? AND pin_hash=? AND pin_version=7 FROM devices WHERE id='device'`, []byte(key), salt, pinDigest("000123", salt))
	var id string
	must(db.QueryRow("SELECT public_id FROM devices WHERE id='device'").Scan(&id))
	must(migrate(ctx, db, secret, now))
	assert(db, "public_id=? FROM devices WHERE id='device'", id)
	assert(db, "count(*)=1 FROM access_requests WHERE device_id='device' AND lease_id='lease' AND started=1")
	for _, stmt := range []string{
		"UPDATE devices SET mode='server' WHERE id='device'",
		"UPDATE devices SET public_id='bogus' WHERE id='device'",
		"UPDATE devices SET mode='future' WHERE id='device'",
	} {
		if _, err = db.Exec(stmt); err == nil {
			t.Fatalf("accepted %s", stmt)
		}
	}
	after := filepath.Join(dir, "after.db")
	must(backup(ctx, db, after))
	_, err = db.Exec("UPDATE devices SET mode='server',host=NULL,port=NULL WHERE id='device'")
	must(err)
	assert(db, "count(*)=0 FROM access_requests")
	assert(db, "count(*)=1 FROM audit_events WHERE kind IN ('lease_revoked','lease_expired')")
	must(checkForeignKeys(ctx, db))

	for _, tc := range []struct {
		source, dest string
		version      int
	}{{saved, "rollback.db", 4}, {after, "restored.db", 5}} {
		must(restore(ctx, tc.source, filepath.Join(dir, tc.dest)))
		restored := open(tc.dest)
		assert(restored, "(SELECT user_version FROM pragma_user_version)=?", tc.version)
		assert(restored, "count(*)=0 FROM sessions")
		assert(restored, "count(*)=0 FROM access_requests")
		assert(restored, "last_seen=0 AND pin_hash=? AND public_key=? FROM devices WHERE id='device'", pinDigest("000123", salt), []byte(key))
		if tc.version == 5 {
			assert(restored, "public_id=? FROM devices WHERE id='device'", id)
		}
	}
}

func TestSchema5RejectsBrokenReferencesAtomically(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db, err := openDB(filepath.Join(dir, "bad.db"), true)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	// Simulate a v4 file produced by a writer with foreign keys disabled.
	if _, err = db.Exec(schema + bookSchema + deviceSchema + accessSchema + `
 PRAGMA foreign_keys=OFF;
 INSERT INTO book_items(id,parent,kind,name,details) VALUES('link','missing','entries','Mac','{}');
 PRAGMA foreign_keys=ON;`); err != nil {
		t.Fatal(err)
	}
	if err = migrate(ctx, db, "secret", 1); err == nil || !strings.Contains(err.Error(), "foreign key violation") {
		t.Fatalf("expected foreign key failure, got %v", err)
	}
	var intact bool
	err = db.QueryRow(`SELECT (SELECT user_version FROM pragma_user_version)=4
 AND NOT EXISTS(SELECT 1 FROM pragma_table_info('devices') WHERE name='public_id')
 AND EXISTS(SELECT 1 FROM sqlite_schema WHERE name='invalidate_access')`).Scan(&intact)
	if err != nil || !intact {
		t.Fatalf("partial migration %v %v", intact, err)
	}
	if err = backup(ctx, db, filepath.Join(dir, "bad-snapshot.db")); err == nil {
		t.Fatal("published snapshot with broken references")
	}
}
