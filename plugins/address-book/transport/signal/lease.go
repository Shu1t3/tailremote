package signal

import (
	"crypto/rand"
	"slices"
	"time"
)

type answer struct {
	offer frame
	sdp   string
	err   error
}
type lease struct {
	id                          string
	until                       time.Time
	timeout                     *time.Timer
	renew                       *time.Ticker
	request                     string
	sent                        time.Time
	ice                         ICE
	status, start, streaming    bool
	media                       Media
	firstFrame, started, failed chan struct{}
	answered                    chan answer
}

func (l *lease) event() frame {
	return frame{Session: &l.id, Expires: min(l.until.Unix(), time.Now().Unix()+30)}
}

// Preserve a monotonic upper bound from when the request left this host,
// even if the server responds late or the wall clock changes.
func deadline(now, sent time.Time, expires int64) time.Time {
	limit := sent.Add(120 * time.Second)
	server := now.Add(time.Unix(expires, 0).Sub(now))
	if server.Before(limit) {
		return server
	}
	return limit
}

func (ch *channel) closeMedia() {
	l := ch.active
	if l == nil {
		return
	}
	ch.lastEnded = l.id
	ch.active = nil
	l.timeout.Stop()
	l.renew.Stop()
	if l.media != nil {
		l.media.Close()
	}
}

func (ch *channel) end() error {
	event := ch.active.event()
	ch.closeMedia()
	return ch.send(event, "end", struct{}{})
}

func (ch *channel) startRenewal() error {
	l := ch.active
	if l.request != "" || l.ice.Policy == "" || !time.Now().Before(l.until) {
		return invalid
	}
	msg := l.event()
	msg.Request = rand.Text()
	l.sent = time.Now()
	l.request = msg.Request
	return ch.send(msg, "renew", struct{}{})
}

func (ch *channel) receive(f frame) error {
	now := time.Now()
	if f.Generation != ch.generation || f.Expires <= now.Unix() || f.Expires > now.Unix()+120 {
		return invalid
	}
	l := ch.active
	if f.Type == "probe" && f.Session == nil && l == nil && !ch.Control && decode(f.Payload, &struct{}{}) {
		err := ch.send(f, "probe_ok", struct{}{})
		if err == nil && ch.Probed != nil {
			ch.Probed()
		}
		return err
	}
	if !ch.Control || f.Session == nil {
		return invalid
	}
	// End from the viewer may race with local DTLS shutdown.
	if f.Type == "end" && *f.Session != "" && *f.Session == ch.lastEnded {
		return nil
	}
	if f.Type == "grant" {
		if l != nil || !decode(f.Payload, &struct{}{}) {
			return invalid
		}
		until := deadline(now, now, f.Expires)
		ch.active = &lease{id: *f.Session, until: until, timeout: time.NewTimer(until.Sub(now)), renew: time.NewTicker(30 * time.Second)}
		f.Expires = min(f.Expires, now.Unix()+10)
		return ch.send(f, "accepted", struct{}{})
	}
	if l == nil || *f.Session != l.id || !now.Before(l.until) || now.Unix() >= l.until.Unix() {
		return invalid
	}
	switch f.Type {
	case "end", "error":
		ch.closeMedia()
		return nil
	case "renewed":
		if l.request == "" || f.Request != l.request || !decode(f.Payload, &struct{}{}) {
			return invalid
		}
		l.request = ""
		l.until = deadline(now, l.sent, f.Expires)
		if !now.Before(l.until) {
			return invalid
		}
		l.timeout.Reset(l.until.Sub(now))
		return nil
	case "ice":
		p := ch.turn
		if !decode(f.Payload, &p) || (p.Policy != "auto" && p.Policy != "relay") || len(p.Servers) > 8 || (p.Policy == "relay" && len(p.Servers) == 0) {
			return invalid
		}
		if l.ice.Policy != "" && (l.request == "" || p.Policy != l.ice.Policy) {
			return invalid
		}
		l.ice = p
		return nil
	}
	if l.ice.Policy == "" || f.Expires > l.until.Unix() {
		return invalid
	}
	switch f.Type {
	case "status":
		if l.status || !decode(f.Payload, &struct{}{}) {
			return invalid
		}
		l.status = true
		return ch.send(f, "status_result", map[string]any{"audio": ch.Audio, "displays": ch.Displays})
	case "start":
		if !l.status || l.start || !decode(f.Payload, &struct{}{}) {
			return invalid
		}
		l.start = true
		return ch.send(f, "ack", struct{}{})
	case "offer":
		var p struct{ SDP string }
		if !l.start || l.media != nil || !decode(f.Payload, &p) || len(p.SDP) == 0 || len(p.SDP) > 49152 {
			return invalid
		}
		first, failed := make(chan struct{}, 1), make(chan struct{}, 1)
		media, err := ch.New(l.ice, func() {
			select {
			case first <- struct{}{}:
			default:
			}
		}, func() {
			select {
			case failed <- struct{}{}:
			default:
			}
		})
		if err != nil {
			return ch.end()
		}
		l.media, l.firstFrame, l.failed = media, first, failed
		// Keep the signaling loop responsive to explicit revocation during ICE gathering.
		out := make(chan answer, 1)
		l.answered = out
		go func() {
			sdp, err := media.Answer(p.SDP)
			out <- answer{f, sdp, err}
		}()
		return nil
	}
	if !l.streaming || l.media == nil {
		return invalid
	}
	var err error
	switch f.Type {
	case "stats":
		if !decode(f.Payload, &struct{}{}) {
			return invalid
		}
		fps, kbps := l.media.Stats()
		return ch.send(f, "stats_result", map[string]any{"fps": fps, "kbps": kbps})
	case "quality":
		var p struct{ FPS, KBPS int }
		if !decode(f.Payload, &p) || p.FPS < 1 || p.FPS > 120 || p.KBPS < 1 || p.KBPS > 100000 {
			return invalid
		}
		err = l.media.Quality(p.FPS, p.KBPS)
	case "display":
		var p struct{ DisplayID string }
		if !decode(f.Payload, &p) || !slices.Contains(ch.Displays, p.DisplayID) {
			return invalid
		}
		err = l.media.Display(p.DisplayID)
	case "audio":
		var p struct{ Enabled *bool }
		if !ch.Audio || !decode(f.Payload, &p) || p.Enabled == nil {
			return invalid
		}
		err = l.media.Audio(*p.Enabled)
	default:
		return invalid
	}
	if err != nil {
		return ch.end()
	}
	return ch.send(f, "ack", struct{}{})
}
