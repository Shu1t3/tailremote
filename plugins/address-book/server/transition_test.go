package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTransitionAndRollback(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	path := func(name string) string { return filepath.Join(dir, name) }
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	live, err := openDB(path("old"), true)
	must(err)
	defer live.Close()
	_, err = live.Exec(schema + bookSchema + deviceSchema + accessSchema + `
 INSERT INTO settings VALUES(1,'original',randomblob(32));
 INSERT INTO devices(id,public_key,name,host,port,platform,version,last_seen,pin_salt,pin_hash,pin_version)
 VALUES('a',randomblob(32),'Host','a.ts.net',7443,'windows','1',123,randomblob(16),randomblob(32),5),
 ('b',randomblob(32),'Spare','b.ts.net',7443,'macos','1',124,randomblob(16),randomblob(32),2);
 INSERT INTO book_items(id,kind,name,details) VALUES('f','folders','Team','{}');
 INSERT INTO book_items(id,parent,kind,name,details) VALUES('link','f','entries','Mac','{"deviceId":"a","scheme":"https","host":"a.ts.net","port":7443,"tags":[]}');
 INSERT INTO sessions VALUES('s',randomblob(32),1,9999999999);
 INSERT INTO access_requests VALUES('request','a','s','lease',9999999999,1);`)
	must(err)
	must(backup(ctx, live, path("before")))
	var report bytes.Buffer
	before := []string{path("before")}
	must(transition(ctx, path("v5"), before, "new password", &report))
	if !strings.Contains(report.String(), "schema=5 devices=2 byID=0 revoked=0 entries=1 folders=1 links=1 pins=2") {
		t.Fatal(report.String())
	}
	if transition(ctx, path("v5"), before, "new password", io.Discard) == nil {
		t.Fatal("overwriting output")
	}
	next, err := openDB(path("v5"), false)
	must(err)
	defer next.Close()
	var public string
	must(next.QueryRow("SELECT public_id FROM devices WHERE id='a' AND last_seen=0 AND pin_version=5 AND NOT EXISTS(SELECT 1 FROM sessions) AND NOT EXISTS(SELECT 1 FROM access_requests)").Scan(&public))
	must(backup(ctx, next, path("before5")))
	tx, err := next.Begin()
	must(err)
	must(switchToServer(ctx, tx, "a", public, 1700000000))
	must(tx.Commit())
	_, err = next.Exec(`UPDATE devices SET pin_hash=randomblob(32),pin_salt=randomblob(16),pin_version=6 WHERE id='a';
 UPDATE devices SET revoked=1,pin_version=3,pin_hash=NULL,pin_salt=NULL WHERE id='b';
 INSERT INTO sessions VALUES('other',randomblob(32),1,9999999999);
 INSERT INTO device_nonces VALUES(randomblob(32),'nonce',9999999999)`)
	must(err)
	must(backup(ctx, next, path("latest")))
	var pin []byte
	must(next.QueryRow("SELECT pin_hash FROM devices WHERE id='a'").Scan(&pin))
	for _, name := range []string{"before", "before5"} {
		saved := path("rollback-" + name)
		must(transition(ctx, saved, []string{path(name), path("latest")}, "", io.Discard))
		db, err := openDB(saved, false)
		must(err)
		defer db.Close()
		var ok bool
		must(db.QueryRow(`SELECT NOT EXISTS(SELECT 1 FROM sessions) AND NOT EXISTS(SELECT 1 FROM access_requests)
 AND EXISTS(SELECT 1 FROM devices WHERE id='a' AND pin_hash=? AND pin_version=6 AND host='a.ts.net')
 AND EXISTS(SELECT 1 FROM devices WHERE id='b' AND revoked AND pin_hash IS NULL)
 AND EXISTS(SELECT 1 FROM device_nonces WHERE nonce='nonce')`, pin).Scan(&ok))
		if !ok {
			t.Fatal("unsafe rollback")
		}
		if name == "before5" {
			must(db.QueryRow("SELECT mode='tailscale' AND public_id=? FROM devices WHERE id='a'", public).Scan(&ok))
			if !ok {
				t.Fatal("public ID changed")
			}
		}
	}
	for i, stmt := range []string{"UPDATE devices SET public_key=randomblob(32) WHERE id='a'", "UPDATE devices SET pin_version=1 WHERE id='a'", "UPDATE book_items SET name='edited'", "UPDATE settings SET salt='unrelated'"} {
		bad := path("bad" + string(rune('a'+i)))
		must(backup(ctx, next, bad))
		altered, err := openDB(bad, false)
		must(err)
		_, err = altered.Exec(stmt)
		must(err)
		must(altered.Close())
		if transition(ctx, path("forbidden"), []string{path("before"), bad}, "", io.Discard) == nil {
			t.Fatal("accepted", stmt)
		}
		if _, err = os.Stat(path("forbidden")); !os.IsNotExist(err) {
			t.Fatal("published partial file")
		}
	}
}
