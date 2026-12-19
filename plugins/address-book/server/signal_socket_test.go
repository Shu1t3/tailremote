package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func signalSocketPair(t *testing.T) (*signalSocket, *websocket.Conn) {
	t.Helper()
	ready := make(chan *signalSocket, 1)
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s, err := upgradeSignal(w, r)
		if err == nil {
			ready <- s
		}
	}))
	t.Cleanup(ts.Close)
	d := websocket.Dialer{TLSClientConfig: ts.Client().Transport.(*http.Transport).TLSClientConfig}
	c, _, err := d.Dial("wss"+strings.TrimPrefix(ts.URL, "https"), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	s := <-ready
	t.Cleanup(s.close)
	return s, c
}

func socketFrame() signalMessage {
	return signalMessage{Version: 1, Type: "start", RequestID: "req", SessionID: "sid", Generation: "gen", ExpiresAt: time.Now().Unix() + 30, Payload: json.RawMessage(`{}`)}
}

func expectSocketRejected(t *testing.T, s *signalSocket) {
	t.Helper()
	if _, err := s.receive(); err == nil {
		t.Fatal("accepted invalid frame")
	}
	select {
	case <-s.done():
	default:
		t.Fatal("socket still open")
	}
}

func TestSignalSocketRoundTripAndReplay(t *testing.T) {
	s, c := signalSocketPair(t)
	m := socketFrame()
	for _, typ := range []string{"start", "status"} {
		m.Type = typ
		if err := c.WriteJSON(m); err != nil {
			t.Fatal(err)
		}
		got, err := s.receive()
		if err != nil || got.Type != typ || !s.send(got) {
			t.Fatalf("round trip: %v", err)
		}
		kind, b, err := c.ReadMessage()
		if err != nil || kind != websocket.TextMessage {
			t.Fatalf("read text: %v", err)
		}
		echo, err := decodeSignal(b)
		if err != nil || echo.Type != typ || echo.RequestID != m.RequestID {
			t.Fatalf("echo: %v", err)
		}
	}
	if err := c.WriteJSON(m); err != nil {
		t.Fatal(err)
	}
	expectSocketRejected(t, s)
}

func TestSignalSocketRejectFrames(t *testing.T) {
	b, err := json.Marshal(socketFrame())
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		kind int
		data []byte
	}{
		{"binary", websocket.BinaryMessage, b},
		{"invalid", websocket.TextMessage, []byte("{")},
		{"oversize", websocket.TextMessage, append(b, []byte(strings.Repeat(" ", signalFrameLimit))...)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, c := signalSocketPair(t)
			if err := c.WriteMessage(tc.kind, tc.data); err != nil {
				t.Fatal(err)
			}
			expectSocketRejected(t, s)
		})
	}
}

func TestSignalSocketRate(t *testing.T) {
	s, c := signalSocketPair(t)
	m := socketFrame()
	for i := range 61 {
		m.RequestID = strconv.Itoa(i)
		if err := c.WriteJSON(m); err != nil {
			t.Fatal(err)
		}
		if i == 60 {
			expectSocketRejected(t, s)
			return
		}
		if _, err := s.receive(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSignalSocketQueue(t *testing.T) {
	for _, size := range []int{0, 60000, signalFrameLimit} {
		t.Run(strconv.Itoa(size), func(t *testing.T) {
			active, _ := signalSocketPair(t)
			// A second queue without a writer models a stalled consumer.
			s := &signalSocket{conn: active.conn, out: make(chan []byte, cap(active.out)), stop: make(chan struct{})}
			m := socketFrame()
			m.Payload = json.RawMessage(`{"sdp":"` + strings.Repeat("x", size) + `"}`)
			b, err := json.Marshal(m)
			if err != nil {
				t.Fatal(err)
			}
			capacity := min(64, (512<<10)/len(b))
			if len(b) > 64<<10 {
				capacity = 0
			}
			for range capacity {
				if !s.send(m) {
					t.Fatal("premature overflow")
				}
			}
			if s.send(m) || s.send(socketFrame()) {
				t.Fatal("queue accepted data after overflow")
			}
		})
	}
}

func TestSignalSocketCloseInterruptsReceive(t *testing.T) {
	s, _ := signalSocketPair(t)
	done := make(chan error, 1)
	go func() { _, err := s.receive(); done <- err }()
	for range 8 {
		go s.close()
	}
	select {
	case err := <-done:
		if err == nil || s.send(socketFrame()) {
			t.Fatal("closed socket accepted data")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("reader blocked")
	}
}
