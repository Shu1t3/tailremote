package native

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type testVault map[string]string

func (v testVault) store(scope, token string) string { v[scope] = token; return "handle" }
func (v testVault) load(scope, handle string) string { return v[scope] }
func (v testVault) remove(scope, handle string)      { delete(v, scope) }

// Run via server/TestNativeClient. Trust only the ephemeral server certificate.
func testOriginURL(t *testing.T) string {
	t.Helper()
	old := transport.Transport
	t.Cleanup(func() { transport.Transport = old })
	server := os.Getenv("TRBOOK_TEST_URL")
	if server == "" {
		t.Skip("requires temporary TLS server")
	}
	der, err := base64.StdEncoding.DecodeString(os.Getenv("TRBOOK_TEST_CERT"))
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(cert)
	transport.Transport = &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots}}
	return server
}

func TestProtocol(t *testing.T) {
	credentials = testVault{}
	server := testOriginURL(t)
	for _, platform := range []string{"windows", "linux"} {
		t.Run(platform, func(t *testing.T) {
			dir, profile := t.TempDir(), t.TempDir()
			origin := "https://" + platform + ".office.ts.net:7443"
			e, err := Tailnet(origin)
			if err != nil {
				t.Fatal(err)
			}
			d, state, err := Register(dir, server, platform, "Host "+platform, "test", "001234", e)
			if err != nil || state.PinSet {
				t.Fatal(state, err)
			}
			if d.PIN("012345", "012345", "") != nil {
				t.Fatal("PIN")
			}
			if err = os.WriteFile(filepath.Join(dir, "managed"), nil, 0600); err != nil {
				t.Fatal(err)
			}
			call := func(op string, args ...string) string {
				t.Helper()
				target := dir
				if strings.HasPrefix(op, "panel:") {
					target = profile
					op = strings.TrimPrefix(op, "panel:")
				}
				var fields [4]string
				copy(fields[:], args)
				result, err := Dispatch(op, target, fields[0], fields[1], fields[2], fields[3])
				if err != nil {
					t.Fatalf("%s: %v", op, err)
				}
				return result
			}
			reject := func(op, a, b, c, d string) {
				t.Helper()
				if _, err := Dispatch(op, dir, a, b, c, d); err == nil {
					t.Fatalf("unexpected success: %s", op)
				}
			}
			call("panel:login", server, "001234")
			if !strings.Contains(call("panel:list", platform), origin) {
				t.Fatal("missing registration")
			}
			call("panel:add", "Manual "+platform, "http://192.168.10.1:8888")
			var list struct{ Entries []row }
			if json.Unmarshal([]byte(call("panel:list", "Manual "+platform)), &list) != nil || len(list.Entries) != 1 {
				t.Fatal("incremental update")
			}
			call("panel:favorite", list.Entries[0].ID)
			if !strings.Contains(call("panel:filter", "", "1"), "Manual "+platform) {
				t.Fatal("favorite")
			}
			p := openPanel(profile)
			for _, path := range []string{p.file("cache"), p.sessionFile()} {
				data, err := os.ReadFile(path)
				if err != nil || p.Token == "" || strings.Contains(string(data), p.Token) || strings.Contains(string(data), "Manual ") {
					t.Fatal("unprotected disk state", err)
				}
			}
			if !p.offline || p.snapshot == nil || !strings.Contains(p.rows("", false), `"offline":true`) || !strings.Contains(p.rows("", false), origin) {
				t.Fatal("offline cache")
			}
			if json.Unmarshal([]byte(p.rows("", false)), &list) != nil || len(list.Entries) == 0 {
				t.Fatal("missing cached rows")
			}
			for _, r := range list.Entries {
				if r.URL != "" || r.Address == "" {
					t.Fatal("offline address must be display-only")
				}
			}
			if _, err := p.call("add", "blocked", origin); err == nil {
				t.Fatal("offline mutation")
			}
			if openPanel(t.TempDir()).snapshot != nil {
				t.Fatal("cache scope")
			}
			call("host", origin, "test")
			defer call("stop")
			reject("allow", origin, "", "GET", "/api/status")
			challenge := call("begin", origin)
			cookie, link, ok := strings.Cut(challenge, "\n")
			if !ok {
				t.Fatal("challenge")
			}
			var address struct{ Portal string }
			if json.Unmarshal([]byte(link), &address) != nil || !strings.HasPrefix(address.Portal, server+"/#access=") {
				t.Fatal("portal")
			}
			if call("poll", origin, cookie) != `{"approved":false}` {
				t.Fatal("pending")
			}
			_, request, _ := strings.Cut(address.Portal, "#access=")
			if _, err = p.api().request("POST", "access-requests/"+request, map[string]string{"pin": "012345"}, nil); err != nil {
				t.Fatal(err)
			}
			if call("poll", origin, cookie) != `{"approved":true}` {
				t.Fatal("approval")
			}
			reject("allow", origin, cookie+"; "+cookie, "GET", "/api/status")
			reject("allow", "https://other.office.ts.net", cookie, "GET", "/api/status")
			reject("allow", origin, cookie, "GET", "/api/files/download")
			reject("allow", origin, cookie, "POST", "/api/wake")
			reject("reserve", origin, cookie, `{"switchDirection":true,"switchDirection":false}`, "")
			call("allow", origin, cookie, "GET", "/api/status")
			reservation := call("reserve", origin, cookie, "{}")
			reject("reserve", origin, cookie, "{}", "")
			call("bind", reservation, "mine")
			call("connected", "mine")
			reject("allow", origin, cookie, "DELETE", "/api/sessions/other")
			call("allow", origin, cookie, "GET", "/api/sessions/mine/stats")
			call("panel:logout")
			if openPanel(profile).snapshot != nil {
				t.Fatal("logout retained cache")
			}
			value, _ := hosts.Load(dir)
			h := value.(*host)
			h.Lock()
			for _, g := range h.grants {
				g.next = time.Now()
			}
			h.Unlock()
			limit := time.Now().Add(3 * time.Second)
			for call("expired") != "mine" {
				if time.Now().After(limit) {
					t.Fatal("media not closed on logout")
				}
				time.Sleep(10 * time.Millisecond)
			}
			reject("allow", origin, cookie, "GET", "/api/status")
			if err = d.Revoke(); err != nil {
				t.Fatal(err)
			}
			reject("begin", origin, "", "", "")
		})
	}
}

func TestBoundaries(t *testing.T) {
	for _, raw := range []string{"http://test.ts.net", "https://x@y.ts.net", "https://a.ts.net/secret", "https://a.ts.net:99999", "https://a.ts.net?q", "https://a.ts.net.bad", "https://a.ts.net#token", "https://a.ts.net\\path"} {
		if _, err := Tailnet(raw); err == nil {
			t.Fatal(raw)
		}
	}
	data, err := safeStatus(`{"name":"PC","sessions":[{"id":"other"}],"lan":["private"],"direct":"secret"}`)
	if err != nil || strings.Contains(data, "other") || strings.Contains(data, "private") || strings.Contains(data, "secret") {
		t.Fatal(data, err)
	}
	h := host{grants: map[string]*grant{"expired": {deadline: time.Now(), session: "end"}}}
	if h.tick(time.Now()) != "end" || h.tick(time.Now()) != "" {
		t.Fatal("timeout")
	}
}

func BenchmarkPanel(b *testing.B) {
	for _, n := range []int{1000, 10000} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			p := panel{snapshot: &snapshot{Entries: map[string]entry{}}}
			for i := range n {
				id := fmt.Sprintf("%05d", i)
				p.snapshot.Entries[id] = entry{ID: id, Name: "Host " + id, Endpoint: Endpoint{"https", "office.ts.net", 7443}}
			}
			b.ResetTimer()
			for range b.N {
				p.rows("host", false)
			}
		})
	}
}
