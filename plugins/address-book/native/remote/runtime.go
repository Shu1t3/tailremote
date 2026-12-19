// Package remote adapts the authenticated WSS channel to a native host which
// owns TailRTC. The native thread drains events, never calling Go with a
// retained pointer. Closing the grant invalidates callbacks before teardown.
package remote

import (
	"context"
	"crypto/ed25519"
	"errors"
	"math/rand/v2"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Shu1t3/tailremote/plugins/address-book/transport"
	"github.com/Shu1t3/tailremote/plugins/address-book/transport/signal"
)

type Event struct {
	Kind int
	ID   uint64
	A, B int
	Data []byte
}

const (
	Offer = iota + 1
	Ready
	Datagram
	End
	Quality
	Audio
	Display
)

type Host struct {
	ctx      context.Context
	cancel   context.CancelFunc
	done     chan struct{}
	events   chan Event
	current  atomic.Pointer[stream]
	status   atomic.Value
	publicID string
}

var sequence atomic.Uint64
var inactive = errors.New("inactive stream")

func newHost(publicID string) *Host {
	ctx, cancel := context.WithCancel(context.Background())
	h := &Host{ctx: ctx, cancel: cancel, done: make(chan struct{}), events: make(chan Event, 128), publicID: publicID}
	h.status.Store("Подключение")
	return h
}

func Start(origin, id, publicID string, seed []byte, count int) *Host {
	h := newHost(publicID)
	key := ed25519.NewKeyFromSeed(seed)
	displays := make([]string, count)
	for i := range displays {
		displays[i] = strconv.Itoa(i + 1)
	}
	client := signal.Host{Origin: origin, DeviceID: id, Key: key, Control: true, Displays: displays, Audio: true, New: h.open,
		Online: func() { h.status.Store("В сети") }}
	go func() {
		defer close(h.done)
		defer clear(key)
		for delay := time.Second; h.ctx.Err() == nil; delay = min(delay*2, time.Minute) {
			began := time.Now()
			err := client.Run(h.ctx)
			if errors.Is(err, signal.ErrRevoked) {
				h.status.Store("Регистрация отозвана")
				return
			}
			h.status.Store("Нет связи с сервером")
			if time.Since(began) > 30*time.Second {
				delay = time.Second
			}
			select {
			case <-h.ctx.Done():
				return
			case <-time.After(delay/2 + rand.N(delay/2)):
			}
		}
	}()
	return h
}
func (h *Host) Stop() { h.cancel(); <-h.done }
func (h *Host) Status() string {
	p := h.publicID
	return "ID " + p[:4] + " " + p[4:8] + " " + p[8:] + " · " + h.status.Load().(string)
}
func (h *Host) Poll() Event {
	select {
	case ev := <-h.events:
		return ev
	case <-time.After(40 * time.Millisecond):
		return Event{}
	}
}
func (h *Host) Active(id uint64) bool {
	s := h.current.Load()
	return s != nil && s.id == id && s.ctx.Err() == nil
}

type stream struct {
	host            *Host
	id              uint64
	cfg             transport.Config
	ctx             context.Context
	cancel          context.CancelFunc
	answer          chan string
	out             chan []byte
	started, failed func()
	live            atomic.Bool
	once            sync.Once
	mu              sync.Mutex
	closed          bool
	workers         sync.WaitGroup
	stats           atomic.Uint64
}

func (h *Host) open(ice signal.ICE, started, failed func()) (signal.Media, error) {
	ctx, cancel := context.WithCancel(h.ctx)
	s := &stream{host: h, id: sequence.Add(1), ctx: ctx, cancel: cancel, answer: make(chan string, 1), out: make(chan []byte, 128), started: started, failed: failed}
	s.cfg = transport.Config{Policy: ice.Policy, TURNHost: ice.TURNHost, TURNMinPort: ice.TURNMinPort, TURNMaxPort: ice.TURNMaxPort,
		OnPair: func(a, b string) {
			if a == "relay" || b == "relay" {
				h.status.Store("Через ретранслятор")
			} else {
				h.status.Store("Напрямую")
			}
		}}
	for _, v := range ice.Servers {
		s.cfg.Servers = append(s.cfg.Servers, transport.Server(v))
	}
	if !h.current.CompareAndSwap(nil, s) {
		cancel()
		return nil, inactive
	}
	return s, nil
}
func (s *stream) fail() {
	s.once.Do(func() { s.cancel(); s.failed() })
}
func (s *stream) emit(kind, a, b int, data []byte) error {
	if s.ctx.Err() != nil {
		return inactive
	}
	select {
	case <-s.ctx.Done():
		return inactive
	case s.host.events <- Event{kind, s.id, a, b, data}:
		return nil
	default:
		if kind == Datagram {
			return nil
		}
		s.fail()
		return inactive
	}
}
func (s *stream) Answer(offer string) (string, error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return "", inactive
	}
	s.workers.Add(1)
	s.mu.Unlock()
	defer s.workers.Done()
	ctx, cancel := context.WithTimeout(s.ctx, 12*time.Second)
	defer cancel()
	path, err := transport.Prepare(ctx, s.cfg, offer, s.fail)
	if err != nil {
		return "", err
	}
	if err = s.emit(Offer, 0, 0, []byte(offer)); err != nil {
		path.Close()
		return "", err
	}
	var raw string
	select {
	case <-ctx.Done():
		path.Close()
		return "", ctx.Err()
	case raw = <-s.answer:
	}
	answer, err := path.Answer(raw)
	if err != nil {
		path.Close()
		return "", err
	}
	s.workers.Go(func() { s.pipe(path) })
	return answer, nil
}
func (s *stream) pipe(path *transport.Path) {
	closePath := sync.OnceFunc(func() { _ = path.Close() })
	defer closePath()
	stop := context.AfterFunc(s.ctx, closePath)
	defer stop()
	conn, err := path.Connect(s.ctx)
	if err != nil || s.emit(Ready, 0, 0, nil) != nil {
		s.fail()
		return
	}
	s.workers.Go(func() {
		for {
			select {
			case <-s.ctx.Done():
				return
			case b := <-s.out:
				if _, err := conn.Write(b); err != nil {
					s.fail()
					return
				}
			}
		}
	})
	buf := make([]byte, 65536)
	for s.ctx.Err() == nil {
		n, err := conn.Read(buf)
		if err != nil {
			s.fail()
			return
		}
		if n > 0 && n <= 2048 {
			_ = s.emit(Datagram, 0, 0, append([]byte(nil), buf[:n]...))
		}
	}
}
func (s *stream) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	s.host.current.CompareAndSwap(s, nil)
	s.cancel()
	s.mu.Unlock()
	s.workers.Wait()
	s.host.status.Store("В сети")
	select {
	case s.host.events <- Event{Kind: End, ID: s.id}:
	default:
	}
}
func (s *stream) Quality(fps, kbps int) error { return s.emit(Quality, fps, kbps, nil) }
func (s *stream) Display(id string) error {
	n, err := strconv.Atoi(id)
	if err != nil || n < 1 {
		return inactive
	}
	return s.emit(Display, n, 0, nil)
}
func (s *stream) Audio(on bool) error {
	n := 0
	if on {
		n = 1
	}
	return s.emit(Audio, n, 0, nil)
}
func (s *stream) Stats() (float64, int) {
	v := s.stats.Load()
	return float64(v >> 32), int(uint32(v))
}

// Handle returns a byte count for send, 0 for backpressure, -1 for denial.
func (h *Host) Handle(id uint64, op int, data []byte, a, b int) int {
	s := h.current.Load()
	if s == nil || s.id != id || s.ctx.Err() != nil {
		return -1
	}
	switch op {
	case Answer:
		if len(data) == 0 || len(data) > 49152 {
			return -1
		}
		select {
		case s.answer <- string(data):
		default:
			return -1
		}
	case Send:
		if len(data) == 0 || len(data) > 2048 {
			return -1
		}
		select {
		case s.out <- append([]byte(nil), data...):
			return len(data)
		default:
			return 0
		}
	case Started:
		if !s.live.Swap(true) {
			s.started()
		}
	case Failed:
		s.fail()
	case Input:
		if !s.live.Load() || !transport.ValidInput(data) {
			return -1
		}
	case Stats:
		if a < 0 || b < 0 {
			return -1
		}
		s.stats.Store(uint64(min(a, 120))<<32 | uint64(min(b, 100000)))
	default:
		return -1
	}
	return 1
}

const (
	Answer = iota + 10
	Send
	Started
	Failed
	Input
	Stats
)
