package main

import (
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSignalICEConfig(t *testing.T) {
	t.Setenv("TAILREMOTE_TURN_DOMAIN", "")
	t.Setenv("TAILREMOTE_TURN_STATUS", "")
	if ice, err := loadSignalICE(); ice != nil || err != nil {
		t.Fatal("standalone mode must not require a key")
	}
	path := filepath.Join(t.TempDir(), "secret")
	const domain = "turn.lab.test"
	for _, key := range []string{"", strings.Repeat("x", 64), strings.Repeat("a", 62)} {
		if key != "" {
			if err := os.WriteFile(path, []byte(key), 0600); err != nil {
				t.Fatal(err)
			}
		}

		if _, err := readSignalICE(domain, "status", path); err == nil || key != "" && strings.Contains(err.Error(), key) {
			t.Fatal("missing or corrupted key accepted or disclosed")
		}
	}
	if err := os.WriteFile(path, []byte(strings.Repeat("0", 64)), 0600); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{"localhost", "turn.example.org:123", "user@turn.lab.test", "turn.lab.test?transport=tcp"} {
		if _, err := readSignalICE(invalid, "status", path); err == nil {
			t.Fatal("invalid domain accepted")
		}
	}
	if _, err := readSignalICE(domain, "", path); err == nil {
		t.Fatal("missing health marker path accepted")
	}
}

func TestSignalAllocationRange(t *testing.T) {
	path := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(path, []byte(strings.Repeat("12", 32)), 0600); err != nil {
		t.Fatal(err)
	}
	for _, pair := range [][2]string{{"49160", "49163"}, {"49161", "49160"}, {"3477", "3480"}, {"49161", "65536"}, {"049160", "49179"}} {
		t.Setenv("TURN_MIN_PORT", pair[0])
		t.Setenv("TURN_MAX_PORT", pair[1])
		ice, err := readSignalICE("turn.lab.test", "status", path)
		if (err == nil) != (pair[0] == "49160") || (err == nil && ice.ports != "49160-49163") {
			t.Fatalf("range %v", pair)
		}
	}
}

func TestSignalICECredentials(t *testing.T) {
	dir := t.TempDir()
	path, status := filepath.Join(dir, "secret"), filepath.Join(dir, "ready")
	key := strings.Repeat("a1", 32)
	if err := os.WriteFile(path, []byte(key), 0600); err != nil {
		t.Fatal(err)
	}
	ice, err := readSignalICE("turn.lab.test", status, path)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix()
	if err := os.WriteFile(status, fmt.Appendf(nil, "%d", now), 0600); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, policy := range []string{"auto", "relay", "auto"} {
		raw, err := ice.payload(policy == "relay")
		if err != nil || strings.Contains(string(raw), key) {
			t.Fatal("credential issuance failed or key exposed")
		}
		var payload struct {
			Policy  string
			Servers []signalICEServer
		}
		if err := json.Unmarshal(raw, &payload); err != nil || payload.Policy != policy {
			t.Fatal("invalid ICE payload")
		}
		servers := payload.Servers
		if policy == "auto" {
			if len(servers) != 4 || servers[0] != (signalICEServer{URL: "stun:turn.lab.test:3478"}) {
				t.Fatal("expected STUN without credentials")
			}
			servers = servers[1:]
		}
		if len(servers) != 3 {
			t.Fatal("unexpected TURN list")
		}
		user, expires := servers[0].Username, servers[0].ExpiresAt
		if seen[user] || expires < now+120 || expires > time.Now().Unix()+120 || !strings.HasPrefix(user, fmt.Sprintf("%d:", expires)) {
			t.Fatal("duplicate or expired TURN identity")
		}
		seen[user] = true
		mac := hmac.New(sha1.New, []byte(key))
		mac.Write([]byte(user))
		password := base64.StdEncoding.EncodeToString(mac.Sum(nil))
		for j, url := range []string{"turn:turn.lab.test:3478?transport=udp", "turn:turn.lab.test:3478?transport=tcp", "turns:turn.lab.test:5349?transport=tcp"} {
			if servers[j] != (signalICEServer{url, user, password, expires}) {
				t.Fatal("unexpected TURN URL or invalid REST credentials")
			}
		}
	}
	if err := os.WriteFile(status, fmt.Appendf(nil, "%d", now-90), 0600); err != nil {
		t.Fatal(err)
	}
	for _, unavailable := range []*signalICE{nil, ice} {
		if raw, err := unavailable.payload(false); err != nil || string(raw) != `{"policy":"auto","servers":[]}` {
			t.Fatal("expected direct only")
		}
		if raw, err := unavailable.payload(true); err != problem(503, "relay_unavailable") || raw != nil {
			t.Fatal("relay policy must fail closed")
		}
	}
}
