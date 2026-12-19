package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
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
			Method  string
			URL     string
			Headers map[string]string
			Body    []byte
		}
		if err = json.Unmarshal(lines.Bytes(), &wire); err != nil {
			t.Fatal(err)
		}
		method := wire.Method
		if method == "" {
			method = "POST"
		}
		req := httptest.NewRequest(method, wire.URL, bytes.NewReader(wire.Body))
		for k, v := range wire.Headers {
			req.Header.Set(k, v)
		}
		res := httptest.NewRecorder()
		a.ServeHTTP(res, req)
		if wire.Method != "" {
			data, err := json.Marshal(map[string]any{"status": res.Code, "body": res.Body.Bytes(), "headers": map[string]string{
				"Set-Cookie": res.Header().Get("Set-Cookie"), "X-Book-Cache-Seconds": res.Header().Get("X-Book-Cache-Seconds"),
			}})
			if err != nil {
				t.Fatal(err)
			}
			if _, err = fmt.Fprintln(input, string(data)); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if res.Code != 200 && res.Code != 201 && res.Code != 202 {
			t.Fatalf("%s: %d %s", req.URL.Path, res.Code, res.Body)
		}
		if res.Code == 202 {
			var pending struct{ RequestID string }
			if err = json.Unmarshal(wire.Body, &pending); err != nil {
				t.Fatal(err)
			}
			call(t, a, 200, "POST", "/api/v1/access-requests/"+pending.RequestID, testOrigin, `{"pin":"000000"}`, signIn(t, a))
		}
		if _, err = fmt.Fprintf(input, "%03d%s", res.Code, res.Body.Bytes()); err != nil {
			t.Fatal(err)
		}
		steps++
	}
	if err = cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	if steps != 12 {
		t.Fatalf("expected 12 requests, got %d", steps)
	}
}
