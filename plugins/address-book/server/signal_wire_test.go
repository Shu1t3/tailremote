package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSignalWireRoundTrip(t *testing.T) {
	for _, test := range []struct{ session, kinds, payload string }{
		{"", "challenge", `{"nonce":"abcdefghijklmnop0123456789ABCDEF"}`},
		{"", "proof", `{"deviceId":"dev_1","signature":"` + strings.Repeat("A", 86) + `=="}`},
		{"", "heartbeat", `{"control":true,"commands":["status","start","end"]}`},
		{"", "authenticated probe probe_ok", ""},
		{"s", "bind", `{"ticket":"abcdefghijklmnop0123456789ABCDEF"}`},
		{"s", "ice", `{"policy":"relay","servers":[{"url":"turns:turn.example.org:5349?transport=tcp","username":"demo","credential":"example","expiresAt":1800000060}]}`},
		{"s", "ice", `{"policy":"auto","servers":[{"url":"stun:example.org"}]}`},
		{"s", "offer answer", `{"sdp":"v=0\r\n"}`},
		{"s", "candidate", `{"mid":"0","candidate":"candidate:1 1 udp 100 192.0.2.1 50000 typ relay"}`},
		{"s", "quality", `{"fps":30,"kbps":8000}`},
		{"s", "audio", `{"enabled":false}`},
		{"s", "display", `{"displayId":"main"}`},
		{"s", "status_result", `{"displays":["main"],"audio":true}`},
		{"s", "stats_result", `{"fps":29.5,"kbps":0}`},
		{"s", "error", `{"code":"session_mismatch"}`},
		{"", "error", `{"code":"unauthorized"}`},
		{"s", "grant accepted renew renewed started status stats start end_candidates ack end", ""},
	} {
		for _, kind := range strings.Fields(test.kinds) {
			m := signalMessage{Version: 1, Type: kind, RequestID: "r", SessionID: test.session, Generation: "gen", ExpiresAt: 1800000000}
			if test.payload != "" {
				m.Payload = json.RawMessage(test.payload)
			}
			raw, err := json.Marshal(m)
			if err != nil {
				t.Fatal(err)
			}
			decoded, err := decodeSignal(raw)
			if err != nil || decoded.Type != kind || decoded.SessionID != m.SessionID {
				t.Errorf("%s: %v", raw, err)
			}
		}
	}
}

func TestSignalWireInvalid(t *testing.T) {
	const base = `{"version":1,"type":"audio","generation":"g","sessionId":"s","requestId":"r","expiresAt":1,"payload":{"enabled":true}}`
	for _, pair := range [][2]string{
		{`"version":1`, `"version":2`},
		{`"type":`, `"type":"audio","type":`},
		{`"generation"`, `"Generation"`},
		{`"requestId":"r"`, `"requestId":""`},
		{`"sessionId":"s"`, `"sessionId":null`},
		{`"sessionId":"s"`, `"sessionId":""`},
		{`"expiresAt":1`, `"expiresAt":9007199254740992`},
		{`"expiresAt":1`, `"expiresAt":1.5`},
		{`"enabled":true`, `"enabled":true,"en\u0061bled":false`},
		{`"enabled":true`, `"enabled":null`},
		{`"enabled":true`, `"enabled":true,"pin":0`},
		{`"enabled":true`, `"enabled":true` + string([]byte{0xff})},
		{"audio", "http"},
		{"audio", "probe"},
		{"}}", "}}{}"},
		{"}}", "}}" + strings.Repeat(" ", 65536)},
	} {
		if _, err := decodeSignal([]byte(strings.Replace(base, pair[0], pair[1], 1))); err == nil {
			t.Errorf("accepted %.80q", pair[1])
		}
	}
	for _, test := range []struct{ kind, payload string }{
		{"heartbeat", `{"control":false,"commands":["status","status"]}`},
		{"heartbeat", `{"control":true,"commands":["exec"]}`},
		{"heartbeat", `{"control":true,"commands":null}`},
		{"status_result", `{"displays":["d","d"],"audio":false}`},
		{"error", `{"code":"unknown"}`},
		{"quality", `{"fps":0,"kbps":1}`},
		{"stats_result", `{"fps":0.2,"kbps":100001}`},
		{"ice", `{"policy":"relay","servers":[] }`},
		{"ice", `{"policy":"relay","servers":[{"url":"stun:x"}]}`},
		{"ice", `{"policy":"auto","servers":[{"url":"turn:x"}]}`},
		{"ice", `{"policy":"auto","servers":[{"url":"stun:x","url":"stun:y"}]}`},
		{"ice", `{"policy":"auto","servers":[{"url":"stun:x","username":"user"}]}`},
	} {
		raw := strings.Replace(strings.Replace(base, "audio", test.kind, 1), `{"enabled":true}`, test.payload, 1)
		if test.kind == "heartbeat" {
			raw = strings.Replace(raw, `"s"`, "null", 1)
		}
		if _, err := decodeSignal([]byte(raw)); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
}

func TestSignalWireMedia(t *testing.T) {
	const prefix = "candidate:1 1 udp 100 "
	const direct = prefix + "192.0.2.1 50000 typ host"
	const relay = prefix + "192.0.2.1 50000 typ relay"
	for _, tc := range []struct {
		value       string
		auto, relay bool
	}{
		{direct, true, false},
		{prefix + "abcdef.local 50000 typ host", true, false},
		{prefix + "2001:db8::1 50000 typ srflx", true, false},
		{relay, true, true},
		{relay + " raddr 0.0.0.0 rport 0", true, true},
		{relay + " raddr 192.0.2.2 rport 443", true, false},
		{relay + " typ host", false, false},
		{strings.Replace(relay, "udp", "tcp", 1), false, false},
		{prefix + "127.0.0.1 80 typ relay", false, false},
		{prefix + "192.0.2.1 65536 typ host", false, false},
		{prefix + "example.org 443 typ relay", false, false},
		{relay + "\x00", false, false},
		{relay + "\na=" + direct, false, false},
	} {
		for _, kind := range []string{"candidate", "offer", "answer"} {
			p := map[string]string{"candidate": tc.value, "mid": "0"}
			if kind != "candidate" {
				p = map[string]string{"sdp": "v=0\r\na=" + tc.value + "\r\n"}
			}
			raw, _ := json.Marshal(p)
			m := signalMessage{Type: kind, Payload: raw}
			for only, want := range map[bool]bool{false: tc.auto, true: tc.relay} {
				if got := validateSignalMedia(m, only) == nil; got != want {
					t.Errorf("%s %q relay=%v got %v", kind, tc.value, only, got)
				}
			}
		}
	}
	for _, sdp := range []string{"a=Candidate:" + direct, "a= " + direct, "a=remote-candidates:1 192.0.2.1 50000", strings.Repeat("a="+relay+"\r\n", 128) + "a=" + relay} {
		raw, _ := json.Marshal(map[string]string{"sdp": "v=0\r\n" + sdp + "\r\n"})
		if validateSignalMedia(signalMessage{Type: "answer", Payload: raw}, true) == nil {
			t.Errorf("accepted %.80s", sdp)
		}
	}
}
