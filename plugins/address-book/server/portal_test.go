package main

import (
	"crypto/sha256"
	"encoding/base64"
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
	a.origin = ""
	server := httptest.NewTLSServer(a)
	defer server.Close()
	pin := sha256.Sum256(server.Certificate().RawSubjectPublicKeyInfo)
	cmd := exec.CommandContext(t.Context(), "python3", "../tests/portal.py", server.URL, base64.StdEncoding.EncodeToString(pin[:]))
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
}
