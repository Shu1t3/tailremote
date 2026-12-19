package main

import (
	"net/http"
	"strconv"
	"time"

	"github.com/gorilla/websocket"
)

const probePath = "/api/v2/ws/probe"

// The portal session and canonical Origin were checked by ServeHTTP. The
// WebSocket upgrader additionally requires the original host to match.
func (a *api) probe(w http.ResponseWriter, r *http.Request, now int64) {
	if wait := a.probeAttempts.allow(r.RemoteAddr, now); wait > 0 {
		w.Header().Set("Retry-After", strconv.FormatInt(wait, 10))
		fail(w, 429, "rate_limited")
		return
	}
	upgrade := websocket.Upgrader{
		HandshakeTimeout: 5 * time.Second,
		Error:            func(w http.ResponseWriter, _ *http.Request, status int, _ error) { fail(w, status, "invalid_upgrade") },
	}
	c, err := upgrade.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer c.Close()
	deadline := time.Now().Add(5 * time.Second)
	c.SetReadLimit(4)
	if c.SetReadDeadline(deadline) != nil || c.SetWriteDeadline(deadline) != nil {
		return
	}
	kind, data, err := c.ReadMessage()
	if err != nil {
		return
	}
	code := websocket.ClosePolicyViolation
	if kind == websocket.TextMessage && string(data) == "ping" {
		if c.WriteMessage(websocket.TextMessage, []byte("pong")) != nil {
			return
		}
		code = websocket.CloseNormalClosure
	}
	_ = c.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(code, ""), deadline)
}
