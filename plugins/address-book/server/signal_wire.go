package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

type signalMessage struct {
	Version    int             `json:"version"`
	Type       string          `json:"type"`
	RequestID  string          `json:"requestId"`
	SessionID  string          `json:"sessionId"`
	Generation string          `json:"generation"`
	ExpiresAt  int64           `json:"expiresAt"`
	Payload    json.RawMessage `json:"payload"`
}

func (m signalMessage) MarshalJSON() ([]byte, error) {
	type wire signalMessage
	var session *string
	if m.SessionID != "" {
		session = &m.SessionID
	}
	if m.Payload == nil {
		m.Payload = json.RawMessage("{}")
	}
	return json.Marshal(struct {
		wire
		Session *string `json:"sessionId"`
	}{wire(m), session})
}

var (
	errInvalidSignal = errors.New("invalid_message")
	signalID         = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
	signalToken      = regexp.MustCompile(`^[A-Za-z0-9_-]{32,128}$`)
	signalSignature  = regexp.MustCompile(`^[A-Za-z0-9+/]{86}==$`)
	signalURL        = regexp.MustCompile(`^(stun|turn|turns):[A-Za-z0-9.\[\]:-]+(\?transport=(udp|tcp))?$`)
	signalMDNS       = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,61}[A-Za-z0-9]\.local$`)
	signalFoundation = regexp.MustCompile(`^candidate:[A-Za-z0-9+/]{1,32}$`)
)

func signalCommands() []string {
	return []string{"status", "start", "offer", "answer", "candidate", "end_candidates", "quality", "audio", "display", "stats", "end"}
}

// Token decoding preserves duplicate keys (including escaped spellings), which
// decoding straight into a struct would merge or match case-insensitively.
func signalValue(d *json.Decoder, depth int) (any, error) {
	if depth > 4 {
		return nil, errInvalidSignal
	}
	token, err := d.Token()
	if err != nil {
		return nil, errInvalidSignal
	}
	switch token {
	case json.Delim('{'):
		obj := map[string]any{}
		for d.More() {
			key, err := d.Token()
			k, ok := key.(string)
			if err != nil || !ok || len(obj) >= 7 {
				return nil, errInvalidSignal
			}
			if _, exists := obj[k]; exists {
				return nil, errInvalidSignal
			}
			obj[k], err = signalValue(d, depth+1)
			if err != nil {
				return nil, err
			}
		}
		_, err = d.Token()
		return obj, err
	case json.Delim('['):
		arr := []any{}
		for d.More() {
			if len(arr) >= 64 {
				return nil, errInvalidSignal
			}
			v, err := signalValue(d, depth+1)
			if err != nil {
				return nil, err
			}
			arr = append(arr, v)
		}
		_, err = d.Token()
		return arr, err
	default:
		return token, nil
	}
}

func decodeSignal(raw []byte) (signalMessage, error) {
	var zero signalMessage
	if len(raw) > 64<<10 || !utf8.Valid(raw) {
		return zero, errInvalidSignal
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	value, err := signalValue(d, 0)
	obj, ok := value.(map[string]any)
	if err != nil || !ok || len(obj) != 7 {
		return zero, errInvalidSignal
	}
	if _, err = d.Token(); err != io.EOF {
		return zero, errInvalidSignal
	}
	version, ok := obj["version"].(json.Number)
	if !ok {
		return zero, errInvalidSignal
	}
	if version != "1" {
		return zero, errors.New("unsupported_version")
	}
	session, present := obj["sessionId"]
	payload, ok := obj["payload"].(map[string]any)
	if !present || (session != nil && !signalID.MatchString(signalString(session))) ||
		!signalID.MatchString(signalString(obj["requestId"])) || !signalID.MatchString(signalString(obj["generation"])) ||
		!signalInteger(obj["expiresAt"], 1, 9007199254740991) || !ok ||
		!validSignalPayload(signalString(obj["type"]), session != nil, payload) {
		return zero, errInvalidSignal
	}
	var m signalMessage
	if json.Unmarshal(raw, &m) != nil {
		return zero, errInvalidSignal
	}
	return m, nil
}

func signalString(v any) string { s, _ := v.(string); return s }
func signalInteger(v any, min, max int64) bool {
	n, ok := v.(json.Number)
	i, err := n.Int64()
	return ok && err == nil && i >= min && i <= max
}
func signalList(v any, allowed []string) bool {
	items, ok := v.([]any)
	seen := map[string]bool{}
	for _, item := range items {
		s := signalString(item)
		if !signalID.MatchString(s) || seen[s] || (allowed != nil && !slices.Contains(allowed, s)) {
			return false
		}
		seen[s] = true
	}
	return ok
}

func validSignalPayload(kind string, session bool, p map[string]any) bool {
	if kind == "error" {
		return len(p) == 1 && slices.Contains([]string{"unsupported_version", "invalid_message", "unauthorized", "replayed", "expired", "stale_generation", "session_mismatch", "device_revoked", "host_offline", "control_disabled", "unsupported_command", "invalid_state", "rate_limited", "overloaded", "relay_unavailable"}, signalString(p["code"]))
	}
	if !session {
		switch kind {
		case "challenge":
			return len(p) == 1 && signalToken.MatchString(signalString(p["nonce"]))
		case "proof":
			return len(p) == 2 && signalID.MatchString(signalString(p["deviceId"])) && signalSignature.MatchString(signalString(p["signature"]))
		case "heartbeat":
			_, ok := p["control"].(bool)
			return len(p) == 2 && ok && signalList(p["commands"], signalCommands())
		case "authenticated", "probe", "probe_ok":
			return len(p) == 0
		}
		return false
	}
	switch kind {
	case "bind":
		return len(p) == 1 && signalToken.MatchString(signalString(p["ticket"]))
	case "ice":
		return validSignalICE(p)
	case "offer", "answer":
		s := signalString(p["sdp"])
		return len(p) == 1 && strings.HasPrefix(s, "v=0\r\n") && utf8.RuneCountInString(s) <= 49152
	case "candidate":
		c := signalString(p["candidate"])
		return len(p) == 2 && signalID.MatchString(signalString(p["mid"])) && strings.HasPrefix(c, "candidate:") && len(c) > len("candidate:") && !strings.ContainsAny(c, "\r\n") && utf8.RuneCountInString(c) <= 2048
	case "quality":
		return len(p) == 2 && signalInteger(p["fps"], 1, 120) && signalInteger(p["kbps"], 1, 100000)
	case "audio":
		_, ok := p["enabled"].(bool)
		return len(p) == 1 && ok
	case "display":
		return len(p) == 1 && signalID.MatchString(signalString(p["displayId"]))
	case "status_result":
		_, ok := p["audio"].(bool)
		return len(p) == 2 && ok && signalList(p["displays"], nil)
	case "stats_result":
		n, ok := p["fps"].(json.Number)
		fps, err := n.Float64()
		return len(p) == 2 && ok && err == nil && fps >= 0 && fps <= 120 && signalInteger(p["kbps"], 0, 100000)
	case "grant", "accepted", "renew", "renewed", "started", "status", "stats", "start", "end_candidates", "ack", "end":
		return len(p) == 0
	}
	return false
}

func validSignalICE(p map[string]any) bool {
	policy := signalString(p["policy"])
	servers, ok := p["servers"].([]any)
	if len(p) != 2 || !ok || len(servers) > 8 || (policy != "relay" && policy != "auto") || (policy == "relay" && len(servers) == 0) {
		return false
	}
	for _, item := range servers {
		s, _ := item.(map[string]any)
		url := signalString(s["url"])
		if len(url) > 512 || !signalURL.MatchString(url) {
			return false
		}
		if strings.HasPrefix(url, "stun:") {
			if policy == "relay" || len(s) != 1 {
				return false
			}
			continue
		}
		if len(s) != 4 || !signalInteger(s["expiresAt"], 1, 9007199254740991) {
			return false
		}
		for _, key := range []string{"username", "credential"} {
			n := utf8.RuneCountInString(signalString(s[key]))
			if n == 0 || n > 256 {
				return false
			}
		}
	}
	return true
}

func signalCandidateCount(m signalMessage) int {
	switch m.Type {
	case "candidate":
		return 1
	case "offer", "answer":
		var p struct{ SDP string }
		json.Unmarshal(m.Payload, &p)
		return strings.Count(p.SDP, "\r\na=candidate:")
	}
	return 0
}

func signalPrintable(s string) bool {
	for _, r := range s {
		if r < 32 || r > 126 {
			return false
		}
	}
	return true
}

// Both trickle and embedded candidates must pass the same checks. Full SDP
// negotiation, including media capabilities, belongs to the WebRTC endpoints.
func validateSignalMedia(m signalMessage, relayOnly bool) error {
	var p struct{ SDP, Candidate string }
	if json.Unmarshal(m.Payload, &p) != nil {
		return errInvalidSignal
	}
	switch m.Type {
	case "candidate":
		if !validSignalCandidate(p.Candidate, relayOnly) {
			return errInvalidSignal
		}
	case "offer", "answer":
		if !strings.HasPrefix(p.SDP, "v=0\r\n") || !strings.HasSuffix(p.SDP, "\r\n") || len(p.SDP) > 49152 {
			return errInvalidSignal
		}
		count := 0
		for _, line := range strings.Split(strings.TrimSuffix(p.SDP, "\r\n"), "\r\n") {
			if len(line) < 2 || line[0] < 'a' || line[0] > 'z' || line[1] != '=' || !signalPrintable(line) {
				return errInvalidSignal
			}
			if !strings.HasPrefix(line, "a=") {
				continue
			}
			attr := line[2:]
			if strings.TrimSpace(attr) != attr {
				return errInvalidSignal
			}
			name, _, _ := strings.Cut(attr, ":")
			if strings.Contains(name, " ") || strings.EqualFold(name, "remote-candidates") {
				return errInvalidSignal
			}
			if strings.EqualFold(name, "candidate") {
				count++
				if count > 128 || !validSignalCandidate(attr, relayOnly) {
					return errInvalidSignal
				}
			}
		}
	default:
		return errInvalidSignal
	}
	return nil
}

func validSignalCandidate(c string, relayOnly bool) bool {
	if len(c) > 2048 || !signalPrintable(c) {
		return false
	}
	f := strings.Split(c, " ")
	if len(f) < 8 || len(f)%2 != 0 || !signalFoundation.MatchString(f[0]) || f[1] != "1" || !strings.EqualFold(f[2], "udp") || f[6] != "typ" {
		return false
	}
	priority, err := strconv.ParseUint(f[3], 10, 32)
	if err != nil || priority == 0 {
		return false
	}
	ip, err := netip.ParseAddr(f[4])
	if err != nil {
		if f[7] != "host" || !signalMDNS.MatchString(f[4]) {
			return false
		}
	} else if ip.Zone() != "" || !ip.Unmap().IsGlobalUnicast() {
		return false
	}
	port, err := strconv.ParseUint(f[5], 10, 16)
	if err != nil || port == 0 {
		return false
	}
	if !slices.Contains([]string{"host", "srflx", "prflx", "relay"}, f[7]) || (relayOnly && f[7] != "relay") {
		return false
	}
	seen := map[string]bool{"typ": true, "tcptype": true}
	for i := 8; i < len(f); i += 2 {
		k, v := strings.ToLower(f[i]), f[i+1]
		if seen[k] || k == "" || v == "" {
			return false
		}
		seen[k] = true
		switch k {
		case "raddr":
			addr, err := netip.ParseAddr(v)
			if err != nil || addr.Zone() != "" || (!addr.Unmap().IsUnspecified() && (relayOnly || !addr.Unmap().IsGlobalUnicast())) {
				return false
			}
		case "rport":
			n, err := strconv.ParseUint(v, 10, 16)
			if err != nil || (relayOnly && n != 0) {
				return false
			}
		}
	}
	return true
}
