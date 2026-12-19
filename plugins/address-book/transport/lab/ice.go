package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/stun/v4"
)

// Only the isolated Docker lab has these addresses. Never dial arbitrary SDP targets.
const (
	hostIP       = "10.77.70.10"
	viewerIP     = "10.77.70.11"
	turnIP       = "10.77.70.12"
	loopIP       = "127.0.0.1"
	turnUser     = "pilot"
	turnPassword = "local-lab-only"
)

var turnURLs = map[string]string{
	"udp": "turn:" + turnIP + ":3478?transport=udp",
	"tcp": "turn:" + turnIP + ":3478?transport=tcp",
	"tls": "turns:" + turnIP + ":5349?transport=tcp",
}

type endpoint struct {
	*ice.Agent
	ufrag, pwd string
	candidates []string
	peer       string
}

func gather(ctx context.Context, mode string) (*endpoint, error) {
	opts := []ice.AgentOption{
		ice.WithNetworkTypes([]ice.NetworkType{ice.NetworkTypeUDP4}),
		ice.WithMulticastDNSMode(ice.MulticastDNSModeDisabled),
		ice.WithSTUNGatherTimeout(8 * time.Second),
	}
	var peer string
	switch mode {
	case "local", "direct":
		own := hostIP
		peer = viewerIP
		if mode == "local" {
			peer, own = loopIP, loopIP
			opts = append(opts, ice.WithIncludeLoopback())
		}
		opts = append(opts, ice.WithCandidateTypes([]ice.CandidateType{ice.CandidateTypeHost}),
			ice.WithIPFilter(func(ip net.IP) bool { return ip.String() == own }))
	default:
		peer = turnIP
		uri, err := stun.ParseURI(turnURLs[mode])
		if err != nil {
			return nil, err
		}
		uri.Username, uri.Password = turnUser, turnPassword
		opts = append(opts, ice.WithUrls([]*stun.URI{uri}), ice.WithCandidateTypes([]ice.CandidateType{ice.CandidateTypeRelay}))
	}
	opts = append(opts, ice.WithRemoteIPFilter(func(ip net.IP) bool { return ip.String() == peer }))
	a, err := ice.NewAgentWithOptions(opts...)
	if err != nil {
		return nil, err
	}
	keep := false
	defer func() {
		if !keep {
			a.Close()
		}
	}()
	complete := make(chan struct{})
	if err = a.OnCandidate(func(c ice.Candidate) {
		if c == nil {
			close(complete)
		}
	}); err != nil {
		return nil, err
	}
	if err = a.GatherCandidates(); err != nil {
		return nil, err
	}
	select {
	case <-complete:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	cs, err := a.GetLocalCandidates()
	if err != nil {
		return nil, err
	}
	if len(cs) == 0 {
		return nil, fmt.Errorf("%s: no ICE candidates", mode)
	}
	e := &endpoint{Agent: a, peer: peer}
	if e.ufrag, e.pwd, err = a.GetLocalUserCredentials(); err != nil {
		return nil, err
	}
	for _, c := range cs {
		e.candidates = append(e.candidates, c.Marshal())
	}
	keep = true
	return e, nil
}

// The lab negotiates exactly one BUNDLE transport, with complete candidate lists.
// Only ICE parameters change. DTLS fingerprints, RTP codecs and SCTP stay end to end.
func (e *endpoint) replaceICE(sdp string) string {
	var out []string
	emitted := false
	for _, line := range strings.Split(strings.TrimSpace(sdp), "\n") {
		line = strings.TrimSuffix(line, "\r")
		switch {
		case strings.HasPrefix(line, "a=candidate:"), line == "a=end-of-candidates", strings.HasPrefix(line, "a=ice-options:"):
			continue
		case strings.HasPrefix(line, "a=ice-ufrag:"):
			line = "a=ice-ufrag:" + e.ufrag
		case strings.HasPrefix(line, "a=ice-pwd:"):
			out = append(out, "a=ice-pwd:"+e.pwd)
			if !emitted {
				for _, c := range e.candidates {
					out = append(out, "a=candidate:"+c)
				}
				out = append(out, "a=end-of-candidates")
				emitted = true
			}
			continue
		case strings.HasPrefix(line, "c=IN IP4 "):
			line = "c=IN IP4 0.0.0.0"
		case strings.HasPrefix(line, "m="):
			fields := strings.Fields(line)
			if len(fields) > 1 && fields[1] != "0" {
				fields[1] = "9"
				line = strings.Join(fields, " ")
			}
		}
		out = append(out, line)
	}
	return strings.Join(out, "\r\n") + "\r\n"
}

func (e *endpoint) remote(sdp string) (string, string, error) {
	var u, p string
	accepted := false
	for _, raw := range strings.Split(sdp, "\n") {
		line := strings.TrimSpace(raw)
		if value, ok := strings.CutPrefix(line, "a=ice-ufrag:"); ok {
			if u != "" && u != value {
				return "", "", errors.New("multiple ICE transports")
			}
			u = value
		}
		if value, ok := strings.CutPrefix(line, "a=ice-pwd:"); ok {
			if p != "" && p != value {
				return "", "", errors.New("multiple ICE transports")
			}
			p = value
		}
		if value, ok := strings.CutPrefix(line, "a=candidate:"); ok {
			fields := strings.Fields(value)
			if len(fields) < 8 || fields[4] != e.peer || fields[1] != "1" || !strings.EqualFold(fields[2], "udp") {
				continue
			}
			c, err := ice.UnmarshalCandidate(value)
			if err != nil {
				return "", "", errors.New("malformed candidate")
			}
			if (e.peer == turnIP && (c.Type() != ice.CandidateTypeRelay || c.Port() < 50000 || c.Port() > 50100)) ||
				(e.peer != turnIP && c.Type() != ice.CandidateTypeHost) {
				continue
			}
			accepted = true
			if err = e.AddRemoteCandidate(c); err != nil {
				return "", "", err
			}
		}
	}
	if u == "" || p == "" {
		return "", "", errors.New("missing ICE credentials")
	}
	if !accepted {
		return "", "", errors.New("no allowed candidate")
	}
	return u, p, nil
}
