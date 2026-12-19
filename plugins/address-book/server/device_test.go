package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

const deviceRoot = "/api/v1/devices"
const firstBeat = `{"version":"1.0","host":"mac.example.ts.net","port":7443}`

type wireDevice struct {
	ID, Name, Host, Platform, Version, PendingHost string
	Port, PendingPort                              int
	LastSeen                                       int64
	Online, PinSet, Revoked                        bool
}

type deviceFixture struct {
	t      *testing.T
	a      *api
	now    time.Time
	cookie *http.Cookie
	key    ed25519.PrivateKey
}

func newDeviceFixture(t *testing.T) *deviceFixture {
	dir := t.TempDir()
	t.Setenv("TAILREMOTE_DATA_DIR", dir)
	a := startTest(t, filepath.Join(dir, "server.db"), "001234")
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	f := &deviceFixture{t: t, a: a, now: time.Now(), cookie: signIn(t, a), key: key}
	a.now = func() time.Time { return f.now }
	return f
}

func (f *deviceFixture) registration() string {
	pub := base64.StdEncoding.EncodeToString(f.key.Public().(ed25519.PublicKey))
	return fmt.Sprintf(`{"name":"Mac","platform":"macos","version":"1.0","publicKey":%q,"secret":"001234","host":"mac.example.ts.net","port":7443}`, pub)
}

func (f *deviceFixture) signed(path, body string) *http.Request {
	return f.signedPath(deviceRoot+path, body)
}

func (f *deviceFixture) signedPath(path, body string) *http.Request {
	r := httptest.NewRequest("POST", testOrigin+path, strings.NewReader(body))
	ts, nonce := strconv.FormatInt(f.now.Unix(), 10), rand.Text()
	msg := strings.Join([]string{"POST", r.URL.Path, ts, nonce, body}, "\n")
	sig := ed25519.Sign(f.key, []byte(msg))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", testOrigin)
	r.Header.Set("X-Device-Time", ts)
	r.Header.Set("X-Device-Nonce", nonce)
	r.Header.Set("X-Device-Signature", base64.StdEncoding.EncodeToString(sig))
	return r
}

func (f *deviceFixture) send(r *http.Request, want ...int) wireDevice {
	f.t.Helper()
	w := httptest.NewRecorder()
	f.a.ServeHTTP(w, r)
	if !slices.Contains(want, w.Code) {
		f.t.Fatalf("POST %s got %d expected %v", r.URL.Path, w.Code, want)
	}
	var d wireDevice
	if w.Code < 300 && (json.Unmarshal(w.Body.Bytes(), &d) != nil || d.ID == "") {
		f.t.Fatal("missing device in response")
	}
	return d
}

func (f *deviceFixture) post(path, body string, want ...int) wireDevice {
	f.t.Helper()
	return f.send(f.signed(path, body), want...)
}

func (f *deviceFixture) listOne() wireDevice {
	f.t.Helper()
	var result struct{ Devices []wireDevice }
	w := call(f.t, f.a, 200, "GET", deviceRoot, "", "", f.cookie)
	if json.Unmarshal(w.Body.Bytes(), &result) != nil || len(result.Devices) != 1 {
		f.t.Fatal("expected exactly one device")
	}
	return result.Devices[0]
}

func (f *deviceFixture) admin(args ...string) {
	f.t.Helper()
	if err := run(f.t.Context(), args); err != nil {
		f.t.Fatal(err)
	}
}

func TestDevicePINLifecycle(t *testing.T) {
	f := newDeviceFixture(t)
	d := f.post("", f.registration(), 201, 200)
	pin := "/" + d.ID + "/pin"
	if d.PinSet || !d.Online {
		t.Fatal("expected online device awaiting PIN")
	}
	// A cancelled PIN form makes no request. Resume on the original key.
	again := f.post("", f.registration(), 200, 201)
	if again.ID != d.ID || f.listOne().PinSet {
		t.Fatal("registration retry changed pending device")
	}
	f.post(pin, `{"pin":"12345","confirmation":"12345"}`, 400)
	f.post(pin, `{"pin":"12345a","confirmation":"12345a"}`, 400)
	f.post(pin, `{"pin":"007325","confirmation":"007326"}`, 400)
	if f.listOne().PinSet {
		t.Fatal("invalid PIN became active")
	}
	initial := `{"pin":"007325","confirmation":"007325"}`
	if !f.post(pin, initial, 200).PinSet {
		t.Fatal("missing PIN state")
	}
	f.post(pin, initial, 409)
	f.post(pin, `{"pin":"682945","confirmation":"682945","currentPin":"111111"}`, 401)
	f.post(pin, `{"pin":"682945","confirmation":"682945","currentPin":"007325"}`, 200)
	f.post(pin, `{"pin":"832189","confirmation":"832189","currentPin":"007325"}`, 401)
	for _, path := range []string{deviceRoot, "/api/v1/snapshot", "/api/v1/audit"} {
		response := call(t, f.a, 200, "GET", path, "", "", f.cookie).Body.String()
		for _, s := range []string{`"pin"`, `"pinHash"`, `"secret"`, `"salt"`, `"007325"`, `"682945"`, `"001234"`} {
			if strings.Contains(response, s) {
				t.Fatalf("sensitive field in %s", path)
			}
		}
	}
	f.admin("reset-pin", d.ID)
	if f.listOne().PinSet {
		t.Fatal("local reset did not clear PIN")
	}
	if !f.post(pin, initial, 200).PinSet {
		t.Fatal("cannot set new PIN after reset")
	}
}

func TestDeviceSignatureAndRevocation(t *testing.T) {
	f := newDeviceFixture(t)
	call(t, f.a, 401, "GET", deviceRoot, "", "", nil)
	f.post("", strings.Replace(f.registration(), "001234", "111111", 1), 401)
	d := f.post("", f.registration(), 201, 200)
	beat := "/" + d.ID + "/heartbeat"
	r := f.signed(beat, firstBeat)
	replay := f.signed(beat, firstBeat)
	replay.Header = r.Header.Clone()
	f.send(r, 200)
	f.send(replay, 401)
	future := f.signed(beat, firstBeat)
	f.now = f.now.Add(-121 * time.Second)
	f.send(future, 401)
	past := f.signed(beat, firstBeat)
	f.now = f.now.Add(121 * time.Second)
	f.send(past, 401)
	tampered := f.signed(beat, strings.Replace(firstBeat, "1.0", "1.1", 1))
	tampered.Header = f.signed(beat, firstBeat).Header.Clone()
	f.send(tampered, 401)
	other := newDeviceFixture(t)
	f.send(other.signed(beat, firstBeat), 401)
	f.send(other.signed("/"+d.ID+"/pin", `{"pin":"007325","confirmation":"007325"}`), 401)
	if !f.post("/"+d.ID+"/revoke", "{}", 200).Revoked {
		t.Fatal("device not revoked")
	}
	f.post(beat, firstBeat, 403)
	f.post("", f.registration(), 403)
	if state := f.listOne(); !state.Revoked || state.Online {
		t.Fatal("revoked registration still active")
	}
}

func TestDeviceAddressAndPresence(t *testing.T) {
	f := newDeviceFixture(t)
	d := f.post("", f.registration(), 201, 200)
	beat := "/" + d.ID + "/heartbeat"
	f.now = f.now.Add(91 * time.Second)
	if f.listOne().Online {
		t.Fatal("stale device reported online")
	}
	r := f.signed(beat, firstBeat)
	r.RemoteAddr = "198.51.100.15:5151"
	f.send(r, 200)
	if state := f.listOne(); !state.Online || state.ID != d.ID || state.LastSeen != f.now.Unix() {
		t.Fatal("identity or presence lost after IP change")
	}
	next := f.post(beat, `{"version":"1.1","host":"new.example.ts.net","port":7444}`, 200)
	if next.ID != d.ID || next.Host != d.Host || next.PendingHost != "new.example.ts.net" || next.PendingPort != 7444 {
		t.Fatal("unapproved address change")
	}
	f.admin("approve-address", d.ID, "new.example.ts.net", "7444")
	if current := f.listOne(); current.Host != next.PendingHost || current.Port != 7444 || current.PendingHost != "" {
		t.Fatal("address approval failed")
	}
	var result struct {
		Entries []struct {
			DeviceID, Host string
			Port           int
		}
	}
	snapshot := call(t, f.a, 200, "GET", "/api/v1/snapshot", "", "", f.cookie)
	if err := json.Unmarshal(snapshot.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Entries) != 1 || result.Entries[0].DeviceID != d.ID || result.Entries[0].Host != next.PendingHost || result.Entries[0].Port != 7444 {
		t.Fatal("missing or duplicate linked entry after address change")
	}
	f.admin("revoke", d.ID)
	f.post(beat, firstBeat, 403)
}

func TestDeviceReplacement(t *testing.T) {
	f := newDeviceFixture(t)
	d := f.post("", f.registration(), 201)
	if run(t.Context(), []string{"allow-replacement", d.ID}) == nil {
		t.Fatal("released active address")
	}
	old := f.key
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	f.key = key
	f.post("", f.registration(), 409)
	f.admin("revoke", d.ID)
	f.post("", f.registration(), 409)
	f.admin("allow-replacement", d.ID)
	replacement := f.post("", f.registration(), 201)
	if replacement.ID == d.ID || replacement.PinSet {
		t.Fatal("replacement inherited identity")
	}
	f.key = old
	f.post("", f.registration(), 403)
}

func TestDeviceSnapshot(t *testing.T) {
	f := newDeviceFixture(t)
	d := f.post("", f.registration(), 201)
	pin := "/" + d.ID + "/pin"
	f.post(pin, `{"pin":"001234","confirmation":"001234"}`, 200)
	beat := "/" + d.ID + "/heartbeat"
	r := f.signed(beat, firstBeat)
	replay := f.signed(beat, firstBeat)
	replay.Header = r.Header.Clone()
	f.send(r, 200)
	dir := t.TempDir()
	save, db := filepath.Join(dir, "save.db"), filepath.Join(dir, "server.db")
	if err := backup(t.Context(), f.a.db, save); err != nil {
		t.Fatal(err)
	}
	if err := restore(t.Context(), save, db); err != nil {
		t.Fatal(err)
	}
	f.a = startTest(t, db, "001234")
	f.cookie = signIn(t, f.a)
	if state := f.listOne(); state.ID != d.ID || !state.PinSet || state.Online {
		t.Fatal("invalid restored state")
	}
	f.send(replay, 401)
	f.post(beat, firstBeat, 200)
	f.post(pin, `{"pin":"005555","confirmation":"005555","currentPin":"001234"}`, 200)
}

func TestDevicePINRate(t *testing.T) {
	f := newDeviceFixture(t)
	d := f.post("", f.registration(), 201)
	path := "/" + d.ID + "/pin"
	for range 10 {
		f.post(path, `{}`, 400)
	}
	f.post(path, `{}`, 429)
	f.now = f.now.Add(time.Minute + time.Second)
	f.post(path, `{}`, 400)
}

func TestDeviceLegacyBookEdit(t *testing.T) {
	f := newDeviceFixture(t)
	d := f.post("", f.registration(), 201)
	c := bookClient{t, f.a, f.cookie}
	item := c.page("snapshot").Entries[0]
	path := "entries/" + item.ID
	c.write(409, "PUT", path, entryBody("Mac", "", "another.example.ts.net"), item.Version, "")
	c.write(200, "PUT", path, entryBody("Edited", "", d.Host), item.Version, "")
	page := call(t, f.a, 200, "GET", "/api/v1/snapshot", "", "", f.cookie)
	if !strings.Contains(page.Body.String(), `"deviceId":"`+d.ID+`"`) {
		t.Fatal("old client lost device link")
	}
}

func TestDeviceConcurrentPIN(t *testing.T) {
	f := newDeviceFixture(t)
	d := f.post("", f.registration(), 201)
	results := make(chan int, 2)
	for _, pin := range []string{"000123", "891234"} {
		r := f.signed("/"+d.ID+"/pin", fmt.Sprintf(`{"pin":%q,"confirmation":%q}`, pin, pin))
		go func() {
			w := httptest.NewRecorder()
			f.a.ServeHTTP(w, r)
			results <- w.Code
		}()
	}
	statuses := []int{<-results, <-results}
	slices.Sort(statuses)
	if !slices.Equal(statuses, []int{200, 409}) {
		t.Fatalf("concurrent assignment: %v", statuses)
	}
}

func TestNativePlatforms(t *testing.T) {
	for _, platform := range []string{"windows", "linux", "macos", "unsupported"} {
		t.Run(platform, func(t *testing.T) {
			f := newDeviceFixture(t)
			const path = "/api/v1/capabilities"
			call(t, f.a, 401, "GET", path, "", "", nil)
			var caps struct {
				ManagedAccess int
				Platforms     []string
			}
			if json.Unmarshal(call(t, f.a, 200, "GET", path, "", "", f.cookie).Body.Bytes(), &caps) != nil || caps.ManagedAccess != 1 {
				t.Fatal("missing capabilities")
			}
			supported := platform != "unsupported"
			if slices.Contains(caps.Platforms, platform) != supported {
				t.Fatal("incorrect platform list")
			}
			registration := strings.Replace(f.registration(), "macos", platform, 1)
			if !supported {
				f.post("", registration, 400)
				return
			}
			d := f.post("", registration, 201)
			if d.Platform != platform || f.listOne().Platform != platform {
				t.Fatal("incorrect device platform")
			}
			f.post("/"+d.ID+"/heartbeat", firstBeat, 200)
		})
	}
}
