//go:build !windows

package native

import (
	"bytes"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Shu1t3/tailremote/plugins/address-book/native/remote"
	"github.com/gorilla/websocket"
)

func TestServerProtocol(t *testing.T) {
	server := testOriginURL(t)
	old := websocket.DefaultDialer
	websocket.DefaultDialer = &websocket.Dialer{TLSClientConfig: transport.Transport.(*http.Transport).TLSClientConfig}
	defer func() { websocket.DefaultDialer = old }()
	dir := t.TempDir()
	info, err := RegisterServer(dir, server, "Windows", "001234")
	if err != nil || info.PinSet || info.Active || !publicID.MatchString(info.PublicID) {
		t.Fatal(info, err)
	}
	again, err := RegisterServer(dir, server, "Windows", "001234")
	if err != nil || again != info {
		t.Fatal("repeat", again, err)
	}
	if _, err = LoadServer(dir); err == nil {
		t.Fatal("pending registration enabled")
	}
	if err = ServerPIN(dir, "000123", "000123", ""); err != nil {
		t.Fatal(err)
	}
	if err = ServerPIN(dir, "000124", "000124", "000123"); err != nil {
		t.Fatal(err)
	}
	if _, err = LoadServer(dir); err == nil {
		t.Fatal("missing probe")
	}
	raw, err := os.ReadFile(filepath.Join(dir, markerValue))
	if err != nil || bytes.Contains(raw, []byte(`"000124"`)) || bytes.Contains(raw, []byte(`"001234"`)) {
		t.Fatal("invalid persistence")
	}
	a := api{server: server}
	auth, err := a.request("POST", "auth", map[string]string{"secret": "001234"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	a.token = auth.token
	panel := panel{dir: t.TempDir(), session: session{Token: a.token, Server: server, ExpiresAt: time.Now().Unix() + 60}}
	rows, err := panel.call("list2", info.PublicID, "")
	if err != nil || !strings.Contains(rows, info.PublicID) || strings.Contains(rows, "#connect=") {
		t.Fatal("offline v2 panel", rows, err)
	}
	if rows, err = panel.call("list", "", ""); err != nil || strings.Contains(rows, info.PublicID) {
		t.Fatal("v1 panel exposed ID", err)
	}
	show := func(url string) {
		if url != server+"/#probe="+info.PublicID {
			t.Fatal("wrong probe URL")
		}
		var grant struct{ ID, TabKey string }
		path := "/api/v2/access-requests"
		for i := 0; i < 20; i++ {
			_, err = a.wire("POST", path, map[string]any{"publicId": info.PublicID, "signalingVersion": 1, "policy": "auto", "probe": true, "commands": []string{"status", "start", "offer", "answer", "end"}}, &grant)
			if err == nil {
				break
			}
			if err.Error() != "host_offline" {
				t.Fatal("probe request", err)
			}
			time.Sleep(time.Millisecond * 10)
		}
		var result struct {
			Probe  bool
			Ticket string
		}
		_, err = a.wire("POST", path+"/"+grant.ID, map[string]string{"pin": "000124", "tabKey": grant.TabKey}, &result)
		if err != nil || !result.Probe || result.Ticket != "" {
			t.Fatal("probe", result, err)
		}
	}
	if err = EnableServer(dir, show, func() bool { return false }); err == nil {
		t.Fatal("no local approval")
	}
	if err = EnableServer(dir, show, func() bool { return true }); err != nil {
		t.Fatal("enable", err)
	}
	release, err := AcquireServer(dir)
	if err != nil {
		t.Fatal(err)
	}
	d, err := LoadServer(dir)
	if err != nil || d.PublicID != info.PublicID {
		t.Fatal("restart", err)
	}
	if err = DisableServer(dir, true); err == nil {
		t.Fatal("failed to protect live host")
	}
	host := remote.Start(d.Server, d.ID, d.PublicID, d.Seed, 1)
	defer host.Stop()
	for range 30 {
		rows, err = panel.call("list2", info.PublicID, "")
		if err != nil || strings.Contains(rows, "/#connect="+info.PublicID) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	host.Stop()
	if err != nil || !strings.Contains(rows, "/#connect="+info.PublicID) {
		t.Fatal("missing portal URL", err)
	}
	release()
	if err = RevokeServer(dir); err != nil {
		t.Fatal(err)
	}
	if _, err = LoadServer(dir); err == nil || !serverMarker(dir) {
		t.Fatal("revocation must maintain enforcement")
	}
	if err = DisableServer(dir, false); err != nil {
		t.Fatal(err)
	}
	if _, err = ServerState(dir); !errors.Is(err, os.ErrNotExist) || !absent(filepath.Join(dir, "managed")) {
		t.Fatal("disable", err)
	}
}

func TestServerStorage(t *testing.T) {
	dir := t.TempDir()
	if os.WriteFile(filepath.Join(dir, "managed"), nil, 0600) != nil {
		t.Fatal("v1 marker")
	}
	if err := DisableServer(dir, true); err == nil {
		t.Fatal("removed v1 marker")
	}
	if os.WriteFile(filepath.Join(dir, "managed"), []byte(markerValue), 0600) != nil {
		t.Fatal("v2 marker")
	}
	if err := os.WriteFile(filepath.Join(dir, markerValue), []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadServer(dir); err == nil {
		t.Fatal("corrupt key")
	}
	if err := DisableServer(dir, false); err == nil {
		t.Fatal("silent recovery")
	}
	if err := DisableServer(dir, true); err != nil {
		t.Fatal(err)
	}
	logs, _ := filepath.Glob(filepath.Join(dir, "recovery-*.log"))
	if len(logs) != 1 || !absent(filepath.Join(dir, "managed")) {
		t.Fatal("recovery")
	}
}

// Simulate both failure before commit and loss of the reply after commit.
type interruptedMode struct {
	http.RoundTripper
	commit bool
}

func (m interruptedMode) RoundTrip(req *http.Request) (*http.Response, error) {
	if !strings.HasSuffix(req.URL.Path, "/mode") {
		return m.RoundTripper.RoundTrip(req)
	}
	if m.commit {
		res, err := m.RoundTripper.RoundTrip(req)
		if err != nil {
			return nil, err
		}
		res.Body.Close()
		if res.StatusCode != 200 {
			return nil, errProtocol
		}
	} else {
		req.Body.Close()
	}
	return nil, errOffline
}

func TestMigrationProtocol(t *testing.T) {
	server := testOriginURL(t)
	dir := t.TempDir()
	e, _ := Tailnet("https://windows.office.ts.net:7443")
	d, _, err := Register(dir, server, nativePlatform(), "Test", "trbook/1", "001234", e)
	if err != nil {
		t.Fatal(err)
	}
	if err = d.PIN("012345", "012345", ""); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(dir, "managed")
	if err = os.WriteFile(marker, nil, 0600); err != nil {
		t.Fatal(err)
	}
	confirm := func(m Migration) bool { return m.From == server && m.To == server }
	migrate := func() error { return Transition(dir, server, "001234", false, confirm) }
	rollback := func() error { return Transition(dir, "", "001234", true, confirm) }
	if err = Transition(dir, server, "001234", false, func(Migration) bool { return false }); err == nil || !absent(filepath.Join(dir, markerValue)) {
		t.Fatal("cancel")
	}
	original := transport.Transport
	for _, committed := range []bool{false, true} {
		transport.Transport = interruptedMode{original, committed}
		err = migrate()
		transport.Transport = original
		if !errors.Is(err, errOffline) || !serverMarker(dir) || !absent(filepath.Join(dir, "device.json")) {
			t.Fatal("not fail closed", err)
		}
		if _, err = LoadServer(dir); err == nil {
			t.Fatal("pending migration enabled")
		}
		if err = Transition(dir, "https://other.invalid", "001234", false, func(Migration) bool { return true }); err == nil {
			t.Fatal("retargeted migration")
		}
		if !committed {
			if err = rollback(); err != nil {
				t.Fatal("rollback", err)
			}
			restored, err := Load(dir)
			b, readErr := os.ReadFile(marker)
			if err != nil || readErr != nil || len(b) != 0 || restored.ID != d.ID || !bytes.Equal(restored.Seed, d.Seed) {
				t.Fatal("invalid rollback")
			}
		}
	}
	if err = migrate(); err != nil {
		t.Fatal("resume", err)
	}
	c, err := readServer(dir)
	if err != nil || c.Active || !c.PinSet || c.ID != d.ID || !bytes.Equal(c.Seed, d.Seed) || !publicID.MatchString(c.PublicID) {
		t.Fatal("lost identity", err)
	}
	if err = rollback(); err == nil || !serverMarker(dir) {
		t.Fatal("v2 server allowed rollback")
	}
	if _, err = d.Heartbeat(e, "test"); err == nil {
		t.Fatal("legacy heartbeat still accepted")
	}
	if err = ServerPIN(dir, "012346", "012346", "012345"); err != nil {
		t.Fatal("old pin lost", err)
	}
	if err = RevokeServer(dir); err != nil {
		t.Fatal(err)
	}
	if _, err = MigrationState(dir); err == nil || !serverMarker(dir) {
		t.Fatal("revoked key eligible for rollback")
	}
}

// Driven by TestNativeClient across separate processes to exercise on-disk
// restart and rollback, with two distinct HTTPS origins and real snapshots.
func TestHostTransitionStep(t *testing.T) {
	server := testOriginURL(t)
	dir, old := os.Getenv("TRBOOK_TEST_HOST"), os.Getenv("TRBOOK_TEST_OLD")
	if dir == "" || old == "" {
		t.Skip("requires transition fixture")
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	accept := func(m Migration) bool { return m.From == old && m.To != "" && m.To != old }
	switch os.Getenv("TRBOOK_TEST_STEP") {
	case "before":
		e, err := Tailnet("https://work.office.ts.net:7443")
		must(err)
		d, _, err := Register(dir, server, nativePlatform(), "Work", "trbook/1", "old-test", e)
		must(err)
		must(d.PIN("000012", "000012", ""))
		must(os.WriteFile(filepath.Join(dir, "managed"), nil, 0600))
	case "move":
		must(Transition(dir, server, "new-test", false, accept))
		if _, err := LoadServer(dir); err == nil {
			t.Fatal("enabled without probe")
		}
		must(ServerPIN(dir, "000013", "000013", "000012"))
	case "return":
		must(Transition(dir, "", "old-test", true, accept))
		d, err := Load(dir)
		must(err)
		if d.Server != old || !absent(filepath.Join(dir, markerValue)) {
			t.Fatal("incomplete return")
		}
		b, err := os.ReadFile(filepath.Join(dir, "managed"))
		must(err)
		if len(b) != 0 {
			t.Fatal("not managed v1")
		}
		must(d.PIN("000014", "000014", "000013"))
	default:
		t.Fatal("unknown phase")
	}
}

func TestServerModeLock(t *testing.T) {
	dir := t.TempDir()
	release, err := AcquireServer(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if _, err = RegisterServer(dir, "https://book.example.org", "host", "tr1_"+strings.Repeat("x", 43)); err == nil {
		t.Fatal("registration with live host lock")
	}
	if !absent(filepath.Join(dir, markerValue)) || !absent(filepath.Join(dir, "managed")) {
		t.Fatal("busy host modified")
	}
	if err = EnableServer(dir, func(string) { t.Fatal("probe with live host lock") }, func() bool { return true }); err == nil {
		t.Fatal("activation with live host lock")
	}
}

func TestServerFileReplacement(t *testing.T) {
	dir := t.TempDir()
	key := filepath.Join(dir, markerValue)
	other := filepath.Join(dir, "other")
	if err := os.WriteFile(other, []byte("existing"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, key); err != nil {
		t.Fatal(err)
	}
	if err := putServerFile(key, []byte("new")); err != nil {
		t.Fatal(err)
	}
	if err := checkServerFile(key); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(other); err != nil || string(data) != "existing" {
		t.Fatal("unexpected target modification", err)
	}
}
