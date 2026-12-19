package main

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func (f *deviceFixture) serverRegistration() string {
	pub := base64.StdEncoding.EncodeToString(f.key.Public().(ed25519.PublicKey))
	return fmt.Sprintf(`{"name":"Mac","platform":"macos","version":"2.0","publicKey":%q,"secret":"001234","mode":"server","signalingVersion":1}`, pub)
}

func (f *deviceFixture) postV2(path, body string, status int, code string) deviceV2 {
	f.t.Helper()
	w := httptest.NewRecorder()
	f.a.ServeHTTP(w, f.signedPath(devicesV2+path, body))
	var got struct {
		deviceV2
		Code string
	}
	if w.Code != status || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Code != code {
		f.t.Fatalf("%s: got %d %s, expected %d %s", path, w.Code, got.Code, status, code)
	}
	return got.deviceV2
}

func TestServerIdentity(t *testing.T) {
	f := newDeviceFixture(t)
	body := f.serverRegistration()
	d := f.postV2("", body, 201, "")
	if d.ID == "" || d.State != "pin_required" || !publicIDPattern.MatchString(d.PublicID) || d.Mode != "server" {
		t.Fatal(d)
	}
	req := f.signedPath(devicesV2, body)
	req.RemoteAddr = "192.0.2.21:443"
	f.send(req, 200)
	replay := f.signedPath(devicesV2, body)
	replay.Header = req.Header.Clone()
	f.send(replay, 401)
	if err := migrate(t.Context(), f.a.db, "001234", f.now.Unix()); err != nil {
		t.Fatal(err)
	}
	if got := f.postV2("", body, 200, ""); got != d {
		t.Fatal("identity changed")
	}
	pin := "/" + d.ID + "/pin"
	initial := `{"pin":"001234","confirmation":"001234"}`
	active := f.postV2(pin, initial, 200, "")
	if !active.PINSet || active.State != "control_disabled" {
		t.Fatal(active)
	}
	f.postV2(pin, initial, 409, "pin_already_set")
	f.post("", f.registration(), 409)
	f.post(pin, initial, 409)
	f.post("/"+d.ID+"/heartbeat", firstBeat, 409)
	f.post("/"+d.ID+"/access-requests", endpoint, 409)
	lookup := devicesV2 + "/" + d.PublicID
	call(t, f.a, 401, "GET", lookup, "", "", nil)
	call(t, f.a, 404, "GET", devicesV2+"/1234", "", "", f.cookie)
	call(t, f.a, 404, "GET", "/api/v2/ws/host", "", "", f.cookie)
	var found deviceV2
	w := call(t, f.a, 200, "GET", lookup, "", "", f.cookie)
	if json.Unmarshal(w.Body.Bytes(), &found) != nil || found != active || w.Header().Get("X-Book-Cache-Seconds") != "0" {
		t.Fatal("lookup")
	}
	legacy := bookClient{t, f.a, f.cookie}
	if len(legacy.page("snapshot").Entries) != 0 || !strings.Contains(call(t, f.a, 200, "GET", deviceRoot, "", "", f.cookie).Body.String(), `"devices":[]`) {
		t.Fatal("v1 exposed server host")
	}
	legacy.write(404, "POST", "entries", fmt.Sprintf(`{"name":"test","deviceId":%q,"scheme":"https","host":"mac.example.ts.net","port":7443}`, d.ID), 0, "")
	var snap snapshot
	w = call(t, f.a, 200, "GET", "/api/v2/snapshot", "", "", f.cookie)
	if json.Unmarshal(w.Body.Bytes(), &snap) != nil || len(snap.Entries) != 1 || snap.Entries[0].PublicID != d.PublicID || strings.Contains(w.Body.String(), `"host"`) {
		t.Fatal("invalid book link")
	}
	if got := f.postV2("/"+d.ID+"/revoke", "{}", 200, ""); got.State != "revoked" || got.PINSet {
		t.Fatal(got)
	}
	f.postV2("", body, 403, "device_revoked")
	_, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	f.key = key
	f.postV2(pin, initial, 401, "unauthorized")
	if next := f.postV2("", f.serverRegistration(), 201, ""); next.ID == d.ID || next.PublicID == d.PublicID {
		t.Fatal("reused revoked identity")
	}
}

func TestServerVersionAndMode(t *testing.T) {
	f := newDeviceFixture(t)
	body := f.serverRegistration()
	caps := call(t, f.a, 200, "GET", "/api/v1/capabilities", "", "", f.cookie).Body.String()
	for _, s := range []string{`"managedAccess":1`, `"registrationById":true`, `"connectById":false`, `"signalingVersion":1`, `"commands":[]`, `"relay":false`} {
		if !strings.Contains(caps, s) {
			t.Fatal(caps)
		}
	}
	f.postV2("", strings.Replace(body, `"signalingVersion":1`, `"signalingVersion":9`, 1), 409, "unsupported_version")
	f.postV2("", strings.Replace(body, `"server"`, `"unknown"`, 1), 400, "invalid_mode")
	f.postV2("", strings.Replace(body, `"001234"`, `"001235"`, 1), 401, "unauthorized")
	f.postV2("", `{"host":"example.ts.net",`+body[1:], 400, "invalid_body")
	call(t, f.a, 403, "POST", devicesV2, "https://other.invalid", body, nil)
	call(t, f.a, 401, "POST", devicesV2, testOrigin, body, f.cookie)
	if got := call(t, f.a, 200, "GET", devicesV2, "", "", f.cookie).Body.String(); !strings.Contains(got, `"devices":[]`) {
		t.Fatal("unexpected registration")
	}
}

func TestExplicitModeSwitch(t *testing.T) {
	f, base := accessFixture(t)
	request := f.access(base+"access-requests", endpoint, 200)
	old := f.listOne()
	c := bookClient{t, f.a, f.cookie}
	before := c.page("snapshot")
	var list struct{ Devices []deviceV2 }
	if json.Unmarshal(call(t, f.a, 200, "GET", devicesV2, "", "", f.cookie).Body.Bytes(), &list) != nil || len(list.Devices) != 1 || list.Devices[0].Mode != "tailscale" {
		t.Fatal("legacy mode")
	}
	code := list.Devices[0].PublicID
	change := fmt.Sprintf(`{"mode":"server","signalingVersion":1,"secret":"001234","publicId":%q}`, code)
	f.postV2("", f.serverRegistration(), 409, "mode_conflict")
	f.postV2(base+"mode", strings.Replace(change, code, string('0'+(code[0]-'0'+1)%10)+code[1:], 1), 409, "identity_mismatch")
	call(t, f.a, 401, "POST", devicesV2+base+"mode", testOrigin, change, f.cookie)
	if f.listOne() != old {
		t.Fatal("implicit mode change")
	}
	d := f.postV2(base+"mode", change, 200, "")
	if d.ID != old.ID || d.PublicID != code || !d.PINSet || d.Mode != "server" {
		t.Fatal(d)
	}
	f.postV2(base+"mode", change, 200, "")
	call(t, f.a, 403, "GET", accessPath+request.ID, "", "", f.cookie)
	f.post(base+"heartbeat", firstBeat, 409)
	f.postV2(base+"pin", `{"currentPin":"001234","pin":"000002","confirmation":"000002"}`, 200, "")
	path := fmt.Sprintf("changes?after=%d", before.Cursor)
	if got := c.page(path); len(got.Entries) != 0 || !slices.Equal(got.DeletedEntries, []string{before.Entries[0].ID}) {
		t.Fatal(got)
	}
	var got delta
	w := call(t, f.a, 200, "GET", "/api/v2/"+path, "", "", f.cookie)
	if json.Unmarshal(w.Body.Bytes(), &got) != nil || len(got.Entries) != 1 || got.Entries[0].ID != before.Entries[0].ID || got.Entries[0].PublicID != code || got.Entries[0].Version != 2 || strings.Contains(w.Body.String(), ".ts.net") {
		t.Fatal("invalid converted link")
	}
}

func TestConcurrentServerRegistration(t *testing.T) {
	f := newDeviceFixture(t)
	const attempts = 5
	replies := make(chan *httptest.ResponseRecorder, attempts)
	start := make(chan struct{})
	for range attempts {
		req := f.signedPath(devicesV2, f.serverRegistration())
		go func() {
			<-start
			w := httptest.NewRecorder()
			f.a.ServeHTTP(w, req)
			replies <- w
		}()
	}
	close(start)
	var first deviceV2
	created := 0
	for range attempts {
		w := <-replies
		var got deviceV2
		if (w.Code != 200 && w.Code != 201) || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.ID == "" || !publicIDPattern.MatchString(got.PublicID) {
			t.Fatalf("invalid concurrent response %d", w.Code)
		}
		if w.Code == 201 {
			created++
		}
		if first.ID == "" {
			first = got
		}
		if first != got {
			t.Fatal("different identities for the same key")
		}
	}
	var count int
	if err := f.a.db.QueryRow("SELECT count(*) FROM book_items").Scan(&count); err != nil || count != 1 || created != 1 {
		t.Fatalf("created=%d links=%d err=%v", created, count, err)
	}
}

func TestModeSwitchRollback(t *testing.T) {
	f, base := accessFixture(t)
	req := f.access(base+"access-requests", endpoint, 200)
	old := f.listOne()
	var code string
	if err := f.a.db.QueryRow("SELECT public_id FROM devices WHERE id=?", old.ID).Scan(&code); err != nil {
		t.Fatal(err)
	}
	if _, err := f.a.db.Exec(`CREATE TRIGGER reject_conversion BEFORE UPDATE ON book_items
 BEGIN SELECT RAISE(ABORT,'test failure'); END`); err != nil {
		t.Fatal(err)
	}
	change := fmt.Sprintf(`{"mode":"server","signalingVersion":1,"secret":"001234","publicId":%q}`, code)
	f.postV2(base+"mode", change, 503, "unavailable")
	if f.listOne() != old {
		t.Fatal("registration changed after failed conversion")
	}
	call(t, f.a, 200, "POST", accessPath+req.ID, testOrigin, approvePIN, f.cookie)
	if got := (bookClient{t, f.a, f.cookie}).page("snapshot"); len(got.Entries) != 1 || got.Entries[0].Host != old.Host {
		t.Fatal("lost legacy link")
	}
}
