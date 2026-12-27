package main

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestSignedChannel(t *testing.T) {
	dir := t.TempDir()
	keyDir := filepath.Join(dir, "keys")
	if err := keys(keyDir); err != nil {
		t.Fatal(err)
	}
	pub := filepath.Join(keyDir, "public.key")
	priv := filepath.Join(keyDir, "private.key")
	target := runtime.GOOS + "-" + runtime.GOARCH
	name := "pilot.zip"
	if runtime.GOOS == "linux" {
		name = "pilot.tar.gz"
	}
	source := filepath.Join(dir, name)
	state := filepath.Join(dir, "sequence")
	write := func(path, value string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	read := func(path string) string {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	write(state, "1")
	write(source, "package")
	meta := filepath.Join(dir, "update.json")
	if err := sign(priv, target, "2", source, meta); err != nil {
		t.Fatal(err)
	}
	if err := inspect(pub, meta, target); err != nil {
		t.Fatal(err)
	}
	raw := read(meta)
	var m manifest
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatal(err)
	}
	if verify(m, []byte(read(pub)), target, time.Now()) != nil {
		t.Fatal("valid manifest rejected")
	}
	if verify(m, []byte(read(pub)), target, time.Now().Add(validity)) == nil || verify(m, []byte(read(pub)), "other", time.Now()) == nil {
		t.Fatal("expired or incompatible release accepted")
	}
	m.Release.File = "../" + name
	m.Signature = ed25519.Sign(ed25519.NewKeyFromSeed([]byte(read(priv))), m.Release.bytes())
	if verify(m, []byte(read(pub)), target, time.Now()) == nil {
		t.Fatal("unsafe package filename")
	}
	server := httptest.NewTLSServer(http.FileServer(http.Dir(dir)))
	defer server.Close()
	url := server.URL + "/update.json"
	attempts := 0
	install := func(path string) error {
		attempts++
		if read(path) != "package" {
			t.Fatal("unverified package")
		}
		return nil
	}
	test := func(ok bool, fn func(string) error) {
		t.Helper()
		err := check(server.Client(), url, pub, dir, dir, fn)
		if ok != (err == nil) {
			t.Fatalf("expected success %v, got %v", ok, err)
		}
	}
	write(meta, strings.Replace(raw, name, "other-"+name, 1))
	test(false, install)
	write(meta, raw)
	for _, bad := range []string{"packagE", "pack", "package-extended"} {
		write(source, bad)
		if inspect(pub, meta, target) == nil {
			t.Fatal("verified altered package")
		}
		test(false, install)
	}
	write(source, "package")
	test(true, nil)
	test(false, func(path string) error { return errors.New("failed health check") })
	if read(state) != "1" || attempts != 0 {
		t.Fatal("installed invalid update or committed after failure")
	}
	test(true, install)
	test(true, install)
	if read(state) != "2\n" || attempts != 1 {
		t.Fatal("must apply exactly once")
	}
	write(state, "3")
	test(false, install)
	if attempts != 1 {
		t.Fatal("downgrade")
	}
	if check(server.Client(), "http://host/update.json", pub, dir, dir, install) == nil {
		t.Fatal("plaintext accepted")
	}
}

func TestNoRedirect(t *testing.T) {
	dir := t.TempDir()
	if err := writeNew(filepath.Join(dir, "sequence"), []byte("1")); err != nil {
		t.Fatal(err)
	}
	if err := keys(filepath.Join(dir, "keys")); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/manifest.json" {
			t.Error("followed redirect")
		}
		http.Redirect(w, r, "/other", 302)
	}))
	defer server.Close()
	if check(server.Client(), server.URL+"/manifest.json", filepath.Join(dir, "keys", "public.key"), dir, "", nil) == nil {
		t.Fatal("accepted redirect")
	}
}

func TestReleaseRedirect(t *testing.T) {
	source, _ := http.NewRequest("GET", latest+"darwin-arm64.json", nil)
	for raw, ok := range map[string]bool{
		"https://github.com/Shu1t3/tailremote/releases/download/book-v3.0.0/darwin-arm64.json": true,
		"https://release-assets.githubusercontent.com/file?signature=value":                    true,
		"http://release-assets.githubusercontent.com/file":                                     false,
		"https://github.com/other/tailremote/releases/download/x/y":                            false,
		"https://github.com.evil.example/file":                                                 false,
		"https://user@objects.githubusercontent.com/file":                                      false,
	} {
		r, _ := http.NewRequest("GET", raw, nil)
		if (releaseRedirect(r, []*http.Request{source}) == nil) != ok {
			t.Fatal(raw)
		}
		if releaseRedirect(r, []*http.Request{source, r, r, r}) == nil {
			t.Fatal("redirect loop")
		}
	}
}

func TestIdleRequiresOneSuccessfulStatus(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX status fixture")
	}
	fixture := filepath.Join(t.TempDir(), "host")
	for _, test := range []struct {
		output string
		code   int
		want   bool
	}{
		{"Sessions: none", 0, true}, {"Sessions:   none\r\n", 0, true}, {"Sessions: 1", 0, false},
		{"Sessions:\n  viewer", 0, false}, {"Server unavailable", 0, false},
		{"Sessions: none\nSessions: 1", 0, false}, {"Sessions: none", 1, false},
	} {
		body := "#!/bin/sh\n[ \"$1\" = status ] || exit 2\nprintf '%s\\n' '" + test.output + "'\nexit " + string(rune('0'+test.code)) + "\n"
		if err := os.WriteFile(fixture, []byte(body), 0700); err != nil {
			t.Fatal(err)
		}
		if idle(fixture) != test.want {
			t.Errorf("status %q exit %d", test.output, test.code)
		}
	}
}

func TestInstallers(t *testing.T) {
	for _, tc := range []struct{ target, other, name string }{
		{"windows-amd64", "darwin-arm64", "TailRemote-3.0.0-windows-x64.msi"},
		{"darwin-arm64", "windows-amd64", "TailRemote-3.0.0-macos-arm64.dmg"},
	} {
		t.Run(tc.target, func(t *testing.T) {
			testInstaller(t, tc.target, tc.other, tc.name)
		})
	}
}
func testInstaller(t *testing.T, target, other, name string) {
	dir := t.TempDir()
	keyDir := filepath.Join(dir, "keys")
	if err := keys(keyDir); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, name)
	if err := writeNew(file, []byte("fixture")); err != nil {
		t.Fatal(err)
	}
	m := filepath.Join(dir, target+".json")
	pub := filepath.Join(keyDir, "public.key")
	if err := sign(filepath.Join(keyDir, "private.key"), target, "50331648", file, m); err != nil {
		t.Fatal(err)
	}
	if err := inspect(pub, m, target); err != nil {
		t.Fatal(err)
	}
	if inspect(pub, m, other) == nil {
		t.Fatal("wrong platform accepted")
	}
	if err := os.WriteFile(file, []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if inspect(pub, m, target) == nil {
		t.Fatal("tampered installer accepted")
	}
}
