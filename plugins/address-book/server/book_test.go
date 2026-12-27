package main

import (
	"crypto/pbkdf2"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

type bookClient struct {
	t      *testing.T
	server *api
	cookie *http.Cookie
}

type wireItem struct {
	ID, Name, ParentID, FolderID, Scheme, Host, Note string
	Version, Port                                    int
	Tags                                             []string
}

type wirePage struct {
	Cursor                         int64
	Entries, Folders               []wireItem
	DeletedEntries, DeletedFolders []string
	More                           bool
}

func (c bookClient) page(path string) wirePage {
	c.t.Helper()
	w := call(c.t, c.server, 200, "GET", "/api/v1/"+path, "", "", c.cookie)
	var p wirePage
	if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil || p.Entries == nil || p.Folders == nil {
		c.t.Fatalf("invalid page %s: %s", path, w.Body.String())
	}
	return p
}

func (c bookClient) write(status int, method, path, body string, version int, key string) wireItem {
	c.t.Helper()
	return c.writeAPI(status, method, "/api/v1/"+path, body, version, key)
}

func (c bookClient) writeAPI(status int, method, path, body string, version int, key string) wireItem {
	c.t.Helper()
	r := httptest.NewRequest(method, testOrigin+path, strings.NewReader(body))
	r.AddCookie(c.cookie)
	r.Header.Set("Origin", testOrigin)
	r.Header.Set("Content-Type", "application/json")
	if version != 0 {
		r.Header.Set("If-Match", fmt.Sprintf(`"%d"`, version))
	}
	if key != "" {
		r.Header.Set("Idempotency-Key", key)
	}
	w := httptest.NewRecorder()
	c.server.ServeHTTP(w, r)
	if w.Code != status {
		c.t.Fatalf("%s %s: %d want %d, body %s", method, path, w.Code, status, w.Body.String())
	}
	var item wireItem
	if status == 200 || status == 201 {
		if err := json.Unmarshal(w.Body.Bytes(), &item); err != nil || item.ID == "" || item.Version <= 0 {
			c.t.Fatalf("invalid item %s", w.Body.String())
		}
	}
	return item
}

func entryBody(name, folder, host string) string {
	return fmt.Sprintf(`{"name":%q,"folderId":%q,"scheme":"https","host":%q,"port":7443,"tags":["office","dev"],"note":"Рабочий стол"}`, name, folder, host)
}

func TestBookTwoSessions(t *testing.T) {
	a := startTest(t, filepath.Join(t.TempDir(), "book.db"), "001234")
	one := bookClient{t, a, signIn(t, a)}
	two := bookClient{t, a, signIn(t, a)}
	call(t, a, 401, "GET", "/api/v1/snapshot", "", "", nil)
	call(t, a, 403, "POST", "/api/v1/entries", "https://other.example.test", "{}", one.cookie)
	start := two.page("snapshot")
	body := entryBody("Офис", "", "mac.example.ts.net")
	key := "7a96a062-fdc8-4d96-bf26-512ae09c1460"
	initial := one.write(201, "POST", "entries", body, 0, key)
	retry := one.write(201, "POST", "entries", body, 0, key)
	if retry.ID != initial.ID || retry.Version != initial.Version {
		t.Fatal("duplicate create on retry")
	}
	seen := two.page(fmt.Sprintf("changes?after=%d", start.Cursor))
	if len(seen.Entries) != 1 || seen.Entries[0].ID != initial.ID || seen.Cursor <= start.Cursor || seen.More {
		t.Fatalf("missing new entry: %+v", seen)
	}
	path := "entries/" + initial.ID
	one.write(428, "PUT", path, body, 0, "")
	edited := one.write(200, "PUT", path, entryBody("Mac", "", "2001:db8::1"), initial.Version, "")
	if edited.Version <= initial.Version || edited.ID != initial.ID {
		t.Fatal("version did not advance")
	}
	two.write(412, "PUT", path, body, seen.Entries[0].Version, "")
	two.write(412, "DELETE", path, "", initial.Version, "")
	latest := two.page("snapshot")
	if len(latest.Entries) != 1 {
		t.Fatal("unexpected record count")
	}
	got := latest.Entries[0]
	if got.Name != "Mac" || got.Host != "2001:db8::1" || got.Port != 7443 || got.Note != "Рабочий стол" || got.Scheme != "https" || !slices.Equal(got.Tags, []string{"office", "dev"}) {
		t.Fatalf("lost edit: %+v", got)
	}
	two.write(204, "DELETE", path, "", got.Version, "")
	diff := one.page(fmt.Sprintf("changes?after=%d", latest.Cursor))
	if !slices.Equal(diff.DeletedEntries, []string{got.ID}) || len(diff.Entries) != 0 {
		t.Fatalf("wrong deletion: %+v", diff)
	}
	one.write(404, "PUT", path, body, got.Version, "")
}

func TestBookFolderMove(t *testing.T) {
	a := startTest(t, filepath.Join(t.TempDir(), "db"), "001234")
	c := bookClient{t, a, signIn(t, a)}
	parent := c.write(201, "POST", "folders", `{"name":"HQ","parentId":""}`, 0, "")
	child := c.write(201, "POST", "folders", fmt.Sprintf(`{"name":"Desk","parentId":%q}`, parent.ID), 0, "")
	item := c.write(201, "POST", "entries", entryBody("PC", parent.ID, "192.168.1.1"), 0, "")
	before := c.page("snapshot")
	path := "folders/" + parent.ID
	c.write(409, "PUT", path, fmt.Sprintf(`{"name":"HQ","parentId":%q}`, child.ID), parent.Version, "")
	c.write(409, "DELETE", path, "", parent.Version, "")
	c.write(409, "DELETE", path+"?moveTo="+child.ID, "", parent.Version, "")
	if c.page("snapshot").Cursor != before.Cursor {
		t.Fatal("failed writes leaked changes")
	}
	c.write(204, "DELETE", path+"?moveTo=", "", parent.Version, "")
	moved := c.page(fmt.Sprintf("changes?after=%d", before.Cursor))
	if !slices.Equal(moved.DeletedFolders, []string{parent.ID}) || len(moved.Folders) != 1 || len(moved.Entries) != 1 {
		t.Fatalf("missing move events %+v", moved)
	}
	f, e := moved.Folders[0], moved.Entries[0]
	if f.ID != child.ID || f.ParentID != "" || f.Version <= child.Version || e.ID != item.ID || e.FolderID != "" || e.Version <= item.Version {
		t.Fatalf("invalid moved contents %+v", moved)
	}
}

func TestBookRejectsUnsafeBookmarks(t *testing.T) {
	a := startTest(t, filepath.Join(t.TempDir(), "db"), "001234")
	c := bookClient{t, a, signIn(t, a)}
	for _, host := range []string{"", "https://pc", "user:secret@pc", "pc/t/secret", "pc?token=secret", "pc#secret", "pc:7443", "pc\\other", "a b", "a..b", "127.0.0.1%2Fsecret"} {
		c.write(400, "POST", "entries", entryBody("PC", "", host), 0, "")
	}
	valid := entryBody("PC", "", "pc.example.net")
	for _, body := range []string{strings.Replace(valid, "https", "javascript", 1), strings.Replace(valid, "7443", "65536", 1), strings.Replace(valid, "7443", "0", 1)} {
		c.write(400, "POST", "entries", body, 0, "")
	}
	if len(c.page("snapshot").Entries) != 0 {
		t.Fatal("stored an invalid entry")
	}
	if strings.Contains(call(t, a, 200, "GET", "/api/v1/audit", "", "", c.cookie).Body.String(), "secret") {
		t.Fatal("invalid address leaked to audit")
	}
}

func TestBookUpgradeAndRestore(t *testing.T) {
	for _, version := range []int{1, 2} {
		t.Run(fmt.Sprint(version), func(t *testing.T) { checkBookUpgrade(t, version) })
	}
}

func checkBookUpgrade(t *testing.T, version int) {
	dir := t.TempDir()
	path := filepath.Join(dir, "book.db")
	db, err := openDB(path, true)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec(schema); err != nil {
		t.Fatal(err)
	}
	hash, err := pbkdf2.Key(sha256.New, "001234", []byte("salt"), 600000, 32)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("INSERT INTO settings VALUES(1,'salt',?)", hash); err != nil {
		t.Fatal(err)
	}
	if version == 2 {
		if _, err = db.Exec(bookSchema); err != nil {
			t.Fatal(err)
		}
		if _, err = db.Exec("INSERT INTO book_items(id,kind,name,details) VALUES('legacy','folders','Legacy','{}')"); err != nil {
			t.Fatal(err)
		}
	}
	_, token, err := issue(t.Context(), db, time.Now().Unix())
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	a := startTest(t, path, "001234")
	c := bookClient{t, a, &http.Cookie{Name: cookieName, Value: token}}
	item := c.write(201, "POST", "entries", entryBody("PC", "", "pc.example.net"), 0, "")
	save, target := filepath.Join(dir, "save.db"), filepath.Join(dir, "restored.db")
	if err = backup(t.Context(), a.db, save); err != nil {
		t.Fatal(err)
	}
	if err = restore(t.Context(), save, target); err != nil {
		t.Fatal(err)
	}
	b := startTest(t, target, "001234")
	call(t, b, 401, "GET", "/api/v1/snapshot", "", "", c.cookie)
	restored := bookClient{t, b, signIn(t, b)}.page("snapshot")
	if version == 2 && (len(restored.Folders) != 1 || restored.Folders[0].ID != "legacy") {
		t.Fatal("lost v2 folder")
	}
	if len(restored.Entries) != 1 || restored.Entries[0].ID != item.ID || restored.Entries[0].Version != item.Version {
		t.Fatalf("lost bookmark on restore %+v", restored)
	}
}

func TestBookChangesPagination(t *testing.T) {
	a := startTest(t, filepath.Join(t.TempDir(), "db"), "001234")
	c := bookClient{t, a, signIn(t, a)}
	// Seed in one transaction to exercise the journal without hundreds of HTTP writes.
	if _, err := a.db.Exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<?)
 INSERT INTO book_items(id,kind,name,details) SELECT 'id'||i,'folders','Folder '||i,'{}' FROM n`, pageSize+1); err != nil {
		t.Fatal(err)
	}
	first := c.page("changes?after=0")
	if !first.More || len(first.Folders) != pageSize {
		t.Fatal("expected a full page and a continuation")
	}
	last := c.page(fmt.Sprintf("changes?after=%d", first.Cursor))
	if last.More || len(last.Folders) != 1 || last.Cursor <= first.Cursor {
		t.Fatalf("bad final page %+v", last)
	}
	for _, f := range first.Folders {
		if f.ID == last.Folders[0].ID {
			t.Fatal("duplicate across pages")
		}
	}
	call(t, a, 410, "GET", fmt.Sprintf("/api/v1/changes?after=%d", last.Cursor+1), "", "", c.cookie)
}
