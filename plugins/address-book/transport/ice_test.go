package transport

import (
	"net"
	"strings"
	"testing"
	"time"
)

func TestServerPolicy(t *testing.T) {
	for _, policy := range []string{"auto", "relay"} {
		cfg := Config{Policy: policy, TURNHost: "turn.lab.test", TURNMinPort: 49160, TURNMaxPort: 49179}
		if _, err := cfg.urls(); (err == nil) != (policy == "auto") {
			t.Fatal("missing relay")
		}
		server := Server{URL: "turns:turn.lab.test:5349?transport=tcp", Username: "test", Credential: "example", ExpiresAt: time.Now().Unix() + 120}
		cfg.Servers = []Server{server}
		if _, err := cfg.urls(); err != nil {
			t.Fatal(err)
		}
		for _, url := range []string{"turn:other.lab.test:3478?transport=udp", "turns:turn.lab.test:5349?transport=udp", "http://turn.lab.test/", "turn:turn.lab.test:3478?transport=tcp#x"} {
			cfg.Servers[0].URL = url
			if _, err := cfg.urls(); err == nil {
				t.Fatal("unexpected URL accepted")
			}
		}
		cfg.Servers[0] = server
		cfg.Servers[0].ExpiresAt = time.Now().Unix()
		if _, err := cfg.urls(); err == nil {
			t.Fatal("expired credentials accepted")
		}
	}
}

func TestRemoteCandidate(t *testing.T) {
	e := endpoint{cfg: Config{Policy: "relay", TURNMinPort: 49160, TURNMaxPort: 49179}, relayIPs: []net.IP{net.ParseIP("10.77.72.12")}}
	good := "1 1 udp 100 10.77.72.12 49160 typ relay raddr 0.0.0.0 rport 0"
	if _, err := e.candidate(good); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"1 1 udp 100 10.77.72.12 49160 typ host", strings.Replace(good, "49160", "49159", 1), strings.Replace(good, "10.77.72.12", "10.77.72.13", 1), strings.Replace(good, "udp", "tcp", 1)} {
		if _, err := e.candidate(bad); err == nil {
			t.Fatal("invalid relay accepted")
		}
	}
	e.cfg.Policy = "auto"
	if _, err := e.candidate("1 1 udp 100 host.local 50123 typ host"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.candidate("1 1 udp 100 127.0.0.1 5555 typ host"); err == nil {
		t.Fatal("loopback accepted")
	}
}

func TestReplaceICE(t *testing.T) {
	sdp := "v=0\r\na=ice-lite\r\na=fingerprint:sha-256 AA:BB\r\na=ice-ufrag:old\r\na=ice-pwd:old\r\na=candidate:old\r\na=end-of-candidates\r\na=ice-ufrag:old\r\na=ice-pwd:old\r\n"
	got := replaceICE(sdp, "user", "pwd", []string{"a=candidate:new"})
	if strings.Contains(got, "old") || strings.Contains(got, "ice-lite") || strings.Count(got, "a=candidate:new") != 1 || strings.Count(got, "a=end-of-candidates") != 1 || !strings.Contains(got, "a=fingerprint:sha-256 AA:BB\r\n") || strings.Count(got, "a=ice-ufrag:user") != 2 {
		t.Fatal(got)
	}
}

func TestInputFormats(t *testing.T) {
	for _, b := range [][]byte{{1, 0, 1, 2, 3, 4, 1, 0, 0, 0}, {2, 0, 0, 1, 2, 3, 4, 1, 0, 0, 0}, {4, 0, 3, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}, {5, 0, 0, 4, 'K', 'e', 'y', 'A'}} {
		if !validInput(b) || validInput(b[:len(b)-1]) {
			t.Fatal("binary framing")
		}
	}
	for _, b := range [][]byte{nil, []byte(`{"type":"sas"}`), {99, 1}, {5, 0, 0, 1, 0}, {4, 0, 3, 0, 0, 0, 0, 0, 0, 192, 127, 0, 0, 0, 0}} {
		if validInput(b) {
			t.Fatal("invalid input")
		}
	}
}
