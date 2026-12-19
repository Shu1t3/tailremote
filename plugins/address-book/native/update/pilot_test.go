package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestIsolatedPilot(t *testing.T) {
	for _, target := range []string{"darwin-arm64", "windows-amd64", "server-compose"} {
		t.Run(target, func(t *testing.T) {
			dir := t.TempDir()
			file := filepath.Join(dir, "client.zip")
			if target == "server-compose" {
				file = filepath.Join(dir, "server.tar.gz")
			}
			if err := os.WriteFile(file, []byte("test archive"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := run([]string{"pilot", target, file}); err != nil {
				t.Fatal(err)
			}
			key, meta := file+".pilot.pub", file+".pilot.json"
			check := func(target string) error { return run([]string{"verify-pilot", key, meta, target}) }
			if check(target) != nil || check("linux-amd64") == nil || inspect(key, meta, target) == nil {
				t.Fatal("target or channel separation")
			}
			if pilot(target, file) == nil || check(target) != nil {
				t.Fatal("replaced existing pilot")
			}
			if err := os.WriteFile(file, []byte("Test archive"), 0600); err != nil {
				t.Fatal(err)
			}
			if check(target) == nil {
				t.Fatal("tampered package")
			}
			entries, err := os.ReadDir(dir)
			if err != nil || len(entries) != 3 {
				t.Fatal("unexpected output", err)
			}
		})
	}
}
