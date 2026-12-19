//go:build tailrtc && bookfixture

package main

/*
#include <stdlib.h>
*/
import "C"

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

// Only linked into the disposable HTTP boundary test. The loopback server
// confirms the Swift seed and requests one probe on the first connection.
// A later connection must never inherit that probe.
var fixture *httptest.Server
var connections atomic.Int32
var disconnect = make(chan struct{}, 1)

//export bookFixture
func bookFixture() *C.char {
	fixture = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var upgrade websocket.Upgrader
		c, err := upgrade.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		expires := time.Now().Unix() + 10
		gen, req, nonce := rand.Text(), rand.Text(), rand.Text()+rand.Text()
		send := func(kind string, payload any) error {
			return c.WriteJSON(map[string]any{"version": 1, "type": kind, "generation": gen, "requestId": req, "expiresAt": expires, "payload": payload})
		}
		var proof struct{ Payload struct{ Signature string } }
		if send("challenge", map[string]string{"nonce": nonce}) != nil || c.ReadJSON(&proof) != nil {
			return
		}
		sig, _ := base64.StdEncoding.DecodeString(proof.Payload.Signature)
		msg := fmt.Sprintf("TailRemote-WSS-host-v1\n%s\nmac\n%s\n%s\n%d\n%s", fixture.URL, gen, req, expires, nonce)
		key := ed25519.NewKeyFromSeed(make([]byte, 32))
		if !ed25519.Verify(key.Public().(ed25519.PublicKey), []byte(msg), sig) {
			return
		}
		if connections.Load() >= 3 {
			_ = send("error", map[string]string{"code": "device_revoked"})
			return
		}
		var beat struct {
			Type    string
			Payload struct{ Control bool }
		}
		if send("authenticated", struct{}{}) != nil || c.ReadJSON(&beat) != nil || beat.Type != "heartbeat" || beat.Payload.Control {
			return
		}
		n := connections.Add(1)
		if n == 1 {
			if send("probe", struct{}{}) != nil || c.ReadJSON(&beat) != nil || beat.Type != "probe_ok" {
				return
			}
		}
		if n == 2 {
			select {
			case <-disconnect:
			case <-time.After(5 * time.Second):
			}
			return
		}
		for {
			if _, _, err := c.ReadMessage(); err != nil {
				return
			}
		}
	}))
	websocket.DefaultDialer = &websocket.Dialer{TLSClientConfig: fixture.Client().Transport.(*http.Transport).TLSClientConfig}
	return C.CString(fixture.URL)
}

//export bookFixtureDisconnect
func bookFixtureDisconnect() { disconnect <- struct{}{} }

//export bookFixtureCount
func bookFixtureCount() C.int { return C.int(connections.Load()) }

//export bookFixtureClose
func bookFixtureClose() { fixture.Close() }
