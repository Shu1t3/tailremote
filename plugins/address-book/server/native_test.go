package main

import (
	"encoding/base64"
	"encoding/pem"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestNativeClient(t *testing.T) {
	if os.Getenv("TAILREMOTE_NATIVE_TEST") != "1" {
		t.Skip("optional Windows/Linux protocol check")
	}
	a := startTest(t, filepath.Join(t.TempDir(), "server.db"), "001234")
	a.origin = ""
	server := httptest.NewTLSServer(a)
	defer server.Close()
	cmd := exec.CommandContext(t.Context(), "go", "test", "-count=1", "-race", "-run", "^TestProtocol$", "-v", ".")
	cmd.Dir = "../native"
	cmd.Env = append(os.Environ(), "TRBOOK_TEST_URL="+server.URL, "TRBOOK_TEST_CERT="+base64.StdEncoding.EncodeToString(server.Certificate().Raw))
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
}

// This optional test runs the real Linux binary and admin CLI in an isolated
// profile. Only Tailscale discovery and the media backend are simulated.
func TestLinuxHost(t *testing.T) {
	on, off := os.Getenv("TRBOOK_LINUX_ON"), os.Getenv("TRBOOK_LINUX_OFF")
	if on == "" || off == "" {
		t.Skip("requires both Linux builds")
	}
	a := startTest(t, filepath.Join(t.TempDir(), "server.db"), "001234")
	a.origin = ""
	server := httptest.NewTLSServer(a)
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
