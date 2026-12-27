package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const testOrigin = "https://book.example.test"
const auth = "/api/v1/auth"
const me = "/api/v1/sessions/current"

func startTest(t *testing.T, path, secret string) *api {
	t.Helper()
	db, err := openDB(path, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err = migrate(t.Context(), db, secret, time.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	return &api{legacyFixture: true, db: db, secret: digest(secret), origin: testOrigin, now: time.Now}
}

func call(t *testing.T, a *api, status int, method, path, origin, body string, c *http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, testOrigin+path, strings.NewReader(body))
	r.Header.Set("Origin", origin)
	r.Header.Set("Content-Type", "application/json")
	if c != nil {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	a.ServeHTTP(w, r)
	id := w.Header().Get("X-Request-ID")
	if w.Code != status || id == "" || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("%s %s: %d want %d", method, path, w.Code, status)
	}
	if status >= 400 {
		var e struct{ Code, RequestID string }
		if json.Unmarshal(w.Body.Bytes(), &e) != nil || e.Code == "" || e.RequestID != id {
			t.Fatal("missing error metadata")
		}
	}
	return w
}

func signIn(t *testing.T, a *api) *http.Cookie {
	t.Helper()
	w := call(t, a, 200, "POST", auth, testOrigin, `{"secret":"001234"}`, nil)
	cookies := w.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatal("expected a session cookie")
	}
	c := cookies[0]
	if c.Name != cookieName || !c.Secure || !c.HttpOnly || c.SameSite != http.SameSiteStrictMode || c.Path != "/" || c.MaxAge != sessionTTL || c.Value == "" {
		t.Fatal("invalid cookie policy")
	}
	if strings.Contains(w.Body.String(), c.Value) {
		t.Fatal("token in response body")
	}
	return c
}

func TestLifecycle(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "book ?#.db")
	a := startTest(t, path, "001234")
	call(t, a, 200, "GET", "/readyz", "", "", nil)
	call(t, a, 401, "GET", me, "", "", nil)
	c := signIn(t, a)
	call(t, a, 200, "GET", me, "", "", c)
	save := filepath.Join(dir, "save.db")
	if err := backup(t.Context(), a.db, save); err != nil {
		t.Fatal(err)
	}
	a.db.Close()
	a = startTest(t, path, "001234")
	call(t, a, 200, "GET", me, "", "", c)
	a.db.Close()
	a = startTest(t, path, "new password")
	call(t, a, 401, "GET", me, "", "", c)
	call(t, a, 401, "POST", auth, testOrigin, `{"secret":"001234"}`, nil)
	call(t, a, 200, "POST", auth, testOrigin, `{"secret":"new password"}`, nil)
	a.db.Close()
	a = startTest(t, path, "001234")
	call(t, a, 401, "GET", me, "", "", c)
	target := filepath.Join(dir, "restored.db")
	if err := restore(t.Context(), save, target); err != nil {
		t.Fatal(err)
	}
	a = startTest(t, target, "001234")
	call(t, a, 401, "GET", me, "", "", c)
	log := call(t, a, 200, "GET", "/api/v1/audit", "", "", signIn(t, a)).Body.String()
	for _, s := range []string{"restore", "initialized", "login"} {
		if !strings.Contains(log, s) {
			t.Fatal("lost event", s)
		}
	}
	for _, s := range []string{"001234", c.Value, "secret_rotated"} {
		if strings.Contains(log, s) {
			t.Fatal("unexpected data in restored log")
		}
	}
}

func TestSessionIsolationAndAudit(t *testing.T) {
	a := startTest(t, filepath.Join(t.TempDir(), "db"), "001234")
	first, second := signIn(t, a), signIn(t, a)
	call(t, a, 403, "DELETE", me, "", "", first)
	call(t, a, 403, "DELETE", me, "https://other.example.test", "", first)
	call(t, a, 204, "DELETE", me, testOrigin, "", first)
	call(t, a, 401, "GET", me, "", "", first)
	call(t, a, 200, "GET", me, "", "", second)
	call(t, a, 400, "GET", "/api/v1/audit?limit=101", "", "", second)
	var last int64
	for i := range 2 {
		path := "/api/v1/audit?kind=login&limit=1"
		if i > 0 {
			path += fmt.Sprintf("&before=%d", last)
		}
		w := call(t, a, 200, "GET", path, "", "", second)
		var page auditPage
		if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil || len(page.Events) != 1 || page.Events[0].Kind != "login" {
			t.Fatal("invalid audit page")
		}
		if i == 0 && page.Next != page.Events[0].ID || i > 0 && (page.Next != 0 || page.Events[0].ID >= last) {
			t.Fatal("wrong cursor")
		}
		last = page.Next
	}
	third := signIn(t, a)
	call(t, a, 204, "DELETE", "/api/v1/sessions", testOrigin, "", second)
	for _, c := range []*http.Cookie{second, third} {
		call(t, a, 401, "GET", me, "", "", c)
	}
	fourth := signIn(t, a)
	a.now = func() time.Time { return time.Now().Add(24 * time.Hour) }
	call(t, a, 401, "GET", me, "", "", fourth)
}

func TestLoginLimitsAndConfig(t *testing.T) {
	t.Setenv("TAILREMOTE_DATA_DIR", filepath.Join(t.TempDir(), "data"))
	t.Setenv("TAILREMOTE_SERVER_SECRET", " ")
	if run(t.Context(), nil) == nil {
		t.Fatal("empty secret accepted")
	}
	t.Setenv("TAILREMOTE_SERVER_SECRET", "001234")
	t.Setenv("TAILREMOTE_ORIGIN", "http://not-https")
	if run(t.Context(), nil) == nil {
		t.Fatal("bad origin accepted")
	}
	if _, err := os.Stat(os.Getenv("TAILREMOTE_DATA_DIR")); !os.IsNotExist(err) {
		t.Fatal("bad config touched volume")
	}
	a := startTest(t, filepath.Join(t.TempDir(), "db"), "001234")
	a.origin = ""
	call(t, a, 403, "POST", auth, "null", "{}", nil)
	call(t, a, 404, "GET", "/api/v1/unimplemented", "", "", nil)
	call(t, a, 405, "GET", auth, "", "", nil)
	call(t, a, 400, "POST", auth, testOrigin, `{"secret":1234}`, nil)
	call(t, a, 400, "POST", auth, testOrigin, `{"secret":"001234"}{}`, nil)
	for range 8 {
		call(t, a, 401, "POST", auth, testOrigin, `{"secret":"wrong"}`, nil)
	}
	w := call(t, a, 429, "POST", auth, testOrigin, `{"secret":"001234"}`, nil)
	if w.Header().Get("Retry-After") == "" {
		t.Fatal("missing wait time")
	}
	a.now = func() time.Time { return time.Now().Add(time.Minute) }
	signIn(t, a)
}

func TestUnknownSchema(t *testing.T) {
	a := startTest(t, filepath.Join(t.TempDir(), "db"), "001234")
	if _, err := a.db.Exec("PRAGMA user_version=9"); err != nil {
		t.Fatal(err)
	}
	if migrate(t.Context(), a.db, "different", time.Now().Unix()) == nil {
		t.Fatal("accepted future schema")
	}
}

func TestCleanupAndUnavailable(t *testing.T) {
	a := startTest(t, filepath.Join(t.TempDir(), "db"), "001234")
	c := signIn(t, a)
	now := time.Now().Unix()
	if err := record(t.Context(), a.db, "old", "", now-retention-1); err != nil {
		t.Fatal(err)
	}
	if err := cleanup(t.Context(), a.db, now); err != nil {
		t.Fatal(err)
	}
	w := call(t, a, 200, "GET", "/api/v1/audit?kind=old", "", "", c)
	if w.Body.String() != "{\"events\":[]}\n" {
		t.Fatal("old records not purged")
	}
	call(t, a, 400, "GET", "/api/v1/audit?kind=%zz", "", "", c)
	a.db.Close()
	call(t, a, 503, "GET", "/readyz", "", "", nil)
	call(t, a, 503, "GET", me, "", "", c)
}

func TestConcurrentLoginBudget(t *testing.T) {
	var l limiter
	results := make(chan int64, 50)
	for i := range 50 {
		go func() { results <- l.allow(fmt.Sprintf("127.0.0.1:%d", 10000+i), 1) }()
	}
	accepted := 0
	for range 50 {
		if <-results == 0 {
			accepted++
		}
	}
	if accepted != 10 {
		t.Fatalf("allowed %d simultaneous attempts", accepted)
	}
	for i := range 90 {
		if l.allow(fmt.Sprintf("192.0.2.%d:3000", i+1), 1) != 0 {
			t.Fatal("unexpected per-host limit")
		}
	}
	if l.allow("198.51.100.1:42", 1) == 0 {
		t.Fatal("global budget exceeded")
	}
}
