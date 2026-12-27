package main

import (
	"encoding/base64"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func TestNativeClient(t *testing.T) {
	if os.Getenv("TAILREMOTE_NATIVE_TEST") != "1" {
		t.Skip("optional Windows/Linux protocol check")
	}
	t.Run("ChangedOrigin", hostTransition)
	for _, test := range []string{"TestProtocol", "TestServerProtocol", "TestMigrationProtocol"} {
		t.Run(test, func(t *testing.T) {
			a := startTest(t, filepath.Join(t.TempDir(), "server.db"), "001234")
			if test != "TestProtocol" {
				a.signals = newSignalHub(nil)
				defer a.sweepSignals(true)
			}
			server := httptest.NewUnstartedServer(a)
			a.origin = "https://" + server.Listener.Addr().String()
			server.StartTLS()
			defer server.Close()
			cmd := exec.CommandContext(t.Context(), "go", "test", "-count=1", "-race", "-run", "^"+test+"$", "-v", ".")
			cmd.Dir = "../native"
			cmd.Env = append(os.Environ(), "TRBOOK_TEST_URL="+server.URL, "TRBOOK_TEST_CERT="+base64.StdEncoding.EncodeToString(server.Certificate().Raw))
			cmd.Stdout = os.Stdout
			cmd.Stderr = os.Stderr
			if err := cmd.Run(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// Exercise the real Linux host and admin CLI as an unprivileged user.
// The isolated TLS server tests enrollment and WSS without a desktop capture.
func TestLinuxHost(t *testing.T) {
	on, off := os.Getenv("TRBOOK_LINUX_ON"), os.Getenv("TRBOOK_LINUX_OFF")
	if on == "" || off == "" {
		t.Skip("requires both Linux builds")
	}
	a := startTest(t, filepath.Join(t.TempDir(), "server.db"), "001234")
	a.legacyFixture = false
	a.signals = newSignalHub(nil)
	defer a.sweepSignals(true)
	server := httptest.NewUnstartedServer(a)
	a.origin = "https://" + server.Listener.Addr().String()
	server.StartTLS()
	defer server.Close()
	cert := filepath.Join(t.TempDir(), "test.pem")
	if err := os.WriteFile(cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "python3", "../linux/boundary.py", off, on)
	cmd.Env = append(os.Environ(), "TRBOOK_TEST_URL="+server.URL, "SSL_CERT_FILE="+cert)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
}

// Keep the legacy address reserved while its API is offline. At no point
// should the fixture answer both origins or reopen the old database.
func hostTransition(t *testing.T) {
	dir, host := t.TempDir(), t.TempDir()
	path := func(name string) string { return filepath.Join(dir, name) }
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	var active atomic.Pointer[api]
	legacy := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a := active.Load()
		if a == nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		a.ServeHTTP(w, r)
	}))
	legacy.StartTLS()
	defer legacy.Close()
	step := func(name string, s *httptest.Server) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "go", "test", "-count=1", "-race", "-run", "^TestHostTransitionStep$", "-v", ".")
		cmd.Dir = "../native"
		cmd.Env = append(os.Environ(), "TRBOOK_TEST_STEP="+name, "TRBOOK_TEST_HOST="+host, "TRBOOK_TEST_OLD="+legacy.URL, "TRBOOK_TEST_URL="+s.URL, "TRBOOK_TEST_CERT="+base64.StdEncoding.EncodeToString(s.Certificate().Raw))
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v\n%s", name, err, b)
		}
	}
	a := startTest(t, path("old"), "old-test")
	a.origin = legacy.URL
	active.Store(a)
	step("before", legacy)
	active.Store(nil)
	must(backup(t.Context(), a.db, path("before")))
	must(transition(t.Context(), path("new"), []string{path("before")}, "new-test", io.Discard))
	b := startTest(t, path("new"), "new-test")
	b.signals = newSignalHub(nil)
	defer b.sweepSignals(true)
	next := httptest.NewUnstartedServer(b)
	b.origin = "https://" + next.Listener.Addr().String()
	next.StartTLS()
	defer next.Close()
	step("move", next)
	next.Close()
	must(backup(t.Context(), b.db, path("latest")))
	must(transition(t.Context(), path("restored"), []string{path("before"), path("latest")}, "", io.Discard))
	restored := startTest(t, path("restored"), "old-test")
	restored.origin = legacy.URL
	active.Store(restored)
	step("return", legacy)
}
