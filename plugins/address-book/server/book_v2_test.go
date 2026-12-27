package main

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"testing"
)

func TestBookV2Projection(t *testing.T) {
	a := startTest(t, filepath.Join(t.TempDir(), "book.db"), "001234")
	c := bookClient{t, a, signIn(t, a)}
	const snapshot = "/api/v2/snapshot"
	call(t, a, 401, "GET", snapshot, "", "", nil)
	call(t, a, 405, "POST", snapshot, testOrigin, "{}", c.cookie)
	call(t, a, 400, "GET", "/api/v2/changes?after=-1", "", "", c.cookie)
	folder := c.write(201, "POST", "folders", `{"name":"HQ"}`, 0, "")
	body := entryBody("Mac", folder.ID, "mac.example.ts.net")
	for _, field := range []string{`"publicId":"001234567890"`, `"PuBLiCID":null`, `"PublicId":""`} {
		c.write(400, "POST", "entries", "{"+field+","+body[1:], 0, "")
	}
	old := c.write(201, "POST", "entries", body, 0, "original")
	before := c.page("snapshot")
	// Exercise the projection independently of the signed conversion endpoint.
	if _, err := a.db.Exec(`UPDATE book_items SET details='{"deviceId":"registered","publicId":"001234567890","tags":[],"note":"desk"}', version=version+1 WHERE id=?`, old.ID); err != nil {
		t.Fatal(err)
	}
	path := "entries/" + old.ID
	c.write(404, "GET", path, "", 0, "")
	c.write(404, "PUT", path, body, old.Version, "")
	c.write(404, "DELETE", path, "", old.Version+1, "")
	c.write(404, "POST", "entries", body, 0, "original")
	c.write(409, "DELETE", "folders/"+folder.ID+"?moveTo=", "", folder.Version, "")
	changes := fmt.Sprintf("changes?after=%d", before.Cursor)
	if got := c.page("snapshot"); len(got.Entries) != 0 || len(got.Folders) != 1 {
		t.Fatalf("v1 snapshot: %+v", got)
	}
	d := c.page(changes)
	if d.Cursor <= before.Cursor || d.More || len(d.Entries) != 0 || !slices.Equal(d.DeletedEntries, []string{old.ID}) {
		t.Fatalf("v1 delta: %+v", d)
	}
	for _, url := range []string{snapshot, "/api/v2/" + changes} {
		w := call(t, a, 200, "GET", url, "", "", c.cookie)
		var page struct {
			Cursor         int64
			Entries        []map[string]any
			DeletedEntries []string
		}
		if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil || page.Cursor != d.Cursor || len(page.Entries) != 1 || len(page.DeletedEntries) != 0 {
			t.Fatalf("v2 page: %s", w.Body)
		}
		item := page.Entries[0]
		if item["id"] != old.ID || item["folderId"] != folder.ID || item["publicId"] != "001234567890" || item["deviceId"] != "registered" || item["note"] != "desk" {
			t.Fatalf("v2 entry: %+v", item)
		}
		for _, field := range []string{"host", "port", "scheme"} {
			if _, ok := item[field]; ok {
				t.Fatalf("unexpected %s in %+v", field, item)
			}
		}
	}
}

func TestServerCardMetadata(t *testing.T) {
	f := newDeviceFixture(t)
	d := f.postV2("", f.serverRegistration(), 201, "")
	c := bookClient{t, f.a, f.cookie}
	folder := c.write(201, "POST", "folders", `{"name":"HQ"}`, 0, "")
	snapshotPage := func() entry {
		w := call(t, f.a, 200, "GET", "/api/v2/snapshot", "", "", f.cookie)
		var got snapshot
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || len(got.Entries) != 1 {
			t.Fatalf("invalid snapshot: %s", w.Body)
		}
		return got.Entries[0]
	}
	card := snapshotPage()
	path := "/api/v2/entries/" + card.ID
	body := fmt.Sprintf(`{"name":"Studio","tags":[" edit "],"note":"test","folderId":%q}`, folder.ID)
	call(t, f.a, 401, "PUT", path, testOrigin, body, nil)
	c.writeAPI(428, "PUT", path, body, 0, "")
	for _, field := range []string{`"publicId":"000000000001"`, `"deviceId":"fake"`, `"host":"host.local"`, `"port":1234`, `"scheme":"https"`} {
		c.writeAPI(400, "PUT", path, "{"+field+","+body[1:], 1, "")
	}
	c.writeAPI(200, "PUT", path, body, 1, "")
	c.writeAPI(412, "PUT", path, body, 1, "")
	c.writeAPI(405, "DELETE", path, "", 2, "")
	now := snapshotPage()
	if now.DeviceID != d.ID || now.PublicID != d.PublicID || now.Name != "Studio" || now.FolderID != folder.ID || now.Note != "test" || !slices.Equal(now.Tags, []string{"edit"}) || now.Host != "" {
		t.Fatal(now)
	}
	c.write(409, "DELETE", "folders/"+folder.ID+"?moveTo=", "", 1, "")
	c.writeAPI(204, "DELETE", "/api/v2/folders/"+folder.ID+"?moveTo=", "", 1, "")
	if now = snapshotPage(); now.FolderID != "" || now.PublicID != d.PublicID || now.Version != 3 {
		t.Fatal(now)
	}
	if len(c.page("snapshot").Entries) != 0 {
		t.Fatal("server entry leaked into v1")
	}
	manual := c.write(201, "POST", "entries", entryBody("manual", "", "example.org"), 0, "")
	c.writeAPI(404, "PUT", "/api/v2/entries/"+manual.ID, `{"name":"oops"}`, 1, "")
}
