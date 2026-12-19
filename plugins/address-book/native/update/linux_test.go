package main

import (
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

// Run only in a disposable Linux container, against a package built from this checkout.
func TestSignedLinuxPackage(t *testing.T) {
	archive := os.Getenv("TRBOOK_PILOT_ARCHIVE")
	if archive == "" || runtime.GOOS != "linux" {
		t.Skip("requires Linux pilot archive in Docker")
	}
	root := t.TempDir()
	dir := filepath.Join(root, "keys")
	if err := keys(dir); err != nil {
		t.Fatal(err)
	}
	meta := filepath.Join(root, "manifest.json")
	if err := sign(filepath.Join(dir, "private.key"), "linux-"+runtime.GOARCH, "2", archive, meta); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/manifest.json", func(w http.ResponseWriter, r *http.Request) { http.ServeFile(w, r, meta) })
	mux.HandleFunc("/"+filepath.Base(archive), func(w http.ResponseWriter, r *http.Request) { http.ServeFile(w, r, archive) })
	srv := httptest.NewTLSServer(mux)
	defer srv.Close()
	cert := filepath.Join(root, "tls.pem")
	if err := writeNew(cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "../../release/test-linux.sh", archive)
	cmd.Env = append(os.Environ(), "SSL_CERT_FILE="+cert, "TRBOOK_PILOT_URL="+srv.URL+"/manifest.json", "TRBOOK_PILOT_PUBLIC="+filepath.Join(dir, "public.key"))
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
}
