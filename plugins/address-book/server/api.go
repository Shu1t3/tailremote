package main

import (
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"math"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const cookieName = "__Host-tr-session"

type api struct {
	// Historical fixtures exercise migration from the retired host protocol.
	// No production configuration enables its registration or access routes.
	legacyFixture    bool
	invitations      invitations
	signals          *signalHub
	trustedProxy     netip.Addr
	probeAttempts    limiter
	pinAttempts      limiter
	approvalAttempts limiter
	disableCache     bool
	db               *sql.DB
	secret           []byte
	origin           string
	now              func() time.Time
	attempts         limiter
}

// A global cap bounds the per-source map even under high source churn.
// Forwarding headers are resolved once, before routing and rate limiting.
type limiter struct {
	mu      sync.Mutex
	until   int64
	total   int
	sources map[string]int
}

func (l *limiter) allow(addr string, now int64) int64 {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if now >= l.until {
		l.until = now + 60
		l.total = 0
		l.sources = make(map[string]int)
	}
	if l.total >= 100 || l.sources[host] >= 10 {
		return l.until - now
	}
	l.total++
	l.sources[host]++
	return 0
}

func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, status int, code string) {
	reply(w, status, map[string]string{"code": code, "requestId": w.Header().Get("X-Request-ID")})
}

func unavailable(w http.ResponseWriter) { fail(w, 503, "unavailable") }

func (a *api) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Request-ID", rand.Text())
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	path := r.URL.Path
	if a.trustedProxy.IsValid() && !a.acceptProxy(r) {
		fail(w, 403, "invalid_proxy")
		return
	}
	if a.portalRequest(w, r) {
		return
	}
	book, allowed := matchBookRoute(path)
	v2 := path == devicesV2 || strings.HasPrefix(path, devicesV2+"/")
	deviceID, action, methods := deviceRoute(path, v2)
	if action != "" {
		allowed = methods
	}
	requestID, hasRequest := strings.CutPrefix(path, "/api/v1/access-requests/")
	if !a.legacyFixture && (hasRequest || (!v2 && action != "" && r.Method == "POST")) {
		fail(w, 404, "not_found")
		return
	}
	if hasRequest && requestID != "" && len(requestID) <= 128 && !strings.Contains(requestID, "/") {
		allowed = "GET, POST"
	}
	switch path {
	case "/readyz", "/api/v1/audit", "/api/v1/capabilities":
		allowed = "GET"
	case probePath:
		if a.trustedProxy.IsValid() {
			allowed = "GET"
		}
	case "/api/v1/auth", invitationsPath:
		allowed = "POST"
	case "/api/v1/sessions/current":
		allowed = "GET, DELETE"
	case "/api/v1/sessions":
		allowed = "DELETE"
	}
	signalID, signalChild := strings.CutPrefix(path, signalAccessPath+"/")
	if !signalChild {
		signalID = ""
	}
	signalPost := a.signals != nil && (path == signalAccessPath || signalChild && len(signalID) == 26 && !strings.Contains(signalID, "/"))
	viewer := a.signals != nil && path == signalViewerPath
	host := a.signals != nil && path == signalHostPath
	if signalPost || host || viewer {
		if r.URL.ForceQuery || r.URL.RawQuery != "" || r.URL.RawPath != "" {
			fail(w, 400, "invalid_query")
			return
		}
		allowed = "GET"
		if signalPost {
			allowed = "POST"
		}
	}
	if allowed == "" {
		fail(w, 404, "not_found")
		return
	}
	if !slices.Contains(strings.Split(allowed, ", "), r.Method) {
		w.Header().Set("Allow", allowed)
		fail(w, 405, "method_not_allowed")
		return
	}
	if host {
		if len(r.Header.Values("Origin")) != 0 {
			fail(w, 403, "invalid_origin")
			return
		}
		a.signalHostChannel(w, r)
		return
	}
	if r.Method != "GET" || path == probePath || viewer {
		expected := a.origin
		if expected == "" {
			expected = "https://" + r.Host
		}
		if len(r.Header.Values("Origin")) != 1 || r.Header.Get("Origin") != expected {
			fail(w, 403, "invalid_origin")
			return
		}
	}
	if book.kind == "" && path != "/api/v1/audit" && r.URL.RawQuery != "" {
		fail(w, 400, "invalid_query")
		return
	}
	ctx := r.Context()
	now := a.now().Unix()
	switch path {
	case "/readyz":
		var one int
		if err := a.db.QueryRowContext(ctx, "SELECT singleton FROM settings WHERE singleton=1").Scan(&one); err != nil {
			unavailable(w)
			return
		}
		reply(w, 200, map[string]bool{"ready": true})
		return
	case "/api/v1/auth":
		a.login(w, r, now)
		return
	}
	if action != "" && r.Method == "POST" {
		a.devicePost(w, r, deviceID, action, v2)
		return
	}
	cookie, err := r.Cookie(cookieName)
	if err != nil {
		fail(w, 401, "unauthorized")
		return
	}
	s, err := current(ctx, a.db, cookie.Value, now)
	if errors.Is(err, sql.ErrNoRows) {
		fail(w, 401, "unauthorized")
		return
	}
	if err != nil {
		unavailable(w)
		return
	}
	if path == invitationsPath {
		a.createInvitation(w, r, s, now)
		return
	}
	if path == probePath {
		a.probe(w, r, now)
		return
	}
	if viewer {
		a.signalViewer(w, r, s)
		return
	}
	if signalPost {
		a.signalAccess(w, r, s, signalID)
		return
	}
	if path == "/api/v1/capabilities" {
		commands := []string{}
		relay := false
		if a.signals != nil {
			commands = signalCommands()
			relay = a.signals.ice.available()
		}
		managedAccess := 0
		if a.legacyFixture {
			managedAccess = 1
		}
		reply(w, 200, map[string]any{"managedAccess": managedAccess, "platforms": platforms,
			"serverMode": map[string]any{"apiVersion": 2, "registrationById": true, "invitations": true, "connectById": a.signals != nil,
				"signalingVersion": signalingVersion, "commands": commands, "platforms": platforms, "relay": relay}})
		return
	}
	if hasRequest {
		a.portalAccess(w, r, s, requestID)
		return
	}
	if v2 {
		a.readDevicesV2(w, r, deviceID)
		return
	}
	if path == devicePath {
		devices, err := listDevices(ctx, a.db, now)
		if err != nil {
			unavailable(w)
			return
		}
		reply(w, 200, map[string]any{"devices": devices})
		return
	}
	if book.kind != "" {
		a.handleBook(w, r, book, s.ID, now)
		return
	}
	if r.Method == "DELETE" {
		if err = revoke(ctx, a.db, s.ID, path == "/api/v1/sessions", now); err != nil {
			unavailable(w)
			return
		}
		a.sweepSignals(false)
		setCookie(w, "", -1)
		w.WriteHeader(204)
		return
	}
	if path == "/api/v1/audit" {
		a.history(w, r)
		return
	}
	reply(w, 200, s)
}

func setCookie(w http.ResponseWriter, token string, age int) {
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: token, Path: "/", MaxAge: age, HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode})
}

func (a *api) login(w http.ResponseWriter, r *http.Request, now int64) {
	if t, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || t != "application/json" {
		fail(w, 415, "json_required")
		return
	}
	if wait := a.attempts.allow(r.RemoteAddr, now); wait > 0 {
		w.Header().Set("Retry-After", strconv.FormatInt(wait, 10))
		fail(w, 429, "rate_limited")
		return
	}
	var body struct {
		Secret string `json:"secret"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
	dec.DisallowUnknownFields()
	if dec.Decode(&body) != nil || dec.Decode(new(any)) != io.EOF || body.Secret == "" {
		fail(w, 400, "invalid_body")
		return
	}
	if subtle.ConstantTimeCompare(digest(body.Secret), a.secret) != 1 {
		if err := record(r.Context(), a.db, "login_failed", "", now); err != nil {
			unavailable(w)
			return
		}
		fail(w, 401, "unauthorized")
		return
	}
	s, token, err := issue(r.Context(), a.db, now)
	if err != nil {
		unavailable(w)
		return
	}
	setCookie(w, token, sessionTTL)
	reply(w, 200, s)
}

func (a *api) history(w http.ResponseWriter, r *http.Request) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		fail(w, 400, "invalid_query")
		return
	}
	for k, values := range q {
		if len(values) != 1 || (k != "kind" && k != "before" && k != "limit") {
			fail(w, 400, "invalid_query")
			return
		}
	}
	before := int64(math.MaxInt64)
	limit := 50
	if q.Has("before") {
		before, err = strconv.ParseInt(q.Get("before"), 10, 64)
	}
	if q.Has("limit") && err == nil {
		limit, err = strconv.Atoi(q.Get("limit"))
	}
	if err != nil || limit < 1 || limit > 100 || before <= 0 || len(q.Get("kind")) > 64 {
		fail(w, 400, "invalid_query")
		return
	}
	page, err := audit(r.Context(), a.db, before, limit, q.Get("kind"))
	if err != nil {
		unavailable(w)
		return
	}
	reply(w, 200, page)
}
