//go:build tailrtc

package main

import (
	"context"
	"testing"

	"github.com/Shu1t3/tailremote/plugins/address-book/transport/signal"
)

func TestBridgeStopsStaleStreams(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	h := newHost(ctx, cancel)
	if _, err := h.open(signal.ICE{Policy: "relay"}, nil, nil); err == nil {
		t.Fatal("missing relay")
	}
	s, err := h.open(signal.ICE{Policy: "auto"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	m := s.(*media)
	if err = m.Quality(30, 2000); err != nil {
		t.Fatal(err)
	}
	event := <-h.events
	if uint64(event.stream) != m.id || event.first != 30 || event.second != 2000 || lookup(event.stream) != m {
		t.Fatal("command mismatch")
	}
	m.Close()
	if lookup(event.stream) != nil || bookActive(event.stream) != 0 {
		t.Fatal("stale stream")
	}
	for i := len(h.events); i < cap(h.events); i++ {
		if h.emit(1, 1, 1, 0, []byte{1}) != nil {
			t.Fatal("unexpected overflow")
		}
	}
	if h.emit(1, 1, 0, 0, nil) == nil || ctx.Err() == nil {
		t.Fatal("overflow did not cancel channel")
	}
}
