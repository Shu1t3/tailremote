package native

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// Simulate a pre-capabilities book and a server with storage disabled.
// Use no system credential store even if running in a logged-in desktop.
func TestLegacyAndCachePolicy(t *testing.T) {
	oldVault, oldTransport := credentials, transport
	t.Cleanup(func() { credentials = oldVault; transport = oldTransport })
	credentials = testVault{}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Book-Cache-Seconds", "0")
		switch r.URL.Path {
		case "/api/v1/auth":
			http.SetCookie(w, &http.Cookie{Name: cookieName, Value: "testSession", Path: "/", Secure: true, HttpOnly: true})
			fmt.Fprintf(w, `{"expiresAt":%d}`, time.Now().Unix()+3600)
		case "/api/v1/snapshot":
			fmt.Fprint(w, `{"entries":[{"id":"id","name":"PC","scheme":"https","host":"test.example.net","port":443}],"folders":[],"cursor":1}`)
		case "/api/v1/sessions/current":
			w.WriteHeader(204)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	transport = server.Client()
	p := openPanel(t.TempDir())
	if err := p.login(server.URL, "fake"); err != nil {
		t.Fatal(err)
	}
	if list, err := p.call("list", "", ""); err != nil || !strings.Contains(list, "test.example.net") {
		t.Fatal("missing manual entry", err)
	}
	if _, err := os.Stat(p.file("cache")); !os.IsNotExist(err) {
		t.Fatal("cache was not disabled")
	}
	e, _ := Tailnet("https://pc.example.ts.net")
	if _, _, err := Register(t.TempDir(), server.URL, "linux", "PC", "test", "fake", e); err != errUpgrade {
		t.Fatal("old server not detected", err)
	}
	server.Close()
	if _, err := p.call("list", "", ""); err == nil {
		t.Fatal("offline access after cache disabled")
	}
}

func TestViewerMatchesMac(t *testing.T) {
	mac, err := os.ReadFile("../macos/HostPlugin/Sources/TailAddressBook/ManagedViewer.swift")
	if err != nil {
		t.Fatal(err)
	}
	contents := strings.ReplaceAll(string(mac), "\n    ", "\n")
	if !strings.Contains(contents, strings.TrimSpace(loginPage)) {
		t.Fatal("host login pages have diverged")
	}
}

func TestIndependentPanelOnlyOpensMatchedIDs(t *testing.T) {
	const id = "000012345678"
	e := entry{ID: "entry", DeviceID: "machine", PublicID: id, Endpoint: Endpoint{"https", "other.example.org", 7443}}
	p := panel{serverView: true, session: session{Server: "https://book.example.org"}, snapshot: &snapshot{Entries: map[string]entry{"entry": e}, Devices: map[string]device{}}}
	for _, tc := range []struct {
		public                  string
		offline, revoked, allow bool
	}{
		{id, false, false, true}, {"000012345679", false, false, false}, {id, true, false, false}, {id, false, true, false},
	} {
		p.offline = tc.offline
		p.snapshot.Devices["machine"] = device{Mode: "server", PublicID: tc.public, PinSet: true, State: "online", Revoked: tc.revoked}
		rows := p.rows(id, false)
		if strings.Contains(rows, "other.example.org") || strings.Contains(rows, p.Server+"/#connect="+id) != tc.allow {
			t.Fatal(rows)
		}
	}
}
