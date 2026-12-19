package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

type signalLab struct {
	*deviceFixture
	d          deviceV2
	server     *httptest.Server
	clock      atomic.Int64
	other      *http.Cookie
	h          *websocket.Conn
	generation string
	policy     string
}
type signalTicket struct {
	ID, TabKey, Ticket, Generation, SessionID string
	ExpiresAt                                 int64
	Probe                                     bool
}

func newSignalLab(t *testing.T) *signalLab {
	f := newDeviceFixture(t)
	l := &signalLab{policy: "auto", deviceFixture: f, other: signIn(t, f.a)}
	l.d = f.postV2("", f.serverRegistration(), 201, "")
	f.postV2("/"+l.d.ID+"/pin", `{"pin":"001234","confirmation":"001234"}`, 200, "")
	l.clock.Store(f.now.Unix())
	f.a.now = func() time.Time { return time.Unix(l.clock.Load(), 0) }
	f.a.signals = newSignalHub(nil)
	l.server = httptest.NewTLSServer(f.a)
	t.Cleanup(func() { l.server.Close(); l.a.sweepSignals(true) })
	return l
}

func (l *signalLab) dial(c *http.Cookie) *websocket.Conn {
	l.t.Helper()
	path := signalHostPath
	headers := http.Header{"Host": {strings.TrimPrefix(testOrigin, "https://")}}
	if c != nil {
		path = signalViewerPath
		headers.Set("Origin", testOrigin)
		headers.Set("Cookie", c.Name+"="+c.Value)
	}
	dialer := websocket.Dialer{TLSClientConfig: l.server.Client().Transport.(*http.Transport).TLSClientConfig}
	conn, _, err := dialer.Dial("wss"+strings.TrimPrefix(l.server.URL, "https")+path, headers)
	if err != nil {
		l.t.Fatal(err)
	}
	l.t.Cleanup(func() { conn.Close() })
	return conn
}

func (l *signalLab) read(c *websocket.Conn, kind string) signalMessage {
	l.t.Helper()
	c.SetReadDeadline(time.Now().Add(4 * time.Second))
	_, b, err := c.ReadMessage()
	if kind == "" {
		if err == nil || !websocket.IsCloseError(err, 1006, 1000, 1008) {
			l.t.Fatalf("expected closed channel, got %s %v", b, err)
		}
		return signalMessage{}
	}
	if err != nil {
		l.t.Fatalf("waiting for %s: %v", kind, err)
	}
	m, err := decodeSignal(b)
	if err != nil || m.Type != kind {
		l.t.Fatalf("want %s, got %s %v", kind, b, err)
	}
	return m
}

func (l *signalLab) send(c *websocket.Conn, m signalMessage, kind, body string) {
	l.t.Helper()
	m.Type = kind
	m.Payload = json.RawMessage(body)
	if err := c.WriteJSON(m); err != nil {
		l.t.Fatal(err)
	}
}

func (l *signalLab) prove() signalMessage {
	l.h = l.dial(nil)
	m := l.read(l.h, "challenge")
	l.generation = m.Generation
	var p struct{ Nonce string }
	json.Unmarshal(m.Payload, &p)
	data := fmt.Sprintf("TailRemote-WSS-host-v1\n%s\n%s\n%s\n%s\n%d\n%s", testOrigin, l.d.ID, m.Generation, m.RequestID, m.ExpiresAt, p.Nonce)
	signature := base64.StdEncoding.EncodeToString(ed25519.Sign(l.key, []byte(data)))
	m.Type = "proof"
	m.Payload = json.RawMessage(fmt.Sprintf(`{"deviceId":%q,"signature":%q}`, l.d.ID, signature))
	l.send(l.h, m, "proof", string(m.Payload))
	return m
}

func TestSignalRevokedProof(t *testing.T) {
	l := newSignalLab(t)
	l.postV2("/"+l.d.ID+"/revoke", "{}", 200, "")
	m := l.prove()
	reply := l.read(l.h, "error")
	if reply.RequestID != m.RequestID || string(reply.Payload) != `{"code":"device_revoked"}` {
		t.Fatal("unexpected revocation")
	}
	_, l.key, _ = ed25519.GenerateKey(rand.Reader)
	l.prove()
	l.read(l.h, "")
}

func (l *signalLab) connect(control bool) signalMessage {
	m := l.prove()
	l.read(l.h, "authenticated")
	l.beat(control)
	return m
}

func (l *signalLab) beat(control bool) {
	commands, _ := json.Marshal(signalCommands())
	l.send(l.h, signalFrame("", l.generation, "", l.clock.Load()+30), "heartbeat", fmt.Sprintf(`{"commands":%s,"control":%t}`, commands, control))
	for i := 0; i < 500; i++ {
		hub := l.a.signals
		hub.Lock()
		h := hub.hosts[l.d.ID]
		ok := h != nil && h.last == l.clock.Load() && h.control == control
		hub.Unlock()
		if ok {
			return
		}
		time.Sleep(time.Millisecond)
	}
	l.t.Fatal("no heartbeat")
}

func (l *signalLab) request(probe bool, code int) signalTicket {
	l.t.Helper()
	commands, _ := json.Marshal(signalCommands())
	w := call(l.t, l.a, code, "POST", signalAccessPath, testOrigin, fmt.Sprintf(`{"publicId":%q,"signalingVersion":1,"policy":%q,"probe":%t,"commands":%s}`, l.d.PublicID, l.policy, probe, commands), l.cookie)
	var p signalTicket
	if json.Unmarshal(w.Body.Bytes(), &p) != nil || (code == 201 && (p.TabKey == "" || p.ExpiresAt <= l.clock.Load() || p.ExpiresAt > l.clock.Load()+120)) {
		l.t.Fatal(w.Body.String())
	}
	return p
}

func (l *signalLab) approve(probe bool) signalTicket {
	l.t.Helper()
	p := l.request(probe, 201)
	r := httptest.NewRequest("POST", testOrigin+signalAccessPath+"/"+p.ID, strings.NewReader(fmt.Sprintf(`{"pin":"001234","tabKey":%q}`, p.TabKey)))
	r.Header.Set("Origin", testOrigin)
	r.Header.Set("Content-Type", "application/json")
	r.AddCookie(l.cookie)
	w := httptest.NewRecorder()
	done := make(chan struct{})
	go func() { l.a.ServeHTTP(w, r); close(done) }()
	kind, response := "grant", "accepted"
	if probe {
		kind, response = "probe", "probe_ok"
	}
	m := l.read(l.h, kind)
	if m.RequestID != p.ID || m.Generation != l.generation {
		l.t.Fatal("grant binding")
	}
	m.ExpiresAt = l.clock.Load() + 10
	l.send(l.h, m, response, "{}")
	<-done
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &p) != nil || p.Probe != probe || probe != (p.Ticket == "") {
		l.t.Fatal(w.Code, w.Body.String())
	}
	return p
}

func (l *signalLab) bind(p signalTicket, c *http.Cookie, valid bool) *websocket.Conn {
	l.t.Helper()
	v := l.dial(c)
	l.send(v, signalFrame("", p.Generation, p.SessionID, p.ExpiresAt), "bind", fmt.Sprintf(`{"ticket":%q}`, p.TabKey+"_"+p.Ticket))
	if valid {
		l.read(v, "ice")
		l.read(l.h, "ice")
	} else {
		l.read(v, "")
	}
	return v
}

func TestSignalAccess(t *testing.T) {
	l := newSignalLab(t)
	call(t, l.a, 403, "GET", signalHostPath, testOrigin, "", nil)
	call(t, l.a, 403, "GET", signalViewerPath, "https://other.invalid", "", l.cookie)
	call(t, l.a, 401, "GET", signalViewerPath, testOrigin, "", nil)
	call(t, l.a, 400, "GET", signalViewerPath+"?x=1", testOrigin, "", l.cookie)
	l.request(false, 409)
	proof := l.connect(false)
	l.request(false, 409)
	l.approve(true)
	l.request(false, 409)
	l.connect(true)
	bad := l.dial(nil)
	challenge := l.read(bad, "challenge")
	l.send(bad, challenge, "proof", string(proof.Payload))
	l.read(bad, "")
	p := l.request(false, 201)
	path := signalAccessPath + "/" + p.ID
	body := fmt.Sprintf(`{"pin":"001234","tabKey":%q}`, p.TabKey)
	call(t, l.a, 403, "POST", path, testOrigin, body, l.other)
	call(t, l.a, 403, "POST", path, testOrigin, strings.Replace(body, "001234", "000000", 1), l.cookie)
	l.clock.Add(60)
	l.beat(true)
	l.clock.Add(60)
	l.beat(true)
	call(t, l.a, 403, "POST", path, testOrigin, body, l.cookie)
	p = l.approve(false)
	l.bind(p, l.other, false)
	wrong := p
	wrong.TabKey = rand.Text() + rand.Text()
	l.bind(wrong, l.cookie, false)
	v := l.bind(p, l.cookie, true)
	l.bind(p, l.cookie, false)
	l.request(false, 409)
	old := l.h
	l.connect(true)
	l.read(old, "")
	l.read(v, "")
	l.bind(p, l.cookie, false)
	p = l.approve(false)
	l.clock.Add(10)
	l.bind(p, l.cookie, false)
	l.a.sweepSignals(false)
	l.read(l.h, "end")
}

func TestSignalFlow(t *testing.T) {
	l := newSignalLab(t)
	l.connect(true)
	p := l.approve(false)
	v := l.bind(p, l.cookie, true)
	exchange := func(kind, body, resp, result string) {
		t.Helper()
		m := signalFrame("", p.Generation, p.SessionID, l.clock.Load()+1)
		l.send(v, m, kind, body)
		h := l.read(l.h, kind)
		if h.Generation != l.generation || h.RequestID != m.RequestID {
			t.Fatal("host correlation")
		}
		l.send(l.h, h, resp, result)
		got := l.read(v, resp)
		if got.Generation != p.Generation || got.RequestID != m.RequestID {
			t.Fatal("viewer correlation")
		}
	}
	exchange("status", "{}", "status_result", `{"displays":["main"],"audio":true}`)
	exchange("start", "{}", "ack", "{}")
	exchange("offer", `{"sdp":"v=0\r\n"}`, "answer", `{"sdp":"v=0\r\n"}`)
	l.send(l.h, signalFrame("", l.generation, p.SessionID, l.clock.Load()+1), "started", "{}")
	l.send(l.h, signalFrame("", l.generation, p.SessionID, l.clock.Load()+1), "candidate", `{"mid":"0","candidate":"candidate:1 1 udp 100 192.0.2.1 50432 typ relay"}`)
	l.read(v, "candidate")
	exchange("display", `{"displayId":"main"}`, "ack", "{}")
	exchange("stats", "{}", "stats_result", `{"fps":30,"kbps":5000}`)
	l.clock.Add(30)
	l.beat(true)
	m := signalFrame("", l.generation, p.SessionID, l.clock.Load()+1)
	l.send(l.h, m, "renew", "{}")
	l.read(l.h, "ice")
	l.read(v, "ice")
	renewed := l.read(l.h, "renewed")
	if renewed.RequestID != m.RequestID || renewed.ExpiresAt != l.clock.Load()+120 {
		t.Fatal("renewal")
	}
	l.clock.Add(60)
	l.beat(true)
	l.clock.Add(59)
	l.a.sweepSignals(false)
	exchange("quality", `{"fps":30,"kbps":1000}`, "ack", "{}")
	l.clock.Add(1)
	l.a.sweepSignals(false)
	l.read(v, "")
	l.read(l.h, "end")
	l.bind(p, l.cookie, false)
	var events string
	err := l.a.db.QueryRow(`SELECT group_concat(kind, ',') FROM
 (SELECT kind FROM audit_events WHERE device_id=? AND kind IN
 ('access_approved','lease_issued','session_started','lease_ended_signal') ORDER BY id)`, l.d.ID).Scan(&events)
	if err != nil || events != "access_approved,lease_issued,session_started,lease_ended_signal" {
		t.Fatalf("unexpected access history %s, %v", events, err)
	}
}

func TestSignalRevocation(t *testing.T) {
	for _, kind := range []string{"logout", "pin", "revoke", "secret", "disabled", "session", "generation", "command", "restart"} {
		t.Run(kind, func(t *testing.T) {
			l := newSignalLab(t)
			l.connect(true)
			p := l.approve(false)
			v := l.bind(p, l.cookie, true)
			switch kind {
			case "disabled":
				l.beat(false)
			case "secret":
				if err := migrate(t.Context(), l.a.db, "replacement", l.clock.Load()); err != nil {
					t.Fatal(err)
				}
				l.a.sweepSignals(false)
			case "logout":
				call(t, l.a, 204, "DELETE", "/api/v1/sessions/current", testOrigin, "", l.cookie)
			case "pin":
				l.postV2("/"+l.d.ID+"/pin", `{"currentPin":"001234","pin":"123456","confirmation":"123456"}`, 200, "")
			case "revoke":
				l.postV2("/"+l.d.ID+"/revoke", "{}", 200, "")
			case "restart":
				l.a.sweepSignals(true)
			case "session":
				l.send(v, signalFrame("", p.Generation, rand.Text(), l.clock.Load()+10), "status", "{}")
			case "generation":
				l.send(v, signalFrame("", rand.Text(), p.SessionID, l.clock.Load()+10), "status", "{}")
			case "command":
				l.send(v, signalFrame("", p.Generation, p.SessionID, l.clock.Load()+10), "start", "{}")
			}
			l.read(v, "")
			if kind != "revoke" && kind != "restart" {
				l.read(l.h, "end")
			}
		})
	}
}

func TestSignalTerminate(t *testing.T) {
	l := newSignalLab(t)
	l.connect(true)
	for _, host := range []bool{true, false} {
		p := l.approve(false)
		v := l.bind(p, l.cookie, true)
		src, dst, generation := v, l.h, p.Generation
		if host {
			src, dst, generation = l.h, v, l.generation
		}
		m := signalFrame("", generation, p.SessionID, l.clock.Load()+10)
		l.send(src, m, "end", "{}")
		if got := l.read(dst, "end"); got.RequestID != m.RequestID || got.Generation == generation {
			t.Fatal("end correlation")
		}
		l.read(v, "")
	}
}

func TestSignalEligibility(t *testing.T) {
	l := newSignalLab(t)
	l.connect(true)
	req := signalRequest{PublicID: l.d.PublicID, Version: 1, Policy: "relay", Commands: signalCommands()}
	for _, code := range []string{"relay_unavailable", "unsupported_version", "unsupported_command"} {
		_, err := l.a.requestSignal(session{}, req)
		if e, ok := err.(bookProblem); !ok || e.code != code {
			t.Fatalf("expected %s, got %v", code, err)
		}
		if code == "relay_unavailable" {
			req.Version = 2
		} else {
			req.Version = 1
			req.Commands = []string{"status"}
		}
	}
	path := devicesV2 + "/" + l.d.PublicID
	for _, state := range []string{"online", "offline"} {
		w := call(t, l.a, 200, "GET", path, "", "", l.cookie)
		if !strings.Contains(w.Body.String(), `"state":"`+state+`"`) {
			t.Fatal(w.Body.String())
		}
		l.clock.Add(90)
		l.a.sweepSignals(false)
	}
	l.read(l.h, "")
}

func TestSignalBookExpiry(t *testing.T) {
	l := newSignalLab(t)
	if _, err := l.a.db.Exec("UPDATE sessions SET expires_at=?", l.clock.Load()+45); err != nil {
		t.Fatal(err)
	}
	l.connect(true)
	p := l.approve(false)
	v := l.bind(p, l.cookie, true)
	l.send(l.h, signalFrame("", l.generation, p.SessionID, l.clock.Load()+10), "renew", "{}")
	l.read(l.h, "ice")
	l.read(v, "ice")
	if m := l.read(l.h, "renewed"); m.ExpiresAt != l.clock.Load()+45 {
		t.Fatal("book expiry ignored")
	}
	l.clock.Add(45)
	l.a.sweepSignals(false)
	l.read(v, "")
	l.read(l.h, "end")
	call(t, l.a, 401, "POST", signalAccessPath, testOrigin, "{}", l.cookie)
}

func TestSignalRelaySession(t *testing.T) {
	l := newSignalLab(t)
	status := filepath.Join(t.TempDir(), "ready")
	if err := os.WriteFile(status, fmt.Appendf(nil, "%d", time.Now().Unix()), 0600); err != nil {
		t.Fatal(err)
	}
	l.a.signals.ice = &signalICE{domain: "turn.lab.test", status: status, key: []byte(strings.Repeat("12", 32))}
	l.policy = "relay"
	l.connect(true)
	p := l.approve(false)
	v := l.dial(l.cookie)
	l.send(v, signalFrame("", p.Generation, p.SessionID, p.ExpiresAt), "bind", fmt.Sprintf(`{"ticket":%q}`, p.TabKey+"_"+p.Ticket))
	users := map[string]bool{}
	for _, c := range []*websocket.Conn{l.h, v} {
		m := l.read(c, "ice")
		var payload struct {
			Policy  string
			Servers []signalICEServer
		}
		if err := json.Unmarshal(m.Payload, &payload); err != nil || payload.Policy != "relay" || len(payload.Servers) != 3 {
			t.Fatal("relay parameters")
		}
		user := payload.Servers[0].Username
		if users[user] || user == "" {
			t.Fatal("expected per-peer credentials")
		}
		users[user] = true
	}
	if err := os.Remove(status); err != nil {
		t.Fatal(err)
	}
	l.a.sweepSignals(false)
	l.read(l.h, "end")
	l.read(v, "")
	l.request(false, 503)
}

func TestSignalLostHost(t *testing.T) {
	l := newSignalLab(t)
	l.connect(true)
	p := l.approve(false)
	v := l.bind(p, l.cookie, true)
	l.h.Close()
	l.read(v, "")
	l.request(false, 409)
	l.connect(true)
	l.bind(p, l.cookie, false)
	// A fresh generation cannot renew the old viewer's session.
	l.send(l.h, signalFrame("", l.generation, p.SessionID, l.clock.Load()+10), "renew", "{}")
	l.read(l.h, "")
}

func TestSignalTicketRace(t *testing.T) {
	l := newSignalLab(t)
	l.connect(true)
	p := l.approve(false)
	viewers := []*websocket.Conn{l.dial(l.cookie), l.dial(l.cookie)}
	for _, v := range viewers {
		l.send(v, signalFrame("", p.Generation, p.SessionID, p.ExpiresAt), "bind", fmt.Sprintf(`{"ticket":%q}`, p.TabKey+"_"+p.Ticket))
	}
	l.read(l.h, "ice")
	count := 0
	for _, v := range viewers {
		v.SetReadDeadline(time.Now().Add(4 * time.Second))
		_, b, err := v.ReadMessage()
		if websocket.IsCloseError(err, 1006) {
			continue
		}
		m, decodeErr := decodeSignal(b)
		if err != nil || decodeErr != nil || m.Type != "ice" {
			t.Fatal("unexpected bind result", err)
		}
		count++
	}
	if count != 1 {
		t.Fatalf("%d viewers received ICE", count)
	}
}

// A process restart preserves the SQLite cookie and device registration, but
// even an unspent ticket must be rejected before and after host reconnect.
func TestSignalRestartBeforeBind(t *testing.T) {
	l := newSignalLab(t)
	l.connect(true)
	p := l.approve(false)
	l.a.sweepSignals(true)
	l.read(l.h, "")
	a := &api{db: l.a.db, secret: l.a.secret, origin: l.a.origin, now: l.a.now, signals: newSignalHub(nil)}
	server := httptest.NewTLSServer(a)
	t.Cleanup(func() { server.Close(); a.sweepSignals(true) })
	fresh := &signalLab{deviceFixture: &deviceFixture{t: t, a: a, cookie: l.cookie, key: l.key}, d: l.d, server: server}
	fresh.clock.Store(l.clock.Load())
	fresh.bind(p, fresh.cookie, false)
	fresh.connect(true)
	fresh.bind(p, fresh.cookie, false)
}

func TestSignalCrossedEnd(t *testing.T) {
	l := newSignalLab(t)
	l.connect(true)
	p := l.approve(false)
	v := l.bind(p, l.cookie, true)
	l.send(v, signalFrame("", p.Generation, p.SessionID, l.clock.Load()+10), "end", "{}")
	l.read(l.h, "end")
	next := l.approve(false)
	l.send(l.h, signalFrame("", l.generation, p.SessionID, l.clock.Load()+10), "end", "{}")
	l.bind(next, l.cookie, true)
}
