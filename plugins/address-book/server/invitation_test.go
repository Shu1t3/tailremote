package main

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func (f *deviceFixture) invite() string {
	f.t.Helper()
	w := call(f.t, f.a, 201, "POST", invitationsPath, testOrigin, "", f.cookie)
	var response struct {
		Token     string
		ExpiresAt int64
	}
	if json.Unmarshal(w.Body.Bytes(), &response) != nil || response.ExpiresAt != f.now.Unix()+600 || !strings.HasPrefix(response.Token, "tr1_") {
		f.t.Fatal("invalid invitation")
	}
	raw, err := base64.RawURLEncoding.DecodeString(response.Token[4:])
	if err != nil || len(raw) != 32 {
		f.t.Fatal("invalid token")
	}
	return response.Token
}

func TestInvitation(t *testing.T) {
	f := newDeviceFixture(t)
	f.a.legacyFixture = false
	call(t, f.a, 401, "POST", invitationsPath, testOrigin, "", nil)
	call(t, f.a, 403, "POST", invitationsPath, "https://other.invalid", "", f.cookie)
	call(t, f.a, 405, "GET", invitationsPath, testOrigin, "", f.cookie)
	call(t, f.a, 400, "POST", invitationsPath, testOrigin, "{}", f.cookie)
	token := f.invite()
	call(t, f.a, 401, "POST", auth, testOrigin, `{"secret":"`+token+`"}`, nil)
	body := strings.Replace(f.serverRegistration(), "001234", token, 1)
	body = strings.Replace(body, "macos", "linux", 1)
	unsigned := f.signedPath(devicesV2, body)
	unsigned.Header.Del("X-Device-Signature")
	f.send(unsigned, 401)
	f.postV2("", strings.Replace(body, "server", "other", 1), 400, "invalid_mode")
	d := f.postV2("", body, 201, "")
	if d.State != "pin_required" || d.Mode != "server" || d.PINSet {
		t.Fatal(d)
	}
	f.postV2("", body, 401, "unauthorized")
	d = f.postV2("/"+d.ID+"/pin", `{"pin":"123456","confirmation":"123456"}`, 200, "")
	if !d.PINSet || d.Platform != "linux" {
		t.Fatal(d)
	}
	f.a.signals = newSignalHub(nil)
	l := &signalLab{deviceFixture: f, d: d, server: httptest.NewTLSServer(f.a), policy: "auto"}
	t.Cleanup(func() { l.server.Close(); f.a.sweepSignals(true) })
	l.clock.Store(f.now.Unix())
	l.connect(true)
	l.request(false, 201)
}

func TestInvitationExpiry(t *testing.T) {
	f := newDeviceFixture(t)
	first := strings.Replace(f.serverRegistration(), "001234", f.invite(), 1)
	f.now = f.now.Add(600 * time.Second)
	f.postV2("", first, 401, "unauthorized")
	second := strings.Replace(f.serverRegistration(), "001234", f.invite(), 1)
	call(t, f.a, 204, "DELETE", me, testOrigin, "", f.cookie)
	f.postV2("", second, 401, "unauthorized")
}

func TestInvitationRace(t *testing.T) {
	f := newDeviceFixture(t)
	token := f.invite()
	start := make(chan struct{})
	results := make(chan int, 8)
	for range 8 {
		_, key, err := ed25519.GenerateKey(nil)
		if err != nil {
			t.Fatal(err)
		}
		f.key = key
		req := f.signedPath(devicesV2, strings.Replace(f.serverRegistration(), "001234", token, 1))
		go func() {
			<-start
			w := httptest.NewRecorder()
			f.a.ServeHTTP(w, req)
			results <- w.Code
		}()
	}
	close(start)
	counts := map[int]int{}
	for range 8 {
		counts[<-results]++
	}
	var n int
	if err := f.a.db.QueryRow("SELECT COUNT(*) FROM devices").Scan(&n); err != nil || n != 1 || counts[401] != 7 || counts[201] != 1 {
		t.Fatalf("devices=%d responses=%v err=%v", n, counts, err)
	}
}

func TestRetiredDeviceRoutes(t *testing.T) {
	f := newDeviceFixture(t)
	d := f.post("", f.registration(), 201)
	f.a.legacyFixture = false
	f.post("", f.registration(), 404)
	f.post("/"+d.ID+"/heartbeat", firstBeat, 404)
	f.post("/"+d.ID+"/access-requests", endpoint, 404)
	call(t, f.a, 404, "GET", accessPath+"old", "", "", f.cookie)
	call(t, f.a, 404, "POST", accessPath+"old", testOrigin, "{}", f.cookie)
	call(t, f.a, 200, "GET", devicePath, "", "", f.cookie)
	var old struct{ Devices []deviceV2 }
	list := call(t, f.a, 200, "GET", devicesV2, "", "", f.cookie)
	if json.Unmarshal(list.Body.Bytes(), &old) != nil || len(old.Devices) != 1 {
		t.Fatal("missing legacy record")
	}
	f.postV2("/"+d.ID+"/mode", `{"mode":"server","signalingVersion":1,"secret":"001234","publicId":"`+old.Devices[0].PublicID+`"}`, 200, "")
}
