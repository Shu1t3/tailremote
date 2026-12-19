package main

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

type signalICE struct {
	domain, status string
	ports          string
	key            []byte
}

func loadSignalICE() (*signalICE, error) {
	return readSignalICE(os.Getenv("TAILREMOTE_TURN_DOMAIN"), os.Getenv("TAILREMOTE_TURN_STATUS"), "/keys/secret")
}

func readSignalICE(domain, status, path string) (*signalICE, error) {
	if domain == "" {
		return nil, nil
	}
	if status == "" || !validHost(domain) || !strings.Contains(domain, ".") || domain[len(domain)-1] < 'a' {
		return nil, errors.New("invalid TURN domain or missing health marker path")
	}
	key, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if _, err := hex.DecodeString(string(key)); err != nil || len(key) != 64 {
		return nil, errors.New("invalid TURN secret")
	}
	lo, hi := os.Getenv("TURN_MIN_PORT"), os.Getenv("TURN_MAX_PORT")
	if lo == "" && hi == "" {
		lo, hi = "49160", "49259"
	}
	a, _ := strconv.Atoi(lo)
	b, _ := strconv.Atoi(hi)
	if a < 1024 || b > 65535 || b-a < 3 || b-a >= 1024 || strconv.Itoa(a) != lo || strconv.Itoa(b) != hi || (a <= 3478 && b >= 3478) {
		return nil, errors.New("invalid TURN allocation range")
	}
	return &signalICE{domain: domain, status: status, key: key, ports: lo + "-" + hi}, nil
}

func (i *signalICE) available() bool {
	return i != nil && relayStatus(i.status, time.Now().Unix()) == "ready"
}

type signalICEServer struct {
	URL        string `json:"url"`
	Username   string `json:"username,omitempty"`
	Credential string `json:"credential,omitempty"`
	ExpiresAt  int64  `json:"expiresAt,omitempty"`
}

// Issue a separate coturn REST identity for each participant and renewal.
func (i *signalICE) payload(relayOnly bool) (json.RawMessage, error) {
	return i.payloadUntil(relayOnly, time.Now().Unix()+120)
}

func (i *signalICE) payloadUntil(relayOnly bool, until int64) (json.RawMessage, error) {
	policy := "auto"
	servers := []signalICEServer{}
	if relayOnly {
		policy = "relay"
	}
	if i.available() {
		if !relayOnly {
			servers = append(servers, signalICEServer{URL: "stun:" + i.domain + ":3478"})
		}
		expires := min(until, time.Now().Unix()+120)
		username := fmt.Sprintf("%d:%s", expires, rand.Text())
		// coturn expects HMAC-SHA1 with the literal hex text of static-auth-secret.
		mac := hmac.New(sha1.New, i.key)
		mac.Write([]byte(username))
		password := base64.StdEncoding.EncodeToString(mac.Sum(nil))
		for _, url := range []string{
			"turn:" + i.domain + ":3478?transport=udp",
			"turn:" + i.domain + ":3478?transport=tcp",
			"turns:" + i.domain + ":5349?transport=tcp",
		} {
			servers = append(servers, signalICEServer{url, username, password, expires})
		}
	} else if relayOnly {
		return nil, problem(503, "relay_unavailable")
	}
	return json.Marshal(map[string]any{"policy": policy, "servers": servers})
}
