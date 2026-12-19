package main

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestSwitchOnlyTransport(t *testing.T) {
	sample := strings.Join([]string{
		"v=0", "a=group:BUNDLE 0 1", "m=video 31337 UDP/TLS/RTP/SAVPF 96",
		"c=IN IP4 192.0.2.1", "a=mid:0", "a=ice-ufrag:old", "a=ice-pwd:secret",
		"a=fingerprint:sha-256 AB:CD", "a=rtpmap:96 H264/90000",
		"a=candidate:old 1 udp 5 192.0.2.1 31337 typ host", "a=end-of-candidates",
		"m=application 9 UDP/DTLS/SCTP webrtc-datachannel", "a=mid:1", "a=ice-ufrag:old", "a=ice-pwd:secret",
		"a=sctp-port:5000", "a=setup:actpass", "",
	}, "\r\n")
	e := endpoint{ufrag: "fresh", pwd: "new-password", candidates: []string{"new 1 udp 9 127.0.0.1 9999 typ host"}}
	got := e.replaceICE(sample)
	for _, old := range []string{"old", "secret", "192.0.2.1", "31337"} {
		if strings.Contains(got, old) {
			t.Errorf("original ICE value %q leaked", old)
		}
	}
	for _, part := range []string{"a=group:BUNDLE 0 1", "a=fingerprint:sha-256 AB:CD", "a=rtpmap:96 H264/90000", "a=sctp-port:5000", "a=setup:actpass", "a=candidate:new", "a=end-of-candidates"} {
		if strings.Count(got, part) != 1 {
			t.Errorf("incorrect count of %q", part)
		}
	}
	if strings.Count(got, "a=ice-ufrag:fresh") != 2 || strings.Count(got, "a=ice-pwd:new-password") != 2 {
		t.Fatal("BUNDLE credentials")
	}
	if _, _, err := e.remote("a=ice-pwd:test"); err == nil {
		t.Fatal("accepted incomplete credentials")
	}
	if _, _, err := e.remote("a=ice-ufrag:user\na=ice-pwd:test\na=ice-ufrag:other"); err == nil {
		t.Fatal("accepted inconsistent credentials")
	}
}

func TestLocalPairAndClose(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	a, err := gather(ctx, "local")
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := gather(ctx, "local")
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	const base = "a=ice-ufrag:old\r\na=ice-pwd:pass\r\n"
	for _, c := range a.candidates {
		if !strings.Contains(c, " 127.0.0.1 ") {
			t.Fatal("non-loopback candidate")
		}
	}
	if _, _, err = a.remote(b.replaceICE(base)); err != nil {
		t.Fatal(err)
	}
	if _, _, err = b.remote(a.replaceICE(base)); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		c, err := b.Accept(ctx, a.ufrag, a.pwd)
		if err == nil {
			_, err = c.Write([]byte("test datagram"))
		}
		done <- err
	}()
	c, err := a.Dial(ctx, b.ufrag, b.pwd)
	if err != nil {
		t.Fatal(err)
	}
	if err = <-done; err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 1024)
	if err = c.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	n, err := c.Read(buf)
	if err != nil || string(buf[:n]) != "test datagram" {
		t.Fatalf("datagram %d %v", n, err)
	}
}

func TestRejectUnexpectedPaths(t *testing.T) {
	for _, test := range []struct{ peer, candidate string }{
		{turnIP, "10.77.70.12 50001 typ host"},
		{turnIP, "10.77.70.12 3478 typ relay"},
		{turnIP, "10.77.70.11 50001 typ relay"},
		{viewerIP, "10.77.70.11 50001 typ relay"},
		{viewerIP, "127.0.0.1 9999 typ host"},
	} {
		e := endpoint{peer: test.peer}
		if _, _, err := e.remote("a=ice-ufrag:user\r\na=ice-pwd:pass\r\na=candidate:1 1 udp 100 " + test.candidate + "\r\n"); err == nil {
			t.Errorf("accepted %s for %s", test.candidate, test.peer)
		}
	}
}
