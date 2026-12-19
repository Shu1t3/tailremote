package signal

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

type fakeMedia struct {
	started func()
	closed  chan struct{}
}

func (m fakeMedia) Answer(string) (string, error) { m.started(); return "v=0\r\n", nil }
func (m fakeMedia) Quality(int, int) error        { return nil }
func (m fakeMedia) Audio(bool) error              { return nil }
func (m fakeMedia) Display(string) error          { return nil }
func (m fakeMedia) Stats() (float64, int)         { return 12, 300 }
func (m fakeMedia) Close()                        { close(m.closed) }

func TestHostSession(t *testing.T) {
	sockets := make(chan *websocket.Conn, 1)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v2/ws/host" || r.Header.Get("Origin") != "" {
			http.NotFound(w, r)
			return
		}
		var u websocket.Upgrader
		c, err := u.Upgrade(w, r, nil)
		if err == nil {
			sockets <- c
		}
	}))
	defer server.Close()
	client := websocket.Dialer{TLSClientConfig: server.Client().Transport.(*http.Transport).TLSClientConfig}
	old := websocket.DefaultDialer
	websocket.DefaultDialer = &client
	defer func() { websocket.DefaultDialer = old }()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	closed := make(chan struct{})
	host := Host{Origin: server.URL, DeviceID: "device", Key: key, Control: true, Displays: []string{"1"}, Audio: true,
		New: func(ice ICE, started, failed func()) (Media, error) {
			if ice.Policy != "auto" {
				return nil, invalid
			}
			return fakeMedia{started, closed}, nil
		}}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	completed := make(chan error, 1)
	go func() { completed <- host.Run(ctx) }()
	defer func() { cancel(); <-completed }()
	var c *websocket.Conn
	select {
	case c = <-sockets:
	case <-ctx.Done():
		t.Fatal("no WSS")
	}
	defer c.Close()
	c.SetReadDeadline(time.Now().Add(4 * time.Second))
	send := func(kind, sid, payload string) frame {
		t.Helper()
		f := frame{1, kind, "gen", rand.Text(), nil, time.Now().Unix() + 10, json.RawMessage(payload)}
		if sid != "" {
			f.Session = &sid
		}
		if err := c.WriteJSON(f); err != nil {
			t.Fatal(err)
		}
		return f
	}
	expect := func(kind string) frame {
		t.Helper()
		f, err := read(c)
		if err != nil || kind != f.Type || f.Generation != "gen" {
			t.Fatalf("expected %s, got %s %v", kind, f.Type, err)
		}
		return f
	}
	challenge := send("challenge", "", `{"nonce":"12345678901234567890123456789012"}`)
	proof := expect("proof")
	var p struct{ DeviceID, Signature string }
	if !decode(proof.Payload, &p) || p.DeviceID != "device" {
		t.Fatal("proof")
	}
	sig, _ := base64.StdEncoding.DecodeString(p.Signature)
	msg := fmt.Sprintf("TailRemote-WSS-host-v1\n%s\ndevice\ngen\n%s\n%d\n12345678901234567890123456789012", server.URL, challenge.Request, challenge.Expires)
	if !ed25519.Verify(pub, []byte(msg), sig) {
		t.Fatal("invalid signature")
	}
	send("authenticated", "", "{}")
	expect("heartbeat")
	step := func(kind, payload, response string) {
		t.Helper()
		f := send(kind, "s", payload)
		if got := expect(response); got.Request != f.Request || got.Session == nil || *got.Session != "s" {
			t.Fatal("correlation")
		}
	}
	step("grant", "{}", "accepted")
	send("ice", "s", `{"policy":"auto","servers":[]}`)
	step("status", "{}", "status_result")
	step("start", "{}", "ack")
	step("offer", `{"sdp":"v=0\r\n"}`, "answer")
	expect("started")
	step("stats", "{}", "stats_result")
	step("quality", `{"fps":15,"kbps":500}`, "ack")
	step("audio", `{"enabled":true}`, "ack")
	step("display", `{"displayId":"1"}`, "ack")
	send("end", "s", "{}")
	select {
	case <-closed:
	case <-ctx.Done():
		t.Fatal("media not closed")
	}
	send("grant", "new", "{}")
	expect("accepted")
	send("end", "s", "{}") // late shutdown must not close the new lease
	send("ice", "new", `{"policy":"auto","servers":[]}`)
	send("status", "new", "{}")
	expect("status_result")
	send("start", "s", "{}")
	if _, _, err = c.ReadMessage(); err == nil {
		t.Fatal("stale session command accepted")
	}
}

func TestLease(t *testing.T) {
	now := time.Now()
	l := &lease{id: "s", until: now.Add(8 * time.Second), sent: now.Add(-15 * time.Second), request: "renew", timeout: time.NewTimer(8 * time.Second)}
	defer l.timeout.Stop()
	ch := channel{Host: Host{Control: true}, generation: "gen", active: l}
	f := frame{1, "renewed", "gen", "wrong", &l.id, now.Unix() + 120, json.RawMessage("{}")}
	if ch.receive(f) == nil {
		t.Fatal("wrong request")
	}
	f.Request = l.request
	if ch.receive(f) != nil || !l.until.Equal(l.sent.Add(120*time.Second)) {
		t.Fatal("monotonic TTL exceeded")
	}
	if ch.receive(f) == nil {
		t.Fatal("replayed renewal")
	}
	if deadline(now, l.sent, now.Unix()+4).Unix() != now.Unix()+4 {
		t.Fatal("book expiration")
	}
	for _, kind := range []string{"grant", "start", "offer", "stats", "quality", "audio", "display", "other"} {
		f.Type = kind
		if ch.receive(f) == nil {
			t.Fatalf("accepted %s out of order", kind)
		}
	}
}
