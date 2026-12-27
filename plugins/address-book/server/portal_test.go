package main

import (
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestPortal(t *testing.T) {
	a := startTest(t, filepath.Join(t.TempDir(), "book.db"), "001234")
	for _, path := range []string{"/", "/app.js", "/book.js", "/worker.js", "/style.css", "/devices.svg", "/icon.svg"} {
		w := call(t, a, 200, "GET", path, "", "", nil)
		if !strings.Contains(w.Header().Get("Content-Security-Policy"), "frame-ancestors 'none'") || w.Body.Len() == 0 {
			t.Fatal("invalid asset", path)
		}
	}
	call(t, a, 404, "GET", "/server.db", "", "", nil)
	a.disableCache = true
	w := call(t, a, 200, "GET", me, "", "", signIn(t, a))
	if w.Header().Get("X-Book-Cache-Seconds") != "0" {
		t.Fatal("cache policy missing")
	}
}

// The optional browser suite uses the real API over TLS with a disposable database.
func TestPortalBrowser(t *testing.T) {
	if os.Getenv("TAILREMOTE_BROWSER_TEST") != "1" {
		t.Skip("requires Python Playwright")
	}
	a := startTest(t, filepath.Join(t.TempDir(), "book.db"), "001234")
	runPortalBrowser(t, a, "")
}

// Exercise a real signed registration, with its WSS presence supplied by the test.
func TestPortalBrowserServerCard(t *testing.T) {
	if os.Getenv("TAILREMOTE_BROWSER_TEST") != "1" {
		t.Skip("requires Python Playwright")
	}
	f := newDeviceFixture(t)
	d := f.postV2("", f.serverRegistration(), 201, "")
	f.postV2("/"+d.ID+"/pin", `{"pin":"001234","confirmation":"001234"}`, 200, "")
	f.a.signals = newSignalHub(nil)
	f.a.signals.hosts[d.ID] = &signalHost{id: d.ID, control: true, last: f.now.Unix(), commands: signalCommands()}
	runPortalBrowser(t, f.a, d.PublicID)
}

func runPortalBrowser(t *testing.T, a *api, publicID string) {
	t.Helper()
	a.origin = ""
	server := httptest.NewTLSServer(a)
	defer server.Close()
	pin := sha256.Sum256(server.Certificate().RawSubjectPublicKeyInfo)
	cmd := exec.CommandContext(t.Context(), "python3", "../tests/portal.py", server.URL, base64.StdEncoding.EncodeToString(pin[:]), publicID)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
}

func TestViewerHooks(t *testing.T) {
	read := func(name string) []byte {
		data, err := os.ReadFile(filepath.Join("../../../web", name))
		if os.IsNotExist(err) {
			t.Skip("requires upstream web source")
		}
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	html, err := viewerHTML(read("index.html"), "relay.example.test")
	if err != nil || !strings.Contains(string(html), "./bridge.js") || strings.Contains(string(html), "/api/status") || strings.Contains(string(html), "__trStatusFetch") {
		t.Fatal("early status bypasses WSS adapter")
	}
	for _, name := range []string{"session.js", "app.js", "overlay.js", "input-sender.js"} {
		src, err := viewerModule(name, read(name))
		if err != nil || strings.Contains(string(src), "fetch(") || strings.Contains(string(src), "new RTCPeerConnection") {
			t.Fatalf("unadapted module %s, %v", name, err)
		}
		if _, err := viewerModule(name, []byte("unknown version")); err == nil {
			t.Fatal("unrecognized upstream allowed")
		}
	}
	if _, err := viewerHTML([]byte("<script>bad</script>"), ""); err == nil {
		t.Fatal("unrecognized HTML allowed")
	}
}

func TestViewerAccess(t *testing.T) {
	a := startTest(t, filepath.Join(t.TempDir(), "book.db"), "001234")
	cookie := signIn(t, a)
	call(t, a, 404, "GET", "/viewer/bridge.js", "", "", cookie)
	a.signals = newSignalHub(nil)
	for _, path := range []string{"/viewer/bridge.js", "/viewer/api.js", "/viewer/bridge.css", "/viewer/transfer.js"} {
		for _, c := range []*http.Cookie{nil, cookie} {
			req := httptest.NewRequest("GET", testOrigin+path, nil)
			if c != nil {
				req.AddCookie(c)
			}
			res := httptest.NewRecorder()
			a.viewerResource(res, req)
			if c == nil && res.Code != 401 || c != nil && (res.Code != 200 || !strings.Contains(res.Header().Get("Content-Security-Policy"), "frame-ancestors 'none'")) {
				t.Fatalf("viewer access %s: %d", path, res.Code)
			}
		}
	}
}
