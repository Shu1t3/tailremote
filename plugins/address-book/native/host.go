package native

import (
	"crypto/rand"
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

//go:embed login.html
var loginPage string

const watcher = `<script>(()=>{async function check(){try{const r=await fetch('/api/managed/current',{cache:'no-store'});if(r.status===403){location.reload();return}}catch{}setTimeout(check,5000)}setTimeout(check,5000)})();</script>`
const browserCookie = "__Host-tr-managed"

type grant struct {
	request, lease, reservation, session string
	deadline, next                       time.Time
	busy, started                        bool
}
type host struct {
	sync.Mutex
	dir, origin, version string
	dev                  Device
	managed              bool
	grants               map[string]*grant
	expired              []string
	stop                 chan struct{}
}

func (h *host) finish(token, reason string) {
	g := h.grants[token]
	if g == nil {
		return
	}
	delete(h.grants, token)
	if g.session != "" && reason != "closed" {
		h.expired = append(h.expired, g.session)
	}
	if g.lease != "" {
		go h.dev.post("end", map[string]string{"leaseId": g.lease, "reason": reason}, nil)
	}
}
func (h *host) revoke() {
	for token := range h.grants {
		h.finish(token, "revoked")
	}
}
func (h *host) shutdown() {
	h.revoke()
	if h.stop != nil {
		close(h.stop)
		h.stop = nil
	}
	h.origin = ""
	h.managed = false
}

func (h *host) start(raw, version string) error {
	e, err := Tailnet(raw)
	origin, _ := Origin(raw)
	dev, loadErr := Load(h.dir)
	_, markerErr := os.Lstat(filepath.Join(h.dir, "managed"))
	h.Lock()
	defer h.Unlock()
	if err != nil || loadErr != nil || version == "" {
		h.shutdown()
		return errDenied
	}
	if h.origin == origin && h.dev.ID == dev.ID && h.dev.Server == dev.Server && h.version == version {
		return nil
	}
	h.shutdown()
	h.origin = origin
	h.dev = dev
	h.version = version
	h.managed = markerErr == nil
	h.grants = map[string]*grant{}
	h.stop = make(chan struct{})
	go h.beat(h.stop, dev, e, version)
	return nil
}
func (h *host) beat(stop chan struct{}, dev Device, e Endpoint, version string) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		r, err := dev.Heartbeat(e, version)
		h.Lock()
		if h.stop != stop {
			h.Unlock()
			return
		}
		if err != errOffline && (err != nil || !r.PinSet || r.PendingHost != "") {
			h.revoke()
		}
		h.Unlock()
		select {
		case <-stop:
			return
		case <-ticker.C:
		}
	}
}

type accessResponse struct {
	ID, LeaseID string
	Pending     bool
	ExpiresAt   int64
}

func deadline(start time.Time, expires int64) time.Time {
	// Count network time against the 120 second lifetime and retain a monotonic
	// deadline. Leave a margin for the native host's 100 ms media reaper.
	return start.Add(min(120*time.Second, time.Unix(expires, 0).Sub(start)) - time.Second)
}
func (d Device) Begin(e Endpoint) (string, string, error) {
	var r accessResponse
	_, err := d.post("access-requests", map[string]any{"host": e.Host, "port": e.Port}, &r)
	if err != nil {
		return "", "", err
	}
	if !validID.MatchString(r.ID) || time.Now().Unix() >= r.ExpiresAt {
		return "", "", errProtocol
	}
	return r.ID, d.Server + "/#access=" + r.ID, nil
}
func (d Device) Redeem(id string) (accessResponse, error) {
	var r accessResponse
	meta, err := d.post("redeem", map[string]string{"requestId": id}, &r)
	if err == nil && ((meta.status == 202) != r.Pending || (!r.Pending && (!validID.MatchString(r.LeaseID) || time.Now().Unix() >= r.ExpiresAt))) {
		err = errProtocol
	}
	return r, err
}

func tokenOf(raw string) string {
	req := http.Request{Header: http.Header{"Cookie": {raw}}}
	cookies := req.CookiesNamed(browserCookie)
	if len(cookies) != 1 {
		return ""
	}
	return cookies[0].Value
}
func permitted(g *grant, method, path string) bool {
	if g.lease == "" {
		return false
	}
	if method == "GET" {
		if path == "/api/status" || path == "/api/managed/current" || path == "/" || path == "/index.html" || strings.HasPrefix(path, "/display/") {
			return true
		}
		if strings.HasPrefix(path, "/") && !strings.Contains(path[1:], "/") {
			switch filepath.Ext(path) {
			case ".js", ".css", ".svg", ".png", ".webmanifest", ".ico", ".woff2":
				return true
			}
		}
	}
	if g.session == "" {
		return method == "POST" && path == "/api/offer" && g.reservation == "" && !g.busy
	}
	base := "/api/sessions/" + g.session
	switch method {
	case "GET":
		return path == base+"/stats"
	case "DELETE":
		return path == base
	case "POST":
		return path == base+"/stream" || path == base+"/audio" || path == base+"/display"
	}
	return false
}
func safeStatus(raw string) (string, error) {
	var input map[string]json.RawMessage
	if json.Unmarshal([]byte(raw), &input) != nil || input == nil {
		return "", errProtocol
	}
	output := map[string]any{"sessions": []string{}, "localSettings": false, "virtualDisplays": false}
	for _, key := range []string{"name", "platform", "sameDevice", "screenRecording", "accessibility", "displays", "codecs"} {
		if field := input[key]; field != nil {
			output[key] = field
		}
	}
	data, _ := json.Marshal(output)
	return string(data), nil
}

func (h *host) renew(token string, g *grant) {
	dev := h.dev
	start := time.Now()
	g.busy = true
	go func() {
		var reply accessResponse
		_, err := dev.post("renew", map[string]string{"leaseId": g.lease}, &reply)
		h.Lock()
		defer h.Unlock()
		if h.grants[token] != g {
			return
		}
		g.busy = false
		if time.Now().After(g.deadline) {
			h.finish(token, "expired")
			return
		}
		if err == errOffline {
			return
		}
		if err != nil || reply.LeaseID != g.lease {
			h.finish(token, "revoked")
			return
		}
		g.deadline = deadline(start, reply.ExpiresAt)
		if !time.Now().Before(g.deadline) {
			h.finish(token, "expired")
		}
	}()
}

// Called by the host's watchdog independently of request and transport threads.
func (h *host) tick(now time.Time) string {
	for token, g := range h.grants {
		if !now.Before(g.deadline) {
			h.finish(token, "expired")
			continue
		}
		if g.reservation != "" && !g.busy && !now.Before(g.next) {
			g.next = now.Add(30 * time.Second)
			h.renew(token, g)
		}
	}
	if len(h.expired) == 0 {
		return ""
	}
	id := h.expired[0]
	h.expired = h.expired[1:]
	return id
}

func (h *host) connected(token string, g *grant) {
	if g.started {
		return
	}
	g.started = true
	dev := h.dev
	go func() {
		for {
			_, err := dev.post("started", map[string]string{"leaseId": g.lease}, nil)
			if err == nil {
				return
			}
			if err == errOffline {
				time.Sleep(30 * time.Second)
			}
			h.Lock()
			if h.grants[token] != g {
				h.Unlock()
				return
			}
			if err != errOffline {
				h.finish(token, "revoked")
				h.Unlock()
				return
			}
			h.Unlock()
		}
	}()
}

func (h *host) call(op, a, b, c, d string) (string, error) {
	if op == "host" {
		return "OK", h.start(a, b)
	}
	if op == "status" {
		return safeStatus(a)
	}
	if op == "page" {
		return loginPage, nil
	}
	if op == "script" {
		return watcher, nil
	}
	h.Lock()
	defer h.Unlock()
	now := time.Now()
	switch op {
	case "stop":
		h.shutdown()
		return "OK", nil
	case "expired":
		return h.tick(now), nil
	case "connected", "ended", "bind", "fail":
		if a == "" {
			return "", errDenied
		}
		for token, g := range h.grants {
			if op == "ended" && g.session == a {
				h.finish(token, "closed")
				return "OK", nil
			}
			if op == "connected" && g.session == a {
				h.connected(token, g)
				return "OK", nil
			}
			if g.reservation != a || g.session != "" {
				continue
			}
			if op == "fail" {
				h.finish(token, "failed")
				return "OK", nil
			}
			if op == "bind" && validID.MatchString(b) && now.Before(g.deadline) {
				g.session = b
				return "OK", nil
			}
		}
		return "", errDenied
	}
	origin, err := Origin(a)
	if !h.managed || err != nil || h.origin != origin {
		return "", errDenied
	}
	dev := h.dev
	if op == "begin" {
		gen := h.stop
		e, _ := Tailnet(origin)
		h.Unlock()
		id, portal, err := dev.Begin(e)
		h.Lock()
		if err != nil {
			return "", err
		}
		if h.stop != gen || len(h.grants) >= 128 {
			return "", errDenied
		}
		token := rand.Text() + rand.Text()
		h.grants[token] = &grant{request: id, deadline: now.Add(120 * time.Second)}
		body, _ := json.Marshal(map[string]string{"portal": portal})
		return browserCookie + "=" + token + "\n" + string(body), nil
	}
	token := tokenOf(b)
	g := h.grants[token]
	if g == nil || !now.Before(g.deadline) {
		return "", errDenied
	}
	switch op {
	case "allow":
		if permitted(g, c, d) {
			return "OK", nil
		}
	case "poll":
		if g.lease != "" {
			return `{"approved":true}`, nil
		}
		if g.busy {
			return `{"approved":false}`, nil
		}
		g.busy = true
		h.Unlock()
		reply, err := dev.Redeem(g.request)
		h.Lock()
		if h.grants[token] != g || !time.Now().Before(g.deadline) {
			return "", errDenied
		}
		g.busy = false
		if err != nil {
			h.finish(token, "failed")
			return "", err
		}
		if reply.Pending {
			return `{"approved":false}`, nil
		}
		g.lease = reply.LeaseID
		g.deadline = deadline(now, reply.ExpiresAt)
		if !time.Now().Before(g.deadline) {
			h.finish(token, "expired")
			return "", errDenied
		}
		return `{"approved":true}`, nil
	case "reserve":
		if !permitted(g, "POST", "/api/offer") || !safeOffer(c) {
			return "", errDenied
		}
		g.busy = true
		var reply accessResponse
		h.Unlock()
		_, err := dev.post("renew", map[string]string{"leaseId": g.lease}, &reply)
		h.Lock()
		if h.grants[token] != g {
			return "", errDenied
		}
		if err != nil || reply.LeaseID != g.lease || !time.Now().Before(g.deadline) {
			h.finish(token, "failed")
			return "", errDenied
		}
		g.deadline = deadline(now, reply.ExpiresAt)
		if !time.Now().Before(g.deadline) {
			h.finish(token, "expired")
			return "", errDenied
		}
		g.busy = false
		g.reservation = rand.Text()
		g.next = now.Add(30 * time.Second)
		return g.reservation, nil
	}
	return "", errDenied
}

// Reject dangerous options even if duplicate JSON keys are parsed differently by the host.
func safeOffer(raw string) bool {
	dec := json.NewDecoder(strings.NewReader(raw))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return false
	}
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return false
		}
		var data json.RawMessage
		if dec.Decode(&data) != nil {
			return false
		}
		if (key == "trace" || key == "switchDirection") && string(data) != "false" {
			return false
		}
	}
	_, err := dec.Token()
	return err == nil && errors.Is(dec.Decode(new(any)), io.EOF)
}
