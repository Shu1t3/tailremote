package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDiagnostics(t *testing.T) {
	f, base := accessFixture(t)
	now := f.now.Unix()
	req := f.access(base+"access-requests", endpoint, 200)
	call(t, f.a, 403, "POST", accessPath+req.ID, testOrigin, `{"pin":"000001"}`, f.cookie)
	call(t, f.a, 200, "POST", accessPath+req.ID, testOrigin, approvePIN, f.cookie)
	f.access(base+"redeem", redeemBody(req.ID), 200)
	for _, ts := range []int64{now - 86400, now - 1, now + 1} {
		if err := record(t.Context(), f.a.db, "login_failed", "secret-marker", ts); err != nil {
			t.Fatal(err)
		}
	}
	check := func(at int64, expected report) {
		t.Helper()
		var output bytes.Buffer
		if err := diagnostics(t.Context(), f.a.db, at, &output); err != nil {
			t.Fatal(err)
		}
		var got report
		decoder := json.NewDecoder(&output)
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&got); err != nil || got != expected {
			t.Fatalf("diagnostics %+v %v", got, err)
		}
	}
	r := report{API: "1.4.0", Schema: 5, Timestamp: now, Registered: 1, ActiveLeases: 1, LoginFailures: 1, InvalidPINs: 1}
	check(now, r)
	r.Timestamp += 90
	r.Stale = 1
	r.LoginFailures = 2
	check(now+90, r)
	if _, err := f.a.db.Exec("UPDATE devices SET revoked=1"); err != nil {
		t.Fatal(err)
	}
	r.Stale, r.Registered, r.ActiveLeases = 0, 0, 0
	check(now+90, r)
}

// Exercise the real signed HTTP handlers and SQLite without WAN or rendering.
func TestControlPlaneTiming(t *testing.T) {
	f, base := accessFixture(t)
	start := time.Now()
	req := f.access(base+"access-requests", endpoint, 200)
	call(t, f.a, 200, "POST", accessPath+req.ID, testOrigin, approvePIN, f.cookie)
	grant := f.access(base+"redeem", redeemBody(req.ID), 200)
	t.Logf("request, PIN and redemption: %s", time.Since(start))
	body := leaseBody(grant.LeaseID)
	start = time.Now()
	for range 100 {
		f.access(base+"renew", body, 200)
	}
	t.Logf("100 sequential renewals: %s", time.Since(start))
}

func TestRelayStatus(t *testing.T) {
	file := filepath.Join(t.TempDir(), "ready")
	if relayStatus("", 1000) != "" || relayStatus(file, 1000) != "degraded" {
		t.Fatal("missing status")
	}
	for value, want := range map[string]string{"910": "degraded", "missing": "degraded", "1001": "degraded", "999\n": "ready"} {
		if err := os.WriteFile(file, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
		if got := relayStatus(file, 1000); got != want {
			t.Fatal(value, got)
		}
	}
}
