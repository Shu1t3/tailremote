package main

import (
	"crypto/rand"
	"crypto/subtle"
	"io"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"time"
)

const (
	signalHostPath   = "/api/v2/ws/host"
	signalViewerPath = "/api/v2/ws/viewer"
	signalAccessPath = "/api/v2/access-requests"
)

type signalRequest struct {
	Commands []string `json:"commands"`
	PublicID string   `json:"publicId"`
	Version  int      `json:"signalingVersion"`
	Policy   string   `json:"policy"`
	Probe    bool     `json:"probe"`
}

func (a *api) signalAccess(w http.ResponseWriter, r *http.Request, s session, id string) {
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		fail(w, 415, "json_required")
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1024))
	if err != nil {
		fail(w, 400, "invalid_request")
		return
	}
	if id == "" {
		var in signalRequest
		if !decodeDeviceBody(raw, &in) || !publicIDPattern.MatchString(in.PublicID) || (in.Policy != "auto" && in.Policy != "relay") {
			fail(w, 400, "invalid_request")
			return
		}
		result, err := a.requestSignal(s, in)
		if err != nil {
			reportBookError(w, err)
			return
		}
		reply(w, 201, result)
		return
	}
	var in struct{ PIN, TabKey string }
	if !decodeDeviceBody(raw, &in) || !validPIN.MatchString(in.PIN) || !signalToken.MatchString(in.TabKey) {
		fail(w, 400, "invalid_request")
		return
	}
	result, err := a.approveSignal(w, r, s, id, in.PIN, in.TabKey)
	if err != nil {
		reportBookError(w, err)
		return
	}
	reply(w, 200, result)
}

func (a *api) requestSignal(s session, in signalRequest) (any, error) {
	if in.Version != signalingVersion {
		return nil, problem(409, "unsupported_version")
	}
	if !compatibleCommands(in.Commands) {
		return nil, problem(409, "unsupported_command")
	}
	for i, cmd := range in.Commands {
		if !slices.Contains(signalCommands(), cmd) || slices.Contains(in.Commands[:i], cmd) {
			return nil, problem(400, "invalid_request")
		}
	}
	hub := a.signals
	hub.Lock()
	defer hub.Unlock()
	now := a.now()
	var id, name string
	var version int
	if err := a.db.QueryRow("SELECT id,name,pin_version FROM devices WHERE public_id=? AND mode='server' AND revoked=0 AND pin_hash IS NOT NULL", in.PublicID).Scan(&id, &name, &version); err != nil {
		return nil, problem(403, "access_denied")
	}
	h := hub.hosts[id]
	switch h.state(now.Unix()) {
	case "offline":
		return nil, problem(409, "host_offline")
	case "update_required":
		return nil, problem(409, "unsupported_command")
	case "control_disabled":
		if !in.Probe {
			return nil, problem(409, "control_disabled")
		}
	case "online":
		if in.Probe {
			return nil, problem(409, "invalid_state")
		}
	}
	if h.active != nil {
		return nil, problem(409, "invalid_state")
	}
	if len(hub.requests) >= 1024 {
		return nil, problem(503, "overloaded")
	}
	tab := rand.Text() + rand.Text()
	g := &signalGrant{book: s, host: h, pinVersion: version, probe: in.Probe, relay: in.Policy == "relay", request: rand.Text(), tab: digest(tab), ready: make(chan struct{})}
	if g.relay && !hub.ice.available() {
		return nil, problem(503, "relay_unavailable")
	}
	for _, cmd := range in.Commands {
		if slices.Contains(h.commands, cmd) {
			g.commands = append(g.commands, cmd)
		}
	}
	g.extend(now)
	hub.requests[g.request] = g
	return map[string]any{"id": g.request, "name": name, "publicId": in.PublicID, "expiresAt": g.expires, "commands": g.commands, "tabKey": tab}, nil
}

func (a *api) approveSignal(w http.ResponseWriter, r *http.Request, s session, id, pin, tab string) (any, error) {
	hub := a.signals
	denied := problem(403, "access_denied")
	hub.Lock()
	g := hub.requests[id]
	if g == nil || g.book.ID != s.ID || subtle.ConstantTimeCompare(g.tab, digest(tab)) != 1 || !a.validGrant(g, a.now().Unix()) {
		hub.Unlock()
		return nil, denied
	}
	hub.Unlock()
	for _, source := range []string{r.RemoteAddr, "device-" + g.host.id} {
		if wait := a.approvalAttempts.allow(source, a.now().Unix()); wait > 0 {
			w.Header().Set("Retry-After", strconv.FormatInt(wait, 10))
			return nil, problem(429, "rate_limited")
		}
	}
	// Bound Argon2 memory independently of the incoming connection count.
	select {
	case hub.hash <- struct{}{}:
	default:
		return nil, problem(503, "overloaded")
	}
	var salt, hash []byte
	err := a.db.QueryRowContext(r.Context(), "SELECT pin_salt,pin_hash FROM devices WHERE id=? AND pin_version=? AND revoked=0", g.host.id, g.pinVersion).Scan(&salt, &hash)
	ok := err == nil && subtle.ConstantTimeCompare(pinDigest(pin, salt), hash) == 1
	<-hub.hash
	if err != nil {
		return nil, denied
	}
	if !ok {
		if err = a.signalEvent(g, "access_invalid_pin"); err != nil {
			return nil, err
		}
		return nil, problem(403, "invalid_pin")
	}
	hub.Lock()
	if hub.requests[id] != g || g.host.active != nil || !a.validGrant(g, a.now().Unix()) {
		hub.Unlock()
		return nil, denied
	}
	delete(hub.requests, id)
	g.host.active = g
	g.extend(a.now())
	g.bindBy = min(a.now().Unix()+10, g.expires)
	m := signalFrame("probe", g.host.generation, "", g.bindBy)
	if !g.probe {
		g.session = rand.Text()
		m = signalFrame("grant", g.host.generation, g.session, g.expires)
	}
	m.RequestID = id
	if a.signalEvent(g, "access_approved") != nil || !g.host.socket.send(m) {
		a.finishSignal(g)
		hub.Unlock()
		return nil, denied
	}
	hub.Unlock()
	select {
	case <-g.ready:
	case <-r.Context().Done():
	case <-time.After(10 * time.Second):
	}
	hub.Lock()
	defer hub.Unlock()
	if g.host.active != g || !g.accepted || r.Context().Err() != nil || !a.validGrant(g, a.now().Unix()) {
		a.finishSignal(g)
		return nil, denied
	}
	if g.probe {
		a.finishSignal(g)
		return map[string]bool{"probe": true}, nil
	}
	ticket := rand.Text() + rand.Text()
	g.ticket = digest(tab + "_" + ticket)
	g.generation = rand.Text()
	hub.sessions[g.session] = g
	return map[string]any{"ticket": ticket, "generation": g.generation, "sessionId": g.session, "expiresAt": g.bindBy}, nil
}
