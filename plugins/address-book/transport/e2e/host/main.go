//go:build tailrtc

// Disposable lab identity, synthetic media only. No desktop or OS input.
package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	jitter "math/rand/v2"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Shu1t3/tailremote/plugins/address-book/transport"
	book "github.com/Shu1t3/tailremote/plugins/address-book/transport/signal"
)

const origin = "https://book.lab.test"
const devices = "/api/v2/devices"

type device struct {
	ID, PublicID string
	PINSet       bool
}

func post(key ed25519.PrivateKey, path string, payload any, expected int) device {
	body, err := json.Marshal(payload)
	if err != nil {
		panic("invalid lab payload")
	}
	req, err := http.NewRequest("POST", origin+path, bytes.NewReader(body))
	if err != nil {
		panic("invalid lab path")
	}
	ts, nonce := strconv.FormatInt(time.Now().Unix(), 10), rand.Text()
	signed := strings.Join([]string{"POST", path, ts, nonce, string(body)}, "\n")
	sig := ed25519.Sign(key, []byte(signed))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", origin)
	req.Header.Set("X-Device-Time", ts)
	req.Header.Set("X-Device-Nonce", nonce)
	req.Header.Set("X-Device-Signature", base64.StdEncoding.EncodeToString(sig))
	client := http.Client{Timeout: 12 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		panic("lab HTTPS unavailable")
	}
	defer res.Body.Close()
	var d device
	if res.StatusCode != expected || json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&d) != nil || d.ID == "" || len(d.PublicID) != 12 {
		panic(fmt.Sprintf("lab registration failed HTTP %d", res.StatusCode))
	}
	return d
}

type stream struct{ *syntheticSession }

func (s stream) Close() { s.syntheticSession.Close(); fmt.Println("closed") }
func (s stream) Quality(fps, kbps int) error {
	err := s.syntheticSession.Quality(fps, kbps)
	if err == nil {
		fmt.Println("quality", fps)
	}
	return err
}
func (s stream) Audio(on bool) error {
	err := s.syntheticSession.Audio(on)
	if err == nil {
		fmt.Println("audio", on)
	}
	return err
}
func (s stream) Display(id string) error {
	err := s.syntheticSession.Display(id)
	if err == nil {
		fmt.Println("display", id)
	}
	return err
}

func open(ice book.ICE, started, failed func()) (book.Media, error) {
	if ice.TURNHost != "turn.lab.test" || ice.TURNMinPort != 49160 || ice.TURNMaxPort != 49179 {
		panic("unexpected TURN configuration")
	}
	cfg := transport.Config{
		Policy: ice.Policy, TURNHost: ice.TURNHost, TURNMinPort: ice.TURNMinPort, TURNMaxPort: ice.TURNMaxPort,

		OnStarted:       func() { fmt.Println("started"); started() },
		OnClosed:        failed,
		OnPair:          func(local, remote string) { fmt.Println("pair", local, remote) },
		OnRelayProtocol: func(protocol string) { fmt.Println("protocol", protocol) },
		OnInput:         func([]byte) { fmt.Println("input") },
	}
	for _, v := range ice.Servers {
		cfg.Servers = append(cfg.Servers, transport.Server(v))
	}
	session, err := newSynthetic(cfg, "/lab/sample.h264", "/lab/sample.opus")
	if err != nil {
		fmt.Println("media initialization failed")
		return nil, err
	}
	return stream{session}, nil
}

func main() {
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		panic("no key")
	}
	d := post(key, devices, map[string]any{
		"name": "Test host", "platform": "linux", "version": "7.4",
		"publicKey": base64.StdEncoding.EncodeToString(pub),
		"secret":    os.Getenv("TAILREMOTE_SERVER_SECRET"), "mode": "server", "signalingVersion": 1,
	}, 201)
	if !post(key, devices+"/"+d.ID+"/pin", map[string]string{"pin": "001234", "confirmation": "001234"}, 200).PINSet {
		panic("no PIN")
	}
	host := book.Host{Origin: origin, DeviceID: d.ID, Key: key, Control: true, Displays: []string{"1", "2"}, Audio: true, New: open, Online: func() { fmt.Println("online", d.PublicID) }}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// The browser must complete a PIN probe first. The harness explicitly
	// confirms activation after seeing the successful response in Chromium.
	probe := book.Host{Origin: origin, DeviceID: d.ID, Key: key,
		Online: func() { fmt.Println("pending", d.PublicID) },
		Probed: func() { fmt.Println("probed") },
	}
	pending, activate := signal.NotifyContext(ctx, syscall.SIGUSR1)
	_ = probe.Run(pending)
	if pending.Err() == nil || ctx.Err() != nil {
		activate()
		panic("probe channel disconnected")
	}
	activate()
	for delay := time.Second; ctx.Err() == nil; delay = min(delay*2, 30*time.Second) {
		before := time.Now()
		_ = host.Run(ctx)
		if time.Since(before) > 30*time.Second {
			delay = time.Second
		}
		fmt.Println("offline")
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay - delay/5 + jitter.N(2*delay/5)):
		}
	}
}
