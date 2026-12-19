// Package transport implements one controlled ICE agent per TailRTC session.
// Signaling, authorization and capture are responsibilities of the caller.
package transport

import (
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/logging"
	"github.com/pion/stun/v4"
)

type Server struct {
	URL        string `json:"url"`
	Username   string `json:"username"`
	Credential string `json:"credential"`
	ExpiresAt  int64  `json:"expiresAt"`
}

// Callbacks should enqueue work without blocking. Never call Close in a callback.
type Config struct {
	Policy                   string
	Servers                  []Server
	TURNHost                 string
	TURNMinPort, TURNMaxPort int
	OnStarted                func()
	OnInput                  func([]byte)
	OnClosed                 func()
	OnPair                   func(local, remote string)
	OnRelayProtocol          func(string)
	OnConnected              func()
	OnKeyframe               func()
}

type endpoint struct {
	*ice.Agent
	cfg      Config
	relayIPs []net.IP
}

func (cfg Config) urls() ([]*stun.URI, error) {
	if cfg.Policy != "auto" && cfg.Policy != "relay" || len(cfg.Servers) > 8 {
		return nil, errors.New("invalid ICE policy")
	}
	if len(cfg.Servers) == 0 {
		if cfg.Policy == "relay" {
			return nil, errors.New("missing TURN")
		}
		return nil, nil
	}
	if cfg.TURNHost == "" || cfg.TURNMinPort < 1 || cfg.TURNMaxPort > 65535 || cfg.TURNMinPort > cfg.TURNMaxPort {
		return nil, errors.New("missing TURN configuration")
	}
	var urls []*stun.URI
	for _, s := range cfg.Servers {
		uri, err := stun.ParseURI(s.URL)
		if err != nil || uri.Host != cfg.TURNHost {
			return nil, errors.New("untrusted ICE server")
		}
		switch s.URL {
		case "stun:" + cfg.TURNHost + ":3478":
			if cfg.Policy == "relay" || s.Username != "" || s.Credential != "" {
				return nil, errors.New("unexpected STUN")
			}
		case "turn:" + cfg.TURNHost + ":3478?transport=udp", "turn:" + cfg.TURNHost + ":3478?transport=tcp", "turns:" + cfg.TURNHost + ":5349?transport=tcp":
			if s.Username == "" || s.Credential == "" || s.ExpiresAt <= time.Now().Unix() {
				return nil, errors.New("missing or expired TURN credentials")
			}
			uri.Username, uri.Password = s.Username, s.Credential
		default:
			return nil, errors.New("unexpected ICE URL")
		}
		urls = append(urls, uri)
	}
	return urls, nil
}

func (e *endpoint) relayIP(ip net.IP) bool {
	for _, v := range e.relayIPs {
		if v.Equal(ip) {
			return true
		}
	}
	return false
}

func gather(ctx context.Context, cfg Config) (*endpoint, error) {
	urls, err := cfg.urls()
	if err != nil {
		return nil, err
	}
	e := &endpoint{cfg: cfg}
	if len(urls) > 0 {
		e.relayIPs, err = net.DefaultResolver.LookupIP(ctx, "ip4", cfg.TURNHost)
		if err != nil && cfg.Policy == "relay" {
			return nil, errors.New("TURN lookup failed")
		}
	}
	logger := logging.NewDefaultLoggerFactory()
	logger.Writer = io.Discard
	opts := []ice.AgentOption{
		ice.WithNetworkTypes([]ice.NetworkType{ice.NetworkTypeUDP4}),
		ice.WithSTUNGatherTimeout(5 * time.Second),
		ice.WithUrls(urls), ice.WithLoggerFactory(logger),
		ice.WithRemoteIPFilter(func(ip net.IP) bool { return ip.IsGlobalUnicast() && (cfg.Policy != "relay" || e.relayIP(ip)) }),
	}
	if cfg.Policy == "relay" {
		opts = append(opts, ice.WithCandidateTypes([]ice.CandidateType{ice.CandidateTypeRelay}), ice.WithMulticastDNSMode(ice.MulticastDNSModeDisabled))
	} else {
		opts = append(opts, ice.WithMulticastDNSMode(ice.MulticastDNSModeQueryOnly))
	}
	e.Agent, err = ice.NewAgentWithOptions(opts...)
	if err != nil {
		return nil, errors.New("ICE initialization failed")
	}
	complete := make(chan struct{})
	err = e.OnCandidate(func(c ice.Candidate) {
		if c == nil {
			close(complete)
		}
	})
	if err == nil {
		err = e.GatherCandidates()
	}
	if err != nil {
		e.Close()
		return nil, errors.New("ICE gathering failed")
	}
	select {
	case <-complete:
		return e, nil
	case <-time.After(5 * time.Second):
		// A black-holed UDP allocation may outlive a successful TLS allocation.
		// Advertise the gathered snapshot only. The session owns and cancels all
		// outstanding allocations on close.
		return e, nil
	case <-ctx.Done():
		e.Close()
		return nil, ctx.Err()
	}
}

func (e *endpoint) answer(sdp string) (string, error) {
	u, p, err := e.GetLocalUserCredentials()
	if err != nil {
		return "", err
	}
	candidates, err := e.GetLocalCandidates()
	if err != nil || len(candidates) == 0 || len(candidates) > 128 {
		return "", errors.New("invalid local candidate count")
	}
	lines := make([]string, 0, len(candidates))
	for _, c := range candidates {
		if e.cfg.Policy == "relay" && c.Type() != ice.CandidateTypeRelay {
			return "", errors.New("expected TURN candidate")
		}
		value := c.Marshal()
		if c.Type() == ice.CandidateTypeRelay {
			// Never expose an interface or TURN socket address in relay metadata.
			value, _, _ = strings.Cut(value, " raddr ")
			value += " raddr 0.0.0.0 rport 0"
		}
		lines = append(lines, "a=candidate:"+value)
	}
	return replaceICE(sdp, u, p, lines), nil
}

// Replace only the ICE parameters, preserving DTLS fingerprints and codecs.
func replaceICE(sdp, u, p string, candidates []string) string {
	var out []string
	for _, line := range strings.Split(sdp, "\r\n") {
		switch {
		case strings.HasPrefix(line, "a=candidate:"), line == "a=end-of-candidates", strings.HasPrefix(line, "a=ice-options:"), line == "a=ice-lite":
			continue
		case strings.HasPrefix(line, "a=ice-ufrag:"):
			line = "a=ice-ufrag:" + u
		case strings.HasPrefix(line, "a=ice-pwd:"):
			out = append(out, "a=ice-pwd:"+p)
			if len(candidates) > 0 {
				out = append(out, candidates...)
				out = append(out, "a=end-of-candidates")
				candidates = nil
			}
			continue
		}
		out = append(out, line)
	}
	return strings.Join(out, "\r\n")
}

func (e *endpoint) candidate(value string) (ice.Candidate, error) {
	c, err := ice.UnmarshalCandidate(value)
	if err != nil || c.Component() != 1 || c.NetworkType() != ice.NetworkTypeUDP4 || c.Port() < 1 || c.Port() > 65535 {
		return nil, errors.New("unsupported candidate")
	}
	if e.cfg.Policy == "auto" && c.Type() == ice.CandidateTypeHost && strings.HasSuffix(c.Address(), ".local") {
		// Pion applies RemoteIPFilter again after mDNS resolution.
		return c, nil
	}
	ip := net.ParseIP(c.Address())
	if !ip.IsGlobalUnicast() {
		return nil, errors.New("invalid candidate address")
	}
	if c.Type() == ice.CandidateTypeRelay {
		if !e.relayIP(ip) || c.Port() < e.cfg.TURNMinPort || c.Port() > e.cfg.TURNMaxPort {
			return nil, errors.New("untrusted TURN allocation")
		}
	} else if e.cfg.Policy == "relay" {
		return nil, errors.New("unexpected direct candidate")
	}
	return c, nil
}

func (e *endpoint) remote(sdp string) (string, string, error) {
	if len(sdp) > 49152 || !strings.HasPrefix(sdp, "v=0\r\n") || strings.ContainsRune(sdp, 0) {
		return "", "", errors.New("invalid SDP")
	}
	var u, p string
	accepted := 0
	for _, line := range strings.Split(sdp, "\r\n") {
		if v, ok := strings.CutPrefix(line, "a=ice-ufrag:"); ok {
			if u != "" && u != v {
				return "", "", errors.New("multiple ICE transports")
			}
			u = v
		}
		if v, ok := strings.CutPrefix(line, "a=ice-pwd:"); ok {
			if p != "" && p != v {
				return "", "", errors.New("multiple ICE transports")
			}
			p = v
		}
		if v, ok := strings.CutPrefix(line, "a=candidate:"); ok {
			c, err := e.candidate(v)
			if err != nil {
				if e.cfg.Policy == "relay" {
					return "", "", err
				}
				continue // e.g. IPv6 on the IPv4 transport
			}
			accepted++
			if accepted > 128 || e.AddRemoteCandidate(c) != nil {
				return "", "", errors.New("invalid remote candidates")
			}
		}
	}
	if u == "" || p == "" || accepted == 0 {
		return "", "", errors.New("missing remote ICE credentials or candidates")
	}
	return u, p, nil
}
