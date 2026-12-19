package main

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const endpoint = `{"host":"mac.example.ts.net","port":7443}`
const approvePIN = `{"pin":"001234"}`
const accessPath = "/api/v1/access-requests/"

type accessReply struct {
	ID, Name, Host, LeaseID string
	Port                    int
	ExpiresAt               int64
	Pending                 bool
}

func (f *deviceFixture) access(path, body string, want int) accessReply {
	f.t.Helper()
	w := httptest.NewRecorder()
	f.a.ServeHTTP(w, f.signed(path, body))
	var res accessReply
	if w.Code != want || json.Unmarshal(w.Body.Bytes(), &res) != nil {
		f.t.Fatalf("POST %s got %d want %d", path, w.Code, want)
	}
	return res
}

func accessFixture(t *testing.T) (*deviceFixture, string) {
	t.Helper()
	f := newDeviceFixture(t)
	d := f.post("", f.registration(), 201)
	base := "/" + d.ID + "/"
	f.access(base+"access-requests", endpoint, 403)
	f.post(base+"pin", `{"pin":"001234","confirmation":"001234"}`, 200)
	return f, base
}

func redeemBody(id string) string { return fmt.Sprintf(`{"requestId":%q}`, id) }
func leaseBody(id string) string  { return fmt.Sprintf(`{"leaseId":%q}`, id) }

func TestAccessLifecycle(t *testing.T) {
	f, base := accessFixture(t)
	f.access(base+"access-requests", strings.Replace(endpoint, "7443", "443", 1), 403)
	request := f.access(base+"access-requests", endpoint, 200)
	if request.ID == "" || request.ExpiresAt != f.now.Unix()+120 {
		t.Fatal("wrong request")
	}
	path := accessPath + request.ID
	call(t, f.a, 401, "GET", path, "", "", nil)
	var info accessReply
	if json.Unmarshal(call(t, f.a, 200, "GET", path, "", "", f.cookie).Body.Bytes(), &info) != nil || info.Name != "Mac" || info.Host != "mac.example.ts.net" || info.Port != 7443 || info.ID != request.ID {
		t.Fatal("wrong portal details")
	}
	call(t, f.a, 403, "POST", path, "https://other.example.test", approvePIN, f.cookie)
	call(t, f.a, 400, "POST", path, testOrigin, `{"pin":123456}`, f.cookie)
	call(t, f.a, 403, "POST", path, testOrigin, `{"pin":"000001"}`, f.cookie)
	if !f.access(base+"redeem", redeemBody(request.ID), 202).Pending {
		t.Fatal("missing pending flag")
	}
	call(t, f.a, 200, "POST", path, testOrigin, approvePIN, f.cookie)
	call(t, f.a, 403, "POST", path, testOrigin, approvePIN, f.cookie)
	lease := f.access(base+"redeem", redeemBody(request.ID), 200)
	if lease.LeaseID == "" || lease.ExpiresAt != f.now.Unix()+120 {
		t.Fatal("wrong lease")
	}
	f.access(base+"redeem", redeemBody(request.ID), 403)
	f.access(base+"renew", leaseBody(request.ID), 403)
	f.access(base+"started", leaseBody(lease.LeaseID), 200)
	f.access(base+"started", leaseBody(lease.LeaseID), 200)
	f.now = f.now.Add(time.Second * 30)
	renewed := f.access(base+"renew", leaseBody(lease.LeaseID), 200)
	if renewed.LeaseID != lease.LeaseID || renewed.ExpiresAt != f.now.Unix()+120 {
		t.Fatal("wrong renewal")
	}
	f.access(base+"end", fmt.Sprintf(`{"leaseId":%q,"reason":"test"}`, lease.LeaseID), 200)
	f.access(base+"renew", leaseBody(lease.LeaseID), 403)
	journal := call(t, f.a, 200, "GET", "/api/v1/audit", "", "", f.cookie).Body.String()
	for _, event := range []string{"access_invalid_pin", "access_approved", "lease_issued", "session_started", "lease_ended_test"} {
		if strings.Count(journal, event) != 1 {
			t.Fatalf("missing audit event %s", event)
		}
	}
	for _, value := range []string{request.ID, lease.LeaseID, `"001234"`} {
		if strings.Contains(journal, value) {
			t.Fatal("secret in audit")
		}
	}
}

func TestAccessInvalidation(t *testing.T) {
	for _, mode := range []string{"logout", "revoke-all", "rotate", "reset-pin", "change-pin", "revoke", "address", "restore", "expired"} {
		t.Run(mode, func(t *testing.T) {
			f, base := accessFixture(t)
			id := strings.Trim(base, "/")
			req := f.access(base+"access-requests", endpoint, 200)
			call(t, f.a, 200, "POST", accessPath+req.ID, testOrigin, approvePIN, f.cookie)
			lease := f.access(base+"redeem", redeemBody(req.ID), 200)
			switch mode {
			case "logout":
				call(t, f.a, 204, "DELETE", me, testOrigin, "", f.cookie)
			case "revoke-all":
				call(t, f.a, 204, "DELETE", "/api/v1/sessions", testOrigin, "", f.cookie)
			case "rotate":
				if err := migrate(t.Context(), f.a.db, "next", f.now.Unix()); err != nil {
					t.Fatal(err)
				}
			case "reset-pin", "revoke":
				f.admin(mode, id)
			case "change-pin":
				f.post(base+"pin", `{"pin":"002345","confirmation":"002345","currentPin":"001234"}`, 200)
			case "address":
				f.post(base+"heartbeat", strings.Replace(firstBeat, "7443", "7444", 1), 200)
				f.admin("approve-address", id, "mac.example.ts.net", "7444")
			case "restore":
				dir := t.TempDir()
				save, db := filepath.Join(dir, "save.db"), filepath.Join(dir, "restored.db")
				if err := backup(t.Context(), f.a.db, save); err != nil {
					t.Fatal(err)
				}
				if err := restore(t.Context(), save, db); err != nil {
					t.Fatal(err)
				}
				f.a = startTest(t, db, "001234")
			case "expired":
				f.now = f.now.Add(120 * time.Second)
			}
			f.access(base+"renew", leaseBody(lease.LeaseID), 403)
		})
	}
}

func TestAccessExpiry(t *testing.T) {
	f, base := accessFixture(t)
	req := f.access(base+"access-requests", endpoint, 200)
	f.now = f.now.Add(120 * time.Second)
	call(t, f.a, 403, "POST", accessPath+req.ID, testOrigin, approvePIN, f.cookie)
	f.access(base+"redeem", redeemBody(req.ID), 403)
}

func TestAccessApprovalLimit(t *testing.T) {
	f, base := accessFixture(t)
	req := f.access(base+"access-requests", endpoint, 200)
	for range 10 {
		call(t, f.a, 403, "POST", accessPath+req.ID, testOrigin, `{"pin":"000001"}`, f.cookie)
	}
	call(t, f.a, 429, "POST", accessPath+req.ID, testOrigin, approvePIN, f.cookie)
	f.now = f.now.Add(61 * time.Second)
	call(t, f.a, 200, "POST", accessPath+req.ID, testOrigin, approvePIN, f.cookie)
}

func TestAccessMigration(t *testing.T) {
	f, base := accessFixture(t)
	// Recreate the stage 3 schema with a live device, PIN, session and bookmark.
	devicesV3, _, _ := strings.Cut(deviceSchema, "CREATE TABLE device_nonces")
	if _, err := f.a.db.Exec(`
 DROP TRIGGER invalidate_access;
 DROP TRIGGER invalidate_mode;
 DROP TABLE access_requests;
 DROP INDEX device_address;
 ALTER TABLE devices RENAME TO devices_v5;` + devicesV3 + `
 INSERT INTO devices SELECT ` + legacyColumns + ` FROM devices_v5;
 DROP TABLE devices_v5;
 PRAGMA user_version=3;`); err != nil {
		t.Fatal(err)
	}
	if err := migrate(t.Context(), f.a.db, "001234", f.now.Unix()); err != nil {
		t.Fatal(err)
	}
	if d := f.listOne(); !d.PinSet || "/"+d.ID+"/" != base {
		t.Fatal("lost device on upgrade")
	}
	if !f.post(base+"heartbeat", firstBeat, 200).PinSet {
		t.Fatal("legacy heartbeat lost PIN")
	}
	req := f.access(base+"access-requests", endpoint, 200)
	call(t, f.a, 200, "POST", accessPath+req.ID, testOrigin, approvePIN, f.cookie)
	statuses := make(chan int, 2)
	for range 2 {
		r := f.signed(base+"redeem", redeemBody(req.ID))
		go func() {
			w := httptest.NewRecorder()
			f.a.ServeHTTP(w, r)
			statuses <- w.Code
		}()
	}
	a, b := <-statuses, <-statuses
	if min(a, b) != 200 || max(a, b) != 403 {
		t.Fatalf("concurrent redemption returned %d and %d", a, b)
	}
}
