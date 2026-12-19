//go:build tailrtc

package transport

/*
#cgo CFLAGS: -I${SRCDIR}/../../../tailrtc/include
#include <stdlib.h>
#include "bridge.h"
*/
import "C"

import (
	"context"
	"errors"
	"runtime/cgo"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/pion/ice/v4"
)

type Session struct {
	cfg       Config
	ctx       context.Context
	cancel    context.CancelFunc
	mu        sync.Mutex
	closed    sync.Once
	failed    sync.Once
	workers   sync.WaitGroup
	handle    cgo.Handle
	rtc       *C.tailrtc_t
	endpoint  *endpoint
	out       chan []byte
	started   atomic.Bool
	connected chan struct{}
}

func New(cfg Config) (*Session, error) {
	if _, err := cfg.urls(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &Session{cfg: cfg, connected: make(chan struct{}), ctx: ctx, cancel: cancel, out: make(chan []byte, 128)}
	s.handle = cgo.NewHandle(s)
	s.rtc = C.tr_create(C.uintptr_t(s.handle))
	if s.rtc == nil {
		cancel()
		s.handle.Delete()
		return nil, errors.New("failed to create TailRTC transport")
	}
	return s, nil
}

func (s *Session) Close() {
	s.closed.Do(func() {
		s.cancel()
		s.mu.Lock()
		defer s.mu.Unlock()
		s.stop()
		C.tailrtc_destroy(s.rtc)
		s.handle.Delete()
	})
}

func (s *Session) stop() {
	s.cancel()
	if s.endpoint != nil {
		_ = s.endpoint.Close()
	}
	s.workers.Wait()
}

func (s *Session) fail() {
	if s.ctx.Err() != nil {
		return
	}
	s.failed.Do(func() {
		s.cancel()
		if s.cfg.OnClosed != nil {
			s.cfg.OnClosed()
		}
	})
}

//export trStop
func trStop(h C.uintptr_t) {
	// Close already joined all ICE and media workers before tailrtc_destroy.
	cgo.Handle(h).Value().(*Session).cancel()
}

//export trDisconnect
func trDisconnect(h C.uintptr_t) { cgo.Handle(h).Value().(*Session).fail() }

//export trSend
func trSend(h C.uintptr_t, bytes *C.uint8_t, n C.size_t) C.int {
	s := cgo.Handle(h).Value().(*Session)
	if n == 0 || n > 2048 || s.ctx.Err() != nil {
		return -1
	}
	select {
	case s.out <- C.GoBytes(unsafe.Pointer(bytes), C.int(n)):
		return C.int(n)
	default:
		return 0
	}
}

//export trKeyframe
func trKeyframe(h C.uintptr_t) {
	s := cgo.Handle(h).Value().(*Session)
	if s.cfg.OnKeyframe != nil && s.ctx.Err() == nil {
		s.cfg.OnKeyframe()
	}
}

// Negotiated returns the encoder profile and audio flag after DTLS.
func (s *Session) Negotiated() (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.ready() {
		return "", false
	}
	var st C.tailrtc_stats_t
	C.tailrtc_get_stats(s.rtc, &st)
	return C.GoString(&st.negotiated_profile_level_id[0]), st.audio_enabled != 0
}

//export trInput
func trInput(h C.uintptr_t, bytes *C.uint8_t, n C.size_t) {
	s := cgo.Handle(h).Value().(*Session)
	if s.cfg.OnInput == nil || s.ctx.Err() != nil || !s.started.Load() {
		return
	}
	b := C.GoBytes(unsafe.Pointer(bytes), C.int(n))
	if validInput(b) {
		s.cfg.OnInput(b)
	}
}

func (s *Session) Answer(offer string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx.Err() != nil || s.endpoint != nil {
		return "", errors.New("inactive session or repeated offer")
	}
	ctx, cancel := context.WithTimeout(s.ctx, 10*time.Second)
	defer cancel()
	e, err := gather(ctx, s.cfg)
	if err != nil {
		return "", err
	}
	s.endpoint = e
	// This generation cannot migrate or restart ICE. Loss of consent must
	// stop the capture path even when signaling is still reachable.
	if err = e.OnConnectionStateChange(func(state ice.ConnectionState) {
		if state == ice.ConnectionStateDisconnected || state == ice.ConnectionStateFailed {
			s.fail()
		}
	}); err != nil {
		return "", errors.New("ICE state listener unavailable")
	}
	u, p, err := e.remote(offer)
	if err != nil {
		return "", err
	}
	in := C.CString(offer)
	defer C.free(unsafe.Pointer(in))
	answer := make([]byte, 65536)
	out := (*C.char)(unsafe.Pointer(&answer[0]))
	if C.tailrtc_handle_offer(s.rtc, in, nil, 0, out, C.size_t(len(answer))) != 0 {
		return "", errors.New("TailRTC rejected offer")
	}
	sdp, err := e.answer(C.GoString(out))
	if err != nil {
		return "", err
	}
	s.workers.Go(func() { s.connect(e, u, p) })
	return sdp, nil
}

func (s *Session) connect(e *endpoint, u, p string) {
	ctx, cancel := context.WithTimeout(s.ctx, 15*time.Second)
	defer cancel()
	conn, err := e.Accept(ctx, u, p)
	if err != nil {
		s.fail()
		return
	}
	pair, err := e.GetSelectedCandidatePair()
	if err != nil || pair == nil || (s.cfg.Policy == "relay" && (pair.Local.Type() != ice.CandidateTypeRelay || pair.Remote.Type() != ice.CandidateTypeRelay)) {
		s.fail()
		return
	}
	if f := s.cfg.OnPair; f != nil {
		f(pair.Local.Type().String(), pair.Remote.Type().String())
	}
	if f := s.cfg.OnRelayProtocol; f != nil {
		protocol := "direct"
		for _, stat := range e.GetLocalCandidatesStats() {
			if stat.IP == pair.Local.Address() && stat.Port == pair.Local.Port() && stat.RelayProtocol != "" {
				protocol = stat.RelayProtocol
			}
		}
		f(protocol)
	}
	if s.ctx.Err() != nil || C.tailrtc_transport_ready(s.rtc) != 0 {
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
	s.workers.Go(s.awaitDTLS)
	buf := make([]byte, 65536)
	for s.ctx.Err() == nil {
		n, err := conn.Read(buf)
		if err != nil {
			break
		}
		if n == 0 || n > 2048 {
			continue
		}
		if C.tailrtc_transport_receive(s.rtc, (*C.uint8_t)(&buf[0]), C.size_t(n)) < 0 {
			break
		}
	}
	if s.ctx.Err() == nil {
		C.tailrtc_transport_closed(s.rtc)
		s.fail()
	}
}

// Connected closes once the DTLS handshake has completed. Always also wait
// on Done, which closes on revocation, transport failure or local shutdown.
func (s *Session) Connected() <-chan struct{} { return s.connected }
func (s *Session) Done() <-chan struct{}      { return s.ctx.Done() }

func (s *Session) awaitDTLS() {
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	timeout := time.NewTimer(15 * time.Second)
	defer timeout.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-timeout.C:
			s.fail()
			return
		case <-ticker.C:
			if C.tr_connected(s.rtc) != 0 {
				close(s.connected)
				if s.cfg.OnConnected != nil {
					s.cfg.OnConnected()
				}
				return
			}
		}
	}
}

// The capture path does not wait for negotiation or teardown. Close cancels
// the session before taking mu, and joins workers before freeing the C object.
func (s *Session) ready() bool {
	if s.ctx.Err() != nil {
		return false
	}
	select {
	case <-s.connected:
		return true
	default:
		return false
	}
}

var errInactive = errors.New("inactive transport")

// SendH264 enqueues one Annex B access unit and returns the packet count.
// The caller owns the buffer and may reuse it immediately on return.
func (s *Session) SendH264(frame []byte, timestamp90k uint32, keyframe bool) (int, error) {
	if !s.ready() || len(frame) == 0 || !s.mu.TryLock() {
		return 0, errInactive
	}
	defer s.mu.Unlock()
	if !s.ready() {
		return 0, errInactive
	}
	var key C.int
	if keyframe {
		key = 1
	}
	n := C.tr_video(s.rtc, (*C.uint8_t)(&frame[0]), C.size_t(len(frame)), C.uint32_t(timestamp90k), key)
	if n < 0 {
		return 0, errors.New("video enqueue failed")
	}
	if n > 0 && !s.started.Swap(true) && s.cfg.OnStarted != nil {
		s.cfg.OnStarted()
	}
	return int(n), nil
}

// SendOpus accepts a single encoded packet with a 48 kHz RTP timestamp.
func (s *Session) SendOpus(packet []byte, timestamp48k uint32) error {
	if !s.ready() || len(packet) == 0 || !s.mu.TryLock() {
		return errInactive
	}
	defer s.mu.Unlock()
	if !s.ready() {
		return errInactive
	}
	if C.tailrtc_send_audio_packet(s.rtc, (*C.uint8_t)(&packet[0]), C.size_t(len(packet)), C.uint32_t(timestamp48k)) < 0 {
		return errors.New("audio enqueue failed")
	}
	return nil
}
