package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestConfiguration(t *testing.T) {
	data := map[string]string{
		"BOOK_DOMAIN": "book.example.org", "TURN_DOMAIN": "turn.example.org",
		"TURN_PUBLIC_IP": "1.2.3.4", "TURN_MIN_PORT": "49160", "TURN_MAX_PORT": "49259",
		"TAILREMOTE_SERVER_SECRET": "long test password", "TAILREMOTE_DISABLE_BOOK_CACHE": "0",
	}
	get := func(k string) string { return data[k] }
	if err := validate(get); err != nil {
		t.Fatal(err)
	}
	for k, values := range map[string][]string{
		"BOOK_DOMAIN":              {"turn.example.org", "book.example.org\n:80", "book:443", "*.example.org", "https://book.example.org"},
		"TURN_PUBLIC_IP":           {"192.168.1.1", "127.0.0.1", "203.0.113.1", "::1", "100.64.1.1"},
		"TURN_MIN_PORT":            {"49260", "49160\n", "1"},
		"TAILREMOTE_SERVER_SECRET": {"123456", "                "},
	} {
		orig := data[k]
		for _, v := range values {
			data[k] = v
			if validate(get) == nil {
				t.Errorf("accepted invalid %s", k)
			}
		}
		data[k] = orig
	}
	data["TURN_MIN_PORT"], data["TURN_MAX_PORT"] = "3470", "3490"
	if validate(get) == nil {
		t.Fatal("overlapping port range")
	}
}

func TestProvision(t *testing.T) {
	file := filepath.Join(t.TempDir(), "secret")
	if err := provision(file, os.Getgid()); err != nil {
		t.Fatal(err)
	}
	key, err := readKey(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := provision(file, os.Getgid()); err != nil {
		t.Fatal(err)
	}
	again, err := readKey(file)
	if err != nil || !bytes.Equal(key, again) {
		t.Fatal("secret rotated on restart")
	}
	if err = os.Chmod(file, 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(file, []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	if provision(file, os.Getgid()) == nil {
		t.Fatal("silently replaced corrupt key")
	}
}
