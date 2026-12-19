package main

import (
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"slices"
)

func (a *api) signalViewer(w http.ResponseWriter, r *http.Request, s session) {
	socket, err := upgradeSignal(w, r)
	if err != nil {
		return
	}
	defer socket.close()
	m, err := socket.receive()
	if err != nil || m.Type != "bind" {
		return
	}
	var p struct{ Ticket string }
	if json.Unmarshal(m.Payload, &p) != nil {
		return
	}
	hub := a.signals
	hub.Lock()
	g := hub.sessions[m.SessionID]
	now := a.now().Unix()
	if g == nil || g.viewer != nil || g.book.ID != s.ID || g.generation != m.Generation || m.ExpiresAt <= now || m.ExpiresAt > g.bindBy || subtle.ConstantTimeCompare(g.ticket, digest(p.Ticket)) != 1 || !a.validGrant(g, now) {
		hub.Unlock()
		return
	}
	g.viewer = socket
	g.ticket = nil
	delete(hub.sessions, g.session)
	if a.signalEvent(g, "lease_issued") != nil || !a.issueICE(g) {
		a.finishSignal(g)
	}
	hub.Unlock()
	defer func() { hub.Lock(); defer hub.Unlock(); a.finishSignal(g) }()
	for {
		m, err := socket.receive()
		if err != nil {
			return
		}
		hub.Lock()
		ok := g.host.active == g && m.SessionID == g.session && m.Generation == g.generation && a.validGrant(g, a.now().Unix()) && a.forwardSignal(g, m, false)
		hub.Unlock()
		if !ok {
			return
		}
	}
}

func (a *api) issueICE(g *signalGrant) bool {
	for _, side := range []struct {
		socket     *signalSocket
		generation string
	}{{g.host.socket, g.host.generation}, {g.viewer, g.generation}} {
		payload, err := a.signals.ice.payloadUntil(g.relay, g.expires)
		if err != nil {
			return false
		}
		m := signalFrame("ice", side.generation, g.session, min(g.expires, a.now().Unix()+30))
		m.Payload = payload
		if !side.socket.send(m) {
			return false
		}
	}
	return true
}

type signalFlow struct {
	status, startSent, start, offer, answer, started bool
	displays                                         []string
	audio                                            bool
	candidates                                       [2]int
	ended                                            [2]bool
	pending                                          map[string]signalResponse
}
type signalResponse struct {
	kind, command string
	expires       int64
}

func (a *api) forwardSignal(g *signalGrant, m signalMessage, host bool) bool {
	now := a.now().Unix()
	if m.ExpiresAt <= now || m.ExpiresAt > min(now+30, g.expires) {
		return false
	}
	if m.Type == "end" || m.Type == "error" {
		m.Generation = g.host.generation
		a.terminateSignal(g, &m)
		return false
	}
	f := &g.flow
	if f.pending == nil {
		f.pending = make(map[string]signalResponse)
	}
	for id, p := range f.pending {
		if p.expires <= now {
			delete(f.pending, id)
		}
	}
	if !host && (!slices.Contains(g.host.commands, m.Type) || !slices.Contains(g.commands, m.Type)) {
		return false
	}
	if m.Type == "offer" || m.Type == "answer" || m.Type == "candidate" {
		if validateSignalMedia(m, g.relay) != nil {
			return false
		}
	}
	side := 0
	if host {
		side = 1
	}
	switch m.Type {
	case "candidate", "end_candidates":
		if (!slices.Contains(g.host.commands, m.Type) || !slices.Contains(g.commands, m.Type)) || f.ended[side] || (host && !f.answer) || (!host && !f.offer) {
			return false
		}
		f.ended[side] = m.Type == "end_candidates"
	case "started":
		if !host || !f.answer || f.started {
			return false
		}
		f.started = true
		return a.signalEvent(g, "session_started") == nil
	case "status_result", "ack", "answer", "stats_result":
		p, ok := f.pending[m.RequestID]
		if !host || !ok || p.kind != m.Type || m.ExpiresAt > p.expires {
			return false
		}
		delete(f.pending, m.RequestID)
		switch p.command {
		case "status":
			var caps struct {
				Displays []string
				Audio    bool
			}
			if json.Unmarshal(m.Payload, &caps) != nil {
				return false
			}
			f.displays, f.audio, f.status = caps.Displays, caps.Audio, true
		case "start":
			f.start = true
		case "offer":
			f.answer = true
		}
	default:
		if host || len(f.pending) >= 64 {
			return false
		}
		if _, exists := f.pending[m.RequestID]; exists {
			return false
		}
		response := "ack"
		switch m.Type {
		case "status":
			if f.status || len(f.pending) > 0 {
				return false
			}
			response = "status_result"
		case "start":
			if !f.status || f.startSent || len(f.pending) > 0 {
				return false
			}
			f.startSent = true
		case "offer":
			if !f.start || f.offer {
				return false
			}
			f.offer = true
			response = "answer"
		case "quality", "audio", "display", "stats":
			if !f.started {
				return false
			}
			if m.Type == "stats" {
				response = "stats_result"
			}
			if m.Type == "audio" && !f.audio {
				return false
			}
			if m.Type == "display" {
				var p struct{ DisplayID string }
				if json.Unmarshal(m.Payload, &p) != nil || !slices.Contains(f.displays, p.DisplayID) {
					return false
				}
			}
		default:
			return false
		}
		f.pending[m.RequestID] = signalResponse{response, m.Type, m.ExpiresAt}
	}
	if m.Type == "offer" || m.Type == "answer" || m.Type == "candidate" {
		f.candidates[side] += signalCandidateCount(m)
		if f.candidates[side] > 128 {
			return false
		}
	}
	if host {
		m.Generation = g.generation
		return g.viewer.send(m)
	}
	m.Generation = g.host.generation
	return g.host.socket.send(m)
}
