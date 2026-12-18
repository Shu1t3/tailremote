package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestSwiftDevice(t *testing.T) {
	a := startTest(t, filepath.Join(t.TempDir(), "server.db"), "001234")
	cmd := exec.CommandContext(t.Context(), os.Getenv("SWIFT_DEVICE_CHECK"))
	cmd.Stderr = os.Stderr
	input, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	output, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	lines := bufio.NewScanner(output)
	steps := 0
	for lines.Scan() {
		var wire struct {
			URL     string
			Headers map[string]string
			Body    []byte
		}
		if err = json.Unmarshal(lines.Bytes(), &wire); err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest("POST", wire.URL, bytes.NewReader(wire.Body))
		for k, v := range wire.Headers {
			req.Header.Set(k, v)
		}
		res := httptest.NewRecorder()
		a.ServeHTTP(res, req)
		if res.Code != 200 && res.Code != 201 {
			t.Fatalf("%s: %d %s", req.URL.Path, res.Code, res.Body)
		}
		if _, err = input.Write(res.Body.Bytes()); err != nil {
			t.Fatal(err)
		}
		steps++
	}
	if err = cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	if steps != 6 {
		t.Fatalf("expected 6 requests, got %d", steps)
	}
}
