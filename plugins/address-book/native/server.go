package native

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"time"

	"github.com/Shu1t3/tailremote/plugins/address-book/transport/signal"
)

// Only the admin process may change the machine registration. The SYSTEM
// host holds the same exclusive lock throughout its network lifetime.
type ServerInfo struct {
	PublicID, Name, Server string
	PinSet, Active         bool
}
type serverConfig struct {
	Migration
	Device
	Name           string
	PinSet, Active bool
}

const markerValue = "server-v2"

var inviteToken = regexp.MustCompile(`^tr1_[A-Za-z0-9_-]{43}$`)

func nativePlatform() string {
	if runtime.GOOS == "linux" {
		return "linux"
	}
	// macOS uses the Swift host. Go fixtures also exercise the Windows protocol.
	return "windows"
}

var publicID = regexp.MustCompile("^[0-9]{12}$")
var sixDigits = regexp.MustCompile("^[0-9]{6}$")

func (c serverConfig) info() ServerInfo {
	return ServerInfo{c.PublicID, c.Name, c.Server, c.PinSet, c.Active}
}

func readServer(dir string) (serverConfig, error) {
	c, err := readConfig(dir)
	if err != nil {
		return serverConfig{}, err
	}
	if c.Pending || !serverMarker(dir) || !absent(filepath.Join(dir, "device.json")) {
		return serverConfig{}, errStorage
	}
	return c, nil
}
func readConfig(dir string) (serverConfig, error) {
	var c serverConfig
	path := filepath.Join(dir, markerValue)
	if err := checkServerFile(path); err != nil {
		return c, err
	}
	if err := read(path, &c); err != nil {
		return serverConfig{}, err
	}
	if len(c.Seed) != ed25519.SeedSize || c.Platform != nativePlatform() {
		return serverConfig{}, errStorage
	}
	if origin, err := Origin(c.Server); err != nil || c.Server != origin {
		return serverConfig{}, errInvalid
	}
	if c.From != "" || c.To != "" || c.Pending {
		if origin, err := Origin(c.From); err != nil || origin != c.From || c.To != c.Server || c.ID == "" || (c.Pending && c.Active) {
			return serverConfig{}, errStorage
		}
	}
	if c.ID == "" {
		if c.PublicID != "" || c.PinSet || c.Active {
			return serverConfig{}, errStorage
		}
	} else if !validID.MatchString(c.ID) || !publicID.MatchString(c.PublicID) || (c.Active && !c.PinSet) {
		return serverConfig{}, errStorage
	}
	return c, nil
}
func serverMarker(dir string) bool {
	path := filepath.Join(dir, "managed")
	if checkServerFile(path) != nil {
		return false
	}
	val, err := os.ReadFile(path)
	return err == nil && string(val) == markerValue
}
func absent(path string) bool { _, err := os.Lstat(path); return errors.Is(err, os.ErrNotExist) }

func ServerState(dir string) (ServerInfo, error) {
	c, err := readServer(dir)
	return c.info(), err
}
func LoadServer(dir string) (Device, error) {
	c, err := readServer(dir)
	if err != nil {
		return Device{}, err
	}
	if !c.Active {
		return Device{}, errDenied
	}
	return c.Device, nil
}

func withServer(origin, secret string, action func(api) error) error {
	a := api{server: origin}
	var session struct{ ExpiresAt int64 }
	meta, err := a.request("POST", "auth", map[string]string{"secret": secret}, &session)
	if err != nil {
		return err
	}
	if meta.token == "" || session.ExpiresAt <= time.Now().Unix() {
		return errProtocol
	}
	a.token = meta.token
	defer a.request("DELETE", "sessions/current", nil, nil)
	var caps struct {
		ServerMode struct {
			APIVersion, SignalingVersion  int
			ConnectByID, RegistrationByID bool
			Platforms, Commands           []string
		}
	}
	if _, err = a.request("GET", "capabilities", nil, &caps); err != nil {
		return err
	}
	mode := caps.ServerMode
	if mode.APIVersion != 2 || mode.SignalingVersion != 1 || !mode.ConnectByID || !mode.RegistrationByID || !slices.Contains(mode.Platforms, nativePlatform()) {
		return errUpgrade
	}
	for _, cmd := range []string{"status", "start", "offer", "answer", "end"} {
		if !slices.Contains(mode.Commands, cmd) {
			return errUpgrade
		}
	}
	if action != nil {
		return action(a)
	}
	return nil
}

func (c *serverConfig) update(suffix string, body any) error {
	var report struct {
		ID, PublicID, Name, Mode string
		PinSet, Revoked          bool
	}
	_, err := c.client().wire("POST", "/api/v2/devices"+suffix, body, &report)
	if err != nil {
		return err
	}
	if report.Mode != "server" || !validID.MatchString(report.ID) || !publicID.MatchString(report.PublicID) ||
		(c.ID != "" && (c.ID != report.ID || c.PublicID != report.PublicID)) || report.Revoked != (suffix == "/"+c.ID+"/revoke") {
		return errProtocol
	}
	c.ID, c.PublicID, c.Name, c.PinSet = report.ID, report.PublicID, report.Name, report.PinSet
	return nil
}

func RegisterServer(dir, server, name, secret string) (ServerInfo, error) {
	origin, err := Origin(server)
	if err != nil || name == "" || secret == "" {
		return ServerInfo{}, errInvalid
	}
	release, err := AcquireServer(dir)
	if err != nil {
		return ServerInfo{}, err
	}
	defer release()
	if !absent(filepath.Join(dir, "device.json")) {
		return ServerInfo{}, errDenied
	}
	c, err := readServer(dir)
	fresh := errors.Is(err, os.ErrNotExist)
	marker := filepath.Join(dir, "managed")
	if fresh {
		if !absent(marker) && !serverMarker(dir) {
			return ServerInfo{}, errDenied
		}
		c.Device = Device{Server: origin, Platform: nativePlatform(), Seed: make([]byte, ed25519.SeedSize)}
		rand.Read(c.Seed)
	} else if err != nil || c.Active || c.Server != origin {
		return ServerInfo{}, errDenied
	}
	// Invitations grant enrollment only. Never send them to the portal login.
	if !inviteToken.MatchString(secret) {
		if err = withServer(origin, secret, nil); err != nil {
			return ServerInfo{}, err
		}
	}
	path := filepath.Join(dir, markerValue)
	if fresh {
		// Latch enforcement before creating a key. A lost enrollment response is
		// retried with that same key and cannot silently fall back to v1.
		if absent(marker) {
			if err = putServerFile(marker, []byte(markerValue)); err != nil {
				return ServerInfo{}, err
			}
		}
		if err = saveServer(path, c); err != nil {
			return ServerInfo{}, err
		}
	}
	key := c.client().key.Public().(ed25519.PublicKey)
	err = c.update("", map[string]any{"name": name, "platform": c.Platform, "version": "trbook/2", "mode": "server", "signalingVersion": 1, "secret": secret, "publicKey": base64.StdEncoding.EncodeToString(key)})
	if err != nil {
		return ServerInfo{}, err
	}
	return c.info(), saveServer(path, c)
}

func ServerPIN(dir, pin, confirm, current string) error {
	if !sixDigits.MatchString(pin) || pin != confirm || (current != "" && !sixDigits.MatchString(current)) {
		return errors.New("invalid_pin")
	}
	release, err := AcquireServer(dir)
	if err != nil {
		return err
	}
	defer release()
	c, err := readServer(dir)
	if err != nil || c.ID == "" {
		return errStorage
	}
	if err = c.update("/"+c.ID+"/pin", map[string]string{"pin": pin, "confirmation": confirm, "currentPin": current}); err != nil {
		return err
	}
	if !c.PinSet {
		return errProtocol
	}
	return saveServer(filepath.Join(dir, markerValue), c)
}

// The probe has no media factory. Confirmation must occur while this very
// channel is still connected and within one minute of its PIN probe.
func EnableServer(dir string, showURL func(string), confirm func() bool) error {
	release, err := AcquireServer(dir)
	if err != nil {
		return err
	}
	defer release()
	c, err := readServer(dir)
	if err != nil || !c.PinSet || c.Active || showURL == nil || confirm == nil {
		return errDenied
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	online, probed := make(chan struct{}, 1), make(chan time.Time, 1)
	h := signal.Host{Origin: c.Server, DeviceID: c.ID, Key: c.client().key, Online: func() { online <- struct{}{} }, Probed: func() {
		select {
		case probed <- time.Now():
		default:
		}
	}}
	done := make(chan error, 1)
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		err := h.Run(ctx)
		cancel()
		done <- err
	}()
	defer func() {
		cancel()
		<-finished
		clear(h.Key)
	}()
	for {
		select {
		case <-online:
			showURL(c.Server + "/#probe=" + c.PublicID)
		case err := <-done:
			if errors.Is(err, signal.ErrRevoked) {
				return err
			}
			return errOffline
		case at := <-probed:
			if ctx.Err() != nil || time.Since(at) > time.Minute || !confirm() || ctx.Err() != nil || time.Since(at) > time.Minute {
				return errDenied
			}
			c.Active = true
			return saveServer(filepath.Join(dir, markerValue), c)
		}
	}
}
func RevokeServer(dir string) error                { return removeServer(dir, false, false) }
func DisableServer(dir string, offline bool) error { return removeServer(dir, true, offline) }
func removeServer(dir string, disable, offline bool) error {
	release, err := AcquireServer(dir)
	if err != nil {
		return err
	}
	defer release()
	if !serverMarker(dir) || !absent(filepath.Join(dir, "device.json")) {
		return errDenied
	}
	c, err := readServer(dir)
	if err == nil {
		if c.ID == "" {
			err = errStorage
		} else {
			err = c.update("/"+c.ID+"/revoke", struct{}{})
			if err != nil && err.Error() == "device_revoked" {
				err = nil
			}
		}
	}
	if err != nil {
		if !offline || !disable {
			return err
		}
		recovery := fmt.Sprintf("%s local-recovery %s\n", time.Now().UTC().Format(time.RFC3339), c.ID)
		if err = putServerFile(filepath.Join(dir, "recovery-"+rand.Text()+".log"), []byte(recovery)); err != nil {
			return err
		}
	}
	path := filepath.Join(dir, markerValue)
	if !disable {
		// A locally revoked key must never be brought back from a stale v1 copy.
		c.Migration = Migration{}
		c.Active = false
		return saveServer(path, c)
	}
	if err = os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return os.Remove(filepath.Join(dir, "managed"))
}
func saveServer(path string, c serverConfig) error {
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	return putServerFile(path, b)
}
