package main

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

const (
	signalFrameLimit   = 64 << 10
	signalQueueLimit   = 512 << 10
	signalWriteTimeout = 5 * time.Second
)

// The caller owns the single reader. Only the writer touches the network
// for outgoing data frames, including when a session lock is held by send.
type signalSocket struct {
	conn     *websocket.Conn
	out      chan []byte
	terminal chan signalMessage
	queued   atomic.Int64
	stop     chan struct{}
	once     sync.Once

	// Reader-owned state.
	first    bool
	arrivals [60]time.Time
	next     int
	seen     map[[2]string]int64
	swept    int64
}

// ServeHTTP checks role, origin, proxy and session before upgrade.
func upgradeSignal(w http.ResponseWriter, r *http.Request) (*signalSocket, error) {
	return upgradeWithHeaders(w, r, nil)
}

func upgradeWithHeaders(w http.ResponseWriter, r *http.Request, headers http.Header) (*signalSocket, error) {
	up := websocket.Upgrader{
		HandshakeTimeout: signalWriteTimeout,
		Error:            func(w http.ResponseWriter, _ *http.Request, status int, _ error) { fail(w, status, "invalid_upgrade") },
	}
	c, err := up.Upgrade(w, r, headers)
	if err != nil {
		return nil, err
	}
	c.SetReadLimit(signalFrameLimit)
	if err := c.SetReadDeadline(time.Now().Add(10 * time.Second)); err != nil {
		c.Close()
		return nil, err
	}
	s := &signalSocket{conn: c, out: make(chan []byte, 64), terminal: make(chan signalMessage, 1), stop: make(chan struct{}), first: true, seen: make(map[[2]string]int64)}
	pong := make(chan string, 1)
	c.SetPongHandler(func(data string) error {
		select {
		case pong <- data:
		default:
		}
		return nil
	})
	go s.writeLoop(pong)
	return s, nil
}

func (s *signalSocket) done() <-chan struct{} { return s.stop }

func (s *signalSocket) close() {
	s.once.Do(func() {
		close(s.stop)
		// Interrupt a stalled read or write without waiting on the caller's lock.
		go s.conn.Close()
	})
}

func (s *signalSocket) send(m signalMessage) bool {
	select {
	case <-s.stop:
		return false
	default:
	}
	b, err := json.Marshal(m)
	if err != nil || len(b) > signalFrameLimit {
		s.close()
		return false
	}
	n := int64(len(b))
	if s.queued.Add(n) <= signalQueueLimit {
		select {
		case s.out <- b:
			return true
		default:
		}
	}
	s.queued.Add(-n)
	s.close()
	return false
}

func (s *signalSocket) writeLoop(pong <-chan string) {
	defer s.close()
	ping := time.NewTicker(20 * time.Second)
	defer ping.Stop()
	var pending string
	var timeout <-chan time.Time
	for {
		select {
		case <-s.stop:
			return
		case m := <-s.terminal:
			// A final protocol message is best effort. The writer always closes
			// the viewer, even if the peer stopped reading.
			if s.conn.SetWriteDeadline(time.Now().Add(signalWriteTimeout)) == nil {
				_ = s.conn.WriteJSON(m)
			}
			return
		case <-ping.C:
			pending = rand.Text()
			if s.conn.WriteControl(websocket.PingMessage, []byte(pending), time.Now().Add(signalWriteTimeout)) != nil {
				return
			}
			timeout = time.After(10 * time.Second)
		case token := <-pong:
			if pending != "" && token == pending {
				pending = ""
				timeout = nil
			}
		case <-timeout:
			return
		case b := <-s.out:
			s.queued.Add(-int64(len(b)))
			select {
			case <-s.stop:
				return
			default:
			}
			if s.conn.SetWriteDeadline(time.Now().Add(signalWriteTimeout)) != nil || s.conn.WriteMessage(websocket.TextMessage, b) != nil {
				return
			}
		}
	}
}

func (s *signalSocket) receive() (signalMessage, error) {
	m, err := s.readFrame()
	if err != nil {
		s.close()
		return signalMessage{}, err
	}
	select {
	case <-s.stop:
		return signalMessage{}, errors.New("signal closed")
	default:
		return m, nil
	}
}

func (s *signalSocket) readFrame() (signalMessage, error) {
	kind, b, err := s.conn.ReadMessage()
	if err != nil {
		return signalMessage{}, err
	}
	if kind != websocket.TextMessage {
		return signalMessage{}, errors.New("expected text signal")
	}
	now := time.Now()
	if now.Sub(s.arrivals[s.next]) < time.Second {
		return signalMessage{}, errors.New("signal rate exceeded")
	}
	s.arrivals[s.next] = now
	s.next = (s.next + 1) % len(s.arrivals)
	m, err := decodeSignal(b)
	if err != nil {
		return signalMessage{}, err
	}
	if s.first {
		s.first = false
		if err := s.conn.SetReadDeadline(time.Time{}); err != nil {
			return signalMessage{}, err
		}
	}
	// The session layer independently checks freshness and maximum lifetime.
	if s.swept != now.Unix() {
		s.swept = now.Unix()
		for k, expiry := range s.seen {
			if expiry <= s.swept {
				delete(s.seen, k)
			}
		}
	}
	k := [2]string{m.Type, m.RequestID}
	if _, exists := s.seen[k]; exists {
		return signalMessage{}, errors.New("replayed signal")
	}
	if len(s.seen) >= 60*121 {
		return signalMessage{}, errors.New("signal replay cache full")
	}
	s.seen[k] = m.ExpiresAt
	return m, nil
}
