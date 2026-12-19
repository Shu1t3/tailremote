// Package signal adapts an authorized outgoing WSS connection to one local
// media session. The platform supplies the identity, local control decision,
// ICE implementation and capture callbacks.
package signal

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

type Server struct {
	URL, Username, Credential string
	ExpiresAt                 int64
}
type ICE struct {
	TURNHost                 string `json:"-"`
	TURNMinPort, TURNMaxPort int    `json:"-"`
	Policy                   string
	Servers                  []Server
}

// Media accepts one full BUNDLE offer. Close must interrupt concurrent
// Answer, stop input and media, and release ICE before returning.
type Media interface {
	Answer(offer string) (string, error)
	Quality(fps, kbps int) error
	Audio(bool) error
	Display(string) error
	Stats() (float64, int)
	Close()
}

// Host assumes the caller cancels its context when local authorization
// changes. A disconnected channel never resumes an earlier grant.
type Host struct {
	Origin, DeviceID string
	Key              ed25519.PrivateKey
	Control          bool
	Displays         []string
	Audio            bool
	Online           func()
	Probed           func()
	New              func(ice ICE, started, failed func()) (Media, error)
}

type frame struct {
	Version    int             `json:"version"`
	Type       string          `json:"type"`
	Generation string          `json:"generation"`
	Request    string          `json:"requestId"`
	Session    *string         `json:"sessionId"`
	Expires    int64           `json:"expiresAt"`
	Payload    json.RawMessage `json:"payload"`
}

var (
	ErrRevoked = errors.New("device revoked")
	invalid    = errors.New("invalid or expired signaling command")
	idPattern  = regexp.MustCompile("^[A-Za-z0-9_-]{1,128}$")
)

func decode(raw []byte, target any) bool {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	return len(raw) > 1 && raw[0] == '{' && d.Decode(target) == nil && d.Decode(new(any)) == io.EOF
}

func read(c *websocket.Conn) (frame, error) {
	var f frame
	kind, raw, err := c.ReadMessage()
	if err != nil {
		return f, err
	}
	if kind != websocket.TextMessage || !decode(raw, &f) || f.Version != 1 || !idPattern.MatchString(f.Generation) || !idPattern.MatchString(f.Request) || (f.Session != nil && !idPattern.MatchString(*f.Session)) {
		return frame{}, invalid
	}
	return f, nil
}

type channel struct {
	lastEnded string
	Host
	turn       ICE
	conn       *websocket.Conn
	generation string
	active     *lease
}

func (ch *channel) send(f frame, kind string, payload any) error {
	now := time.Now()
	f.Type = kind
	if f.Request == "" {
		f.Request = rand.Text()
	}
	f.Version = 1
	f.Generation = ch.generation
	if f.Expires == 0 {
		f.Expires = now.Unix() + 30
	}
	if f.Expires <= now.Unix() {
		return invalid
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	f.Payload = raw
	if err = ch.conn.SetWriteDeadline(now.Add(3 * time.Second)); err != nil {
		return err
	}
	return ch.conn.WriteJSON(f)
}

func (ch *channel) authenticate() error {
	now := time.Now()
	if err := ch.conn.SetReadDeadline(now.Add(10 * time.Second)); err != nil {
		return err
	}
	challenge, err := read(ch.conn)
	var p struct{ Nonce string }
	if err != nil || challenge.Type != "challenge" || challenge.Session != nil || challenge.Expires > now.Unix()+11 || !decode(challenge.Payload, &p) || !idPattern.MatchString(p.Nonce) || len(p.Nonce) < 32 {
		return invalid
	}
	ch.generation = challenge.Generation
	signed := strings.Join([]string{"TailRemote-WSS-host-v1", ch.Origin, ch.DeviceID, ch.generation, challenge.Request, strconv.FormatInt(challenge.Expires, 10), p.Nonce}, "\n")
	sig := ed25519.Sign(ch.Key, []byte(signed))
	if err = ch.send(challenge, "proof", map[string]string{"deviceId": ch.DeviceID, "signature": base64.StdEncoding.EncodeToString(sig)}); err != nil {
		return err
	}
	ack, err := read(ch.conn)
	var denial struct{ Code string }
	if err == nil && ack.Type == "error" && ack.Session == nil && ack.Generation == ch.generation && ack.Request == challenge.Request && ack.Expires == challenge.Expires && decode(ack.Payload, &denial) && denial.Code == "device_revoked" {
		return ErrRevoked
	}
	if err != nil || ack.Type != "authenticated" || ack.Session != nil || ack.Generation != ch.generation || ack.Expires <= time.Now().Unix() {
		return invalid
	}
	// The server sends a ping every 20 seconds. Require a live return path
	// even on an otherwise idle host. ReadMessage invokes this on its reader.
	pong := ch.conn.PingHandler()
	ch.conn.SetPingHandler(func(data string) error {
		if err := ch.conn.SetReadDeadline(time.Now().Add(45 * time.Second)); err != nil {
			return err
		}
		return pong(data)
	})
	return ch.conn.SetReadDeadline(time.Now().Add(45 * time.Second))
}

func (ch *channel) heartbeat() error {
	return ch.send(frame{}, "heartbeat", map[string]any{"control": ch.Control, "commands": []string{"status", "start", "offer", "answer", "quality", "audio", "display", "stats", "end"}})
}

func (h Host) Run(ctx context.Context) error {
	base, err := url.Parse(h.Origin)
	if err != nil || base.Scheme != "https" || base.Hostname() == "" || h.Origin != "https://"+base.Host || !idPattern.MatchString(h.DeviceID) || len(h.Key) != ed25519.PrivateKeySize || (h.Control && h.New == nil) {
		return invalid
	}
	c, response, err := websocket.DefaultDialer.DialContext(ctx, "wss://"+base.Host+"/api/v2/ws/host", nil)
	if err != nil {
		return err
	}
	defer c.Close()
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	c.SetReadLimit(64 << 10)
	ch := &channel{Host: h, conn: c}
	if domain := response.Header.Get("X-TailRemote-Turn"); domain != "" {
		lo, hi, _ := strings.Cut(response.Header.Get("X-TailRemote-Ports"), "-")
		a, _ := strconv.Atoi(lo)
		b, _ := strconv.Atoi(hi)
		if a < 1024 || b > 65535 || b-a < 3 || b-a >= 1024 || strconv.Itoa(a) != lo || strconv.Itoa(b) != hi || (a <= 3478 && b >= 3478) {
			return invalid
		}
		ch.turn = ICE{TURNHost: domain, TURNMinPort: a, TURNMaxPort: b}
	}
	if err = ch.authenticate(); err != nil {
		return err
	}
	if err = ch.heartbeat(); err != nil {
		return err
	}
	if h.Online != nil {
		h.Online()
	}
	return ch.run(ctx)
}

func (ch *channel) run(ctx context.Context) error {
	inbox := make(chan frame, 64)
	done := make(chan struct{})
	defer close(done)
	defer ch.closeMedia()
	go func() {
		defer close(inbox)
		seen := make(map[[2]string]int64)
		var swept int64
		for {
			f, err := read(ch.conn)
			if err != nil {
				return
			}
			now := time.Now().Unix()
			if now != swept {
				swept = now
				for k, expiry := range seen {
					if expiry <= now {
						delete(seen, k)
					}
				}
			}
			key := [2]string{f.Type, f.Request}
			if _, duplicate := seen[key]; duplicate || len(seen) >= 60*121 {
				return
			}
			seen[key] = f.Expires
			select {
			case inbox <- f:
			case <-done:
				return
			default:
				return
			}
		}
	}()
	beat := time.NewTicker(30 * time.Second)
	defer beat.Stop()
	for {
		var expires, renew <-chan time.Time
		var started, failed <-chan struct{}
		var answered <-chan answer
		if l := ch.active; l != nil {
			expires = l.timeout.C
			renew = l.renew.C
			started = l.started
			failed = l.failed
			answered = l.answered
		}
		var err error
		select {
		case <-ctx.Done():
			return ctx.Err()
		case f, ok := <-inbox:
			if !ok {
				return io.EOF
			}
			err = ch.receive(f)
		case <-beat.C:
			err = ch.heartbeat()
		case <-expires:
			return invalid
		case <-renew:
			err = ch.startRenewal()
		case <-started:
			l := ch.active
			l.started = nil
			l.streaming = true
			err = ch.send(l.event(), "started", struct{}{})
		case <-failed:
			err = ch.end()
		case result := <-answered:
			l := ch.active
			l.answered = nil
			if result.err != nil {
				err = ch.end()
			} else {
				err = ch.send(result.offer, "answer", map[string]string{"sdp": result.sdp})
				l.started = l.firstFrame
			}
		}
		if err != nil {
			return err
		}
	}
}
