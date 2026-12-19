package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Serialize transitions including ticket consumption and host replacement.
// Never acquire this lock inside a DB transaction or wait for network I/O
// under it. Socket writes only enqueue bounded frames.
type signalHub struct {
	sync.Mutex
	hosts              map[string]*signalHost
	requests, sessions map[string]*signalGrant
	ice                *signalICE
	closed             bool
	handshakes         limiter
	hash               chan struct{}
}
type signalHost struct {
	lastEnded      string
	socket         *signalSocket
	id, generation string
	last           int64
	control        bool
	commands       []string
	active         *signalGrant
}
type signalGrant struct {
	host                         *signalHost
	book                         session
	pinVersion                   int
	request, session, generation string
	tab, ticket                  []byte
	probe, relay                 bool
	expires, bindBy              int64
	deadline                     time.Time
	ready                        chan struct{}
	accepted                     bool
	viewer                       *signalSocket
	flow                         signalFlow
	commands                     []string
}

func newSignalHub(ice *signalICE) *signalHub {
	return &signalHub{hash: make(chan struct{}, 1), hosts: make(map[string]*signalHost), requests: make(map[string]*signalGrant), sessions: make(map[string]*signalGrant), ice: ice}
}

func signalFrame(kind, generation, session string, expires int64) signalMessage {
	return signalMessage{Version: 1, Type: kind, RequestID: rand.Text(), Generation: generation, SessionID: session, ExpiresAt: expires}
}

func compatibleCommands(commands []string) bool {
	for _, cmd := range []string{"status", "start", "offer", "answer", "end"} {
		if !slices.Contains(commands, cmd) {
			return false
		}
	}
	return true
}

func (h *signalHost) state(now int64) string {
	if h == nil || h.last == 0 || now >= h.last+90 {
		return "offline"
	}
	if !compatibleCommands(h.commands) {
		return "update_required"
	}
	if !h.control {
		return "control_disabled"
	}
	return "online"
}

func (a *api) signalStates(devices []deviceV2) {
	hub := a.signals
	if hub == nil {
		return
	}
	hub.Lock()
	defer hub.Unlock()
	now := a.now().Unix()
	for i, d := range devices {
		if d.Mode == serverMode && d.PINSet && !d.Revoked {
			devices[i].State = hub.hosts[d.ID].state(now)
		}
	}
}

func (a *api) signalHostChannel(w http.ResponseWriter, r *http.Request) {
	hub := a.signals
	if wait := hub.handshakes.allow(r.RemoteAddr, a.now().Unix()); wait > 0 {
		w.Header().Set("Retry-After", strconv.FormatInt(wait, 10))
		fail(w, 429, "rate_limited")
		return
	}
	headers := make(http.Header)
	if ice := a.signals.ice; ice != nil {
		headers.Set("X-TailRemote-Turn", ice.domain)
		headers.Set("X-TailRemote-Ports", ice.ports)
	}
	socket, err := upgradeWithHeaders(w, r, headers)
	if err != nil {
		return
	}
	defer socket.close()
	nonce := rand.Text() + rand.Text()
	m := signalFrame("challenge", rand.Text(), "", a.now().Unix()+10)
	m.Payload, _ = json.Marshal(map[string]string{"nonce": nonce})
	if !socket.send(m) {
		return
	}
	proof, err := socket.receive()
	if err != nil || proof.Type != "proof" || proof.Generation != m.Generation || proof.RequestID != m.RequestID || proof.ExpiresAt != m.ExpiresAt {
		return
	}
	var p struct{ DeviceID, Signature string }
	if json.Unmarshal(proof.Payload, &p) != nil {
		return
	}
	sig, err := base64.StdEncoding.Strict().DecodeString(p.Signature)
	if err != nil {
		return
	}
	signed := strings.Join([]string{"TailRemote-WSS-host-v1", a.origin, p.DeviceID, m.Generation, m.RequestID, strconv.FormatInt(m.ExpiresAt, 10), nonce}, "\n")
	h := &signalHost{socket: socket, id: p.DeviceID, generation: m.Generation}
	hub.Lock()
	var key []byte
	var revoked bool
	err = a.db.QueryRowContext(r.Context(), "SELECT public_key,revoked FROM devices WHERE id=? AND mode='server'", h.id).Scan(&key, &revoked)
	if hub.closed || err != nil || len(key) != ed25519.PublicKeySize || !ed25519.Verify(key, []byte(signed), sig) || a.now().Unix() >= m.ExpiresAt {
		hub.Unlock()
		return
	}
	if revoked {
		// Disclose revocation only after proving possession of this key.
		hub.Unlock()
		m.Type = "error"
		m.Payload = json.RawMessage(`{"code":"device_revoked"}`)
		socket.terminal <- m
		select {
		case <-socket.done():
		case <-r.Context().Done():
		}
		return
	}
	if old := hub.hosts[h.id]; old != nil {
		a.dropHost(old)
	}
	hub.hosts[h.id] = h
	socket.send(signalFrame("authenticated", h.generation, "", a.now().Unix()+30))
	hub.Unlock()
	defer func() { hub.Lock(); defer hub.Unlock(); a.dropHost(h) }()
	for {
		message, err := socket.receive()
		if err != nil {
			return
		}
		hub.Lock()
		ok := hub.hosts[h.id] == h && a.hostMessage(h, message)
		hub.Unlock()
		if !ok {
			return
		}
	}
}

func (a *api) hostMessage(h *signalHost, m signalMessage) bool {
	now := a.now().Unix()
	if m.Generation != h.generation || m.ExpiresAt <= now || m.ExpiresAt > now+30 {
		return false
	}
	// The DTLS close and viewer end can cross in flight. A late end for
	// exactly the last session must never displace a new one.
	if m.Type == "end" && m.SessionID != "" && h.lastEnded == m.SessionID {
		return true
	}
	g := h.active
	if m.Type == "heartbeat" {
		var beat struct {
			Control  bool
			Commands []string
		}
		if json.Unmarshal(m.Payload, &beat) != nil {
			return false
		}
		if h.last != 0 && now >= h.last+90 {
			return false
		}
		h.control, h.commands, h.last = beat.Control, beat.Commands, now
		if g != nil && !a.validGrant(g, now) {
			a.finishSignal(g)
		}
		return true
	}
	if g == nil || m.SessionID != g.session || !a.validGrant(g, now) {
		return false
	}
	if m.Type == "end" || m.Type == "error" {
		if g.viewer != nil {
			m.Generation = g.generation
			g.viewer.terminal <- m
			g.viewer = nil
		}
		a.terminateSignal(g, nil)
		return true
	}
	if !g.accepted {
		if m.RequestID != g.request || (g.probe && m.Type != "probe_ok") || (!g.probe && m.Type != "accepted") {
			return false
		}
		g.accepted = true
		g.bindBy = min(now+10, g.expires)
		close(g.ready)
		return true
	}
	if g.viewer == nil {
		return false
	}
	if m.Type == "renew" {
		g.extend(a.now())
		reply := signalFrame("renewed", h.generation, g.session, g.expires)
		reply.RequestID = m.RequestID
		if !a.issueICE(g) || !h.socket.send(reply) {
			a.finishSignal(g)
		}
		return true
	}
	return a.forwardSignal(g, m, true)
}

func (g *signalGrant) extend(now time.Time) {
	g.deadline = now.Add(120 * time.Second)
	g.expires = min(g.book.Expires, g.deadline.Unix())
}

func (a *api) validGrant(g *signalGrant, now int64) bool {
	if a.signals.hosts[g.host.id] != g.host || now >= g.expires || !a.now().Before(g.deadline) || (g.viewer == nil && g.bindBy != 0 && now >= g.bindBy) {
		return false
	}
	state := g.host.state(now)
	if (g.probe && state != "control_disabled") || (!g.probe && state != "online") || (g.relay && !a.signals.ice.available()) {
		return false
	}
	var one int
	return a.db.QueryRow(`SELECT 1 FROM devices d JOIN sessions s ON s.id=?
 WHERE s.expires_at>? AND d.id=? AND d.mode='server' AND d.pin_version=? AND d.revoked=0 AND d.pin_hash IS NOT NULL`, g.book.ID, now, g.host.id, g.pinVersion).Scan(&one) == nil
}

func (a *api) signalEvent(g *signalGrant, kind string) error {
	_, err := a.db.Exec("INSERT INTO audit_events(device_id,session_id,kind,created_at) VALUES(?,?,?,?)", g.host.id, g.book.ID, kind, a.now().Unix())
	return err
}

func (a *api) finishSignal(g *signalGrant) {
	end := signalFrame("end", g.host.generation, g.session, a.now().Unix()+30)
	a.terminateSignal(g, &end)
}

func (a *api) terminateSignal(g *signalGrant, notifyHost *signalMessage) {
	if g.host.active != g {
		return
	}
	g.host.active = nil
	delete(a.signals.sessions, g.session)
	if !g.accepted {
		close(g.ready)
	}
	if g.viewer != nil {
		g.viewer.close()
	}
	if !g.probe {
		g.host.lastEnded = g.session
		if notifyHost != nil {
			g.host.socket.send(*notifyHost)
		}
		_ = a.signalEvent(g, "lease_ended_signal")
	}
}

func (a *api) dropHost(h *signalHost) {
	hub := a.signals
	if hub.hosts[h.id] != h {
		return
	}
	h.socket.close()
	delete(hub.hosts, h.id)
	for id, g := range hub.requests {
		if g.host == h {
			delete(hub.requests, id)
		}
	}
	if h.active != nil {
		a.finishSignal(h.active)
	}
}

// Catch revocations by the local administration CLI and expired sessions.
func (a *api) sweepSignals(stop bool) {
	hub := a.signals
	if hub == nil {
		return
	}
	hub.Lock()
	defer hub.Unlock()
	if stop {
		hub.closed = true
	}
	now := a.now().Unix()
	for id, g := range hub.requests {
		if now >= g.expires {
			delete(hub.requests, id)
		}
	}
	if len(hub.hosts) == 0 {
		return
	}
	live := map[string]bool{}
	if !stop {
		rows, err := a.db.Query("SELECT id FROM devices WHERE mode='server' AND revoked=0")
		if err == nil {
			for rows.Next() {
				var id string
				if rows.Scan(&id) == nil {
					live[id] = true
				}
			}
			rows.Close()
		}
	}
	for id, h := range hub.hosts {
		if !live[id] || (h.last != 0 && now >= h.last+90) {
			a.dropHost(h)
			continue
		}
		if g := h.active; g != nil && !a.validGrant(g, now) {
			a.finishSignal(g)
		}
	}
}
