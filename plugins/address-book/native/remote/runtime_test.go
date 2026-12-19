package remote

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Shu1t3/tailremote/plugins/address-book/transport/signal"
	"github.com/pion/ice/v4"
)

func testStream(t *testing.T) (*Host, *stream) {
	t.Helper()
	h := newHost("123456789012")
	t.Cleanup(h.cancel)
	m, err := h.open(signal.ICE{Policy: "auto"}, func() {}, func() {})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	return h, m.(*stream)
}

func TestGrant(t *testing.T) {
	h, s := testStream(t)
	key := []byte{5, 0, 0, 4, 'K', 'e', 'y', 'A'}
	handle := func(op int, b []byte) int { return h.Handle(s.id, op, b, 0, 0) }
	if _, err := h.open(signal.ICE{}, nil, nil); err == nil {
		t.Fatal("second stream admitted")
	}
	if handle(Input, key) != -1 || handle(Started, nil) != 1 || handle(Input, key) != 1 ||
		handle(Input, []byte(`{"command":"shutdown"}`)) != -1 || handle(Send, make([]byte, 2049)) != -1 {
		t.Fatal("input or packet gate")
	}
	if h.Handle(s.id, Stats, nil, 32, 4000) != 1 {
		t.Fatal("stats")
	}
	if fps, b := s.Stats(); fps != 32 || b != 4000 {
		t.Fatal(fps, b)
	}
	for range cap(h.events) {
		if err := s.Audio(false); err != nil {
			t.Fatal(err)
		}
	}
	if s.Display("1") == nil || h.Active(s.id) || handle(Send, key) != -1 {
		t.Fatal("overflow did not close grant")
	}
	s.Close()
	m, err := h.open(signal.ICE{}, func() {}, func() {})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	if handle(Started, nil) != -1 || handle(Input, key) != -1 || h.Active(s.id) {
		t.Fatal("stale handle")
	}
}

func TestNativeICE(t *testing.T) {
	h, s := testStream(t)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	agent, err := ice.NewAgentWithOptions(ice.WithNetworkTypes([]ice.NetworkType{ice.NetworkTypeUDP4}), ice.WithCandidateTypes([]ice.CandidateType{ice.CandidateTypeHost}), ice.WithMulticastDNSMode(ice.MulticastDNSModeDisabled))
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close()
	gathered := make(chan struct{})
	if agent.OnCandidate(func(c ice.Candidate) {
		if c == nil {
			close(gathered)
		}
	}) != nil || agent.GatherCandidates() != nil {
		t.Fatal("gather")
	}
	select {
	case <-gathered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	candidates, err := agent.GetLocalCandidates()
	if err != nil {
		t.Fatal(err)
	}
	if len(candidates) == 0 {
		t.Skip("no local IPv4 interface")
	}
	u, p, err := agent.GetLocalUserCredentials()
	if err != nil {
		t.Fatal(err)
	}
	offer := "v=0\r\na=ice-ufrag:" + u + "\r\na=ice-pwd:" + p + "\r\n"
	if _, err = s.Answer(offer); err == nil {
		t.Fatal("accepted missing candidates")
	}
	for _, c := range candidates {
		offer += "a=candidate:" + c.Marshal() + "\r\n"
	}
	answer := make(chan string, 1)
	go func() { a, _ := s.Answer(offer); answer <- a }()
	next := func(kind int) Event {
		t.Helper()
		select {
		case e := <-h.events:
			if e.ID != s.id || e.Kind != kind {
				t.Fatal("unexpected event", e.Kind)
			}
			return e
		case <-ctx.Done():
			t.Fatal(ctx.Err())
			return Event{}
		}
	}
	raw := "v=0\r\na=ice-ufrag:temp\r\na=ice-pwd:temp\r\n"
	if string(next(Offer).Data) != offer || h.Handle(s.id, Answer, []byte(raw), 0, 0) != 1 {
		t.Fatal("offer")
	}
	var result string
	select {
	case result = <-answer:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	for _, line := range strings.Split(result, "\r\n") {
		if v, ok := strings.CutPrefix(line, "a=ice-ufrag:"); ok {
			u = v
		}
		if v, ok := strings.CutPrefix(line, "a=ice-pwd:"); ok {
			p = v
		}
		if v, ok := strings.CutPrefix(line, "a=candidate:"); ok {
			c, err := ice.UnmarshalCandidate(v)
			if err != nil || agent.AddRemoteCandidate(c) != nil {
				t.Fatal("invalid answer")
			}
		}
	}
	conn, err := agent.Dial(ctx, u, p)
	if err != nil {
		t.Fatal(err)
	}
	next(Ready)
	if _, err = conn.Write([]byte("viewer")); err != nil || string(next(Datagram).Data) != "viewer" {
		t.Fatal("receive", err)
	}
	if h.Handle(s.id, Send, []byte("host"), 0, 0) != 4 {
		t.Fatal("send")
	}
	buf := make([]byte, 128)
	conn.SetReadDeadline(time.Now().Add(time.Second))
	n, err := conn.Read(buf)
	if err != nil || string(buf[:n]) != "host" {
		t.Fatal("delivery", err)
	}
	s.Close()
	next(End)
	if h.Active(s.id) {
		t.Fatal("grant still active")
	}
}
