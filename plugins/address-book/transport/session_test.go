//go:build tailrtc

package transport

import (
	"sync"
	"testing"
)

func TestSessionWithoutCapture(t *testing.T) {
	s, err := New(Config{Policy: "auto"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	assertInactive := func() {
		t.Helper()
		if _, err := s.SendH264([]byte{1}, 90, true); err == nil {
			t.Fatal("video accepted without DTLS")
		}
		if err := s.SendOpus([]byte{1}, 48); err == nil {
			t.Fatal("audio accepted without DTLS")
		}
	}
	assertInactive()
	var wg sync.WaitGroup
	wg.Go(s.Close)
	wg.Go(s.Close)
	wg.Wait()
	select {
	case <-s.Done():
	default:
		t.Fatal("shutdown not signaled")
	}
	select {
	case <-s.Connected():
		t.Fatal("closed session reported ready")
	default:
	}
	assertInactive()
	if _, err := s.Answer("v=0\r\n"); err == nil {
		t.Fatal("closed session accepted an offer")
	}
}
