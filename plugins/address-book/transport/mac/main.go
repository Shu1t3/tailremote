//go:build tailrtc

// Static macOS bridge. Handles are never reused. No Swift or Go pointer is
// retained across the ABI, including when a display stops during negotiation.
package main

/*
#include <stdint.h>
enum { BookOnline=1, BookProbe, BookStart, BookEnd, BookInput, BookQuality,
       BookAudio, BookDisplay, BookKeyframe, BookRoute };
typedef struct {
    uint64_t stream;
    int32_t kind;
    uint32_t first, second;
    uint8_t bytes[259];
} BookEvent;
*/
import "C"

import (
	"context"
	"crypto/ed25519"
	"errors"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/Shu1t3/tailremote/plugins/address-book/transport"
	"github.com/Shu1t3/tailremote/plugins/address-book/transport/signal"
)

func main() {}

var serial atomic.Uint64
var hosts, streams sync.Map

type host struct {
	ctx     context.Context
	cancel  context.CancelFunc
	events  chan C.BookEvent
	revoked atomic.Bool
}
type media struct {
	*transport.Session
	owner         *host
	id            uint64
	fail          func()
	mu            sync.Mutex
	since         time.Time
	frames, bytes int
	fps           float64
	kbps          int
}

func newHost(ctx context.Context, cancel context.CancelFunc) *host {
	return &host{ctx: ctx, cancel: cancel, events: make(chan C.BookEvent, 256)}
}

func (h *host) emit(kind int, id uint64, a, b uint32, data []byte) error {
	ev := C.BookEvent{kind: C.int32_t(kind), stream: C.uint64_t(id), first: C.uint32_t(a), second: C.uint32_t(b)}
	if len(data) <= len(ev.bytes) {
		copy(unsafe.Slice((*byte)(unsafe.Pointer(&ev.bytes[0])), len(ev.bytes)), data)
		select {
		case h.events <- ev:
			return nil
		default:
		}
	}
	// Losing a key-up or a terminal event cannot leave a session alive.
	h.cancel()
	return errors.New("platform event overflow")
}
func (h *host) open(ice signal.ICE, started, failed func()) (signal.Media, error) {
	id := serial.Add(1)
	var relay uint32
	cfg := transport.Config{Policy: ice.Policy, TURNHost: ice.TURNHost, TURNMinPort: ice.TURNMinPort, TURNMaxPort: ice.TURNMaxPort,
		OnStarted: started, OnClosed: failed,
		OnPair: func(local, remote string) {
			if local == "relay" || remote == "relay" {
				relay = 1
			}
		},
		OnConnected: func() { h.emit(C.BookStart, id, 0, 0, nil); h.emit(C.BookRoute, id, relay, 0, nil) },
		OnInput:     func(data []byte) { h.emit(C.BookInput, id, uint32(len(data)), 0, data) },
		OnKeyframe:  func() { h.emit(C.BookKeyframe, id, 0, 0, nil) },
	}
	for _, v := range ice.Servers {
		cfg.Servers = append(cfg.Servers, transport.Server(v))
	}
	session, err := transport.New(cfg)
	if err != nil {
		return nil, err
	}
	m := &media{Session: session, owner: h, id: id, fail: failed, since: time.Now()}
	streams.Store(id, m)
	return m, nil
}
func (m *media) Close() {
	streams.Delete(m.id)
	m.owner.emit(C.BookEnd, m.id, 0, 0, nil)
	m.Session.Close()
}
func (m *media) Quality(fps, kbps int) error {
	return m.owner.emit(C.BookQuality, m.id, uint32(fps), uint32(kbps), nil)
}
func (m *media) Audio(on bool) error {
	var n uint32
	if on {
		n = 1
	}
	return m.owner.emit(C.BookAudio, m.id, n, 0, nil)
}
func (m *media) Display(id string) error {
	n, err := strconv.ParseUint(id, 10, 32)
	if err != nil {
		return err
	}
	return m.owner.emit(C.BookDisplay, m.id, uint32(n), 0, nil)
}
func (m *media) Stats() (float64, int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return min(120, m.fps), min(100000, m.kbps)
}
func (m *media) record(n int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.frames++
	m.bytes += n
	if d := time.Since(m.since).Seconds(); d >= 1 {
		m.fps = float64(m.frames) / d
		m.kbps = int(float64(m.bytes) * .008 / d)
		m.since = time.Now()
		m.frames, m.bytes = 0, 0
	}
}
func lookup(id C.uint64_t) *media {
	v, ok := streams.Load(uint64(id))
	if !ok {
		return nil
	}
	m := v.(*media)
	select {
	case <-m.Done():
		return nil
	case <-m.owner.ctx.Done():
		return nil
	default:
		return m
	}
}

//export bookStartHost
func bookStartHost(origin, device *C.char, seed *C.uint8_t, length C.int, control C.int, displays *C.char) C.uint64_t {
	if seed == nil || length != ed25519.SeedSize {
		return 0
	}
	key := ed25519.NewKeyFromSeed(unsafe.Slice((*byte)(unsafe.Pointer(seed)), int(length)))
	ctx, cancel := context.WithCancel(context.Background())
	h := newHost(ctx, cancel)
	id := serial.Add(1)
	hosts.Store(id, h)
	client := signal.Host{Origin: C.GoString(origin), DeviceID: C.GoString(device), Key: key, Control: control != 0, Audio: true,
		Displays: strings.Split(C.GoString(displays), ","), New: h.open,
		Online: func() { h.emit(C.BookOnline, 0, 0, 0, nil) },
		Probed: func() { h.emit(C.BookProbe, 0, 0, 0, nil) }}
	go func() {
		defer clear(key)
		defer cancel()
		h.revoked.Store(errors.Is(client.Run(ctx), signal.ErrRevoked))
	}()
	return C.uint64_t(id)
}

//export bookStopHost
func bookStopHost(id C.uint64_t) {
	if value, ok := hosts.LoadAndDelete(uint64(id)); ok {
		value.(*host).cancel()
	}
}

//export bookNext
func bookNext(id C.uint64_t, out *C.BookEvent) C.int {
	value, ok := hosts.Load(uint64(id))
	if !ok {
		return 0
	}
	h := value.(*host)
	select {
	case <-h.ctx.Done():
		return 0
	case ev := <-h.events:
		if h.ctx.Err() != nil {
			return 0
		}
		*out = ev
		return 1
	}
}

//export bookRevoked
func bookRevoked(id C.uint64_t) C.int {
	if value, ok := hosts.Load(uint64(id)); ok && value.(*host).revoked.Load() {
		return 1
	}
	return 0
}

//export bookLive
func bookLive(id C.uint64_t) C.int {
	if value, ok := hosts.Load(uint64(id)); ok && value.(*host).ctx.Err() == nil {
		return 1
	}
	return 0
}

//export bookActive
func bookActive(id C.uint64_t) C.int {
	if lookup(id) != nil {
		return 1
	}
	return 0
}

//export bookFail
func bookFail(id C.uint64_t) {
	if m := lookup(id); m != nil {
		m.fail()
	}
}

//export bookProfile
func bookProfile(id C.uint64_t, profile *C.uint8_t) C.int {
	m := lookup(id)
	if m == nil {
		return -1
	}
	p, audio := m.Negotiated()
	copy(unsafe.Slice((*byte)(unsafe.Pointer(profile)), 15), p)
	if audio {
		return 1
	}
	return 0
}

//export bookSend
func bookSend(id C.uint64_t, data *C.uint8_t, n C.int, ts C.uint32_t, kind C.int) C.int {
	m := lookup(id)
	if m == nil || n <= 0 || data == nil {
		return 0
	}
	b := unsafe.Slice((*byte)(unsafe.Pointer(data)), int(n))
	if kind == 0 {
		if m.SendOpus(b, uint32(ts)) == nil {
			return 1
		}
	} else if count, err := m.SendH264(b, uint32(ts), kind == 2); err == nil && count > 0 {
		m.record(int(n))
		return 1
	}
	return 0
}
