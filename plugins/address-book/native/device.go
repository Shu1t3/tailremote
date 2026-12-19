package native

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"time"
)

type Device struct {
	Server, ID, Platform string
	PublicID             string `json:",omitempty"`
	Seed                 []byte
}
type Report struct {
	ID, Host, PendingHost string
	Port                  int
	PinSet, Revoked       bool
}

func Load(dir string) (Device, error) {
	var d Device
	if read(filepath.Join(dir, "device.json"), &d) != nil || len(d.Seed) != ed25519.SeedSize || !validID.MatchString(d.ID) {
		return Device{}, errStorage
	}
	if origin, err := Origin(d.Server); err != nil || origin != d.Server {
		return Device{}, errInvalid
	}
	return d, nil
}
func (d Device) client() api { return api{server: d.Server, key: ed25519.NewKeyFromSeed(d.Seed)} }
func (d Device) post(action string, body, out any) (response, error) {
	return d.client().request("POST", "devices/"+d.ID+"/"+action, body, out)
}
func (d Device) Heartbeat(e Endpoint, version string) (Report, error) {
	var state Report
	_, err := d.post("heartbeat", map[string]any{"host": e.Host, "port": e.Port, "version": version}, &state)
	if err == nil && (state.ID != d.ID || state.Revoked) {
		return state, errDenied
	}
	return state, err
}
func (d Device) PIN(pin, confirm, current string) error {
	var report Report
	_, err := d.post("pin", map[string]string{"pin": pin, "confirmation": confirm, "currentPin": current}, &report)
	if err == nil && (!report.PinSet || report.ID != d.ID) {
		return errDenied
	}
	return err
}
func (d Device) Revoke() error {
	var report Report
	_, err := d.post("revoke", struct{}{}, &report)
	if err != nil && err.Error() == "device_revoked" {
		return nil
	}
	if err == nil && (!report.Revoked || report.ID != d.ID) {
		return errDenied
	}
	return err
}

func Register(dir, server, platform, name, version, secret string, e Endpoint) (Device, Report, error) {
	var d Device
	var state Report
	origin, err := Origin(server)
	if err != nil {
		return d, state, err
	}
	if _, err = Tailnet(e.URL()); err != nil {
		return d, state, err
	}
	a := api{server: origin}
	var session struct{ ExpiresAt int64 }
	auth, err := a.request("POST", "auth", map[string]string{"secret": secret}, &session)
	if err != nil {
		return d, state, err
	}
	if auth.token == "" || session.ExpiresAt <= time.Now().Unix() {
		return d, state, errProtocol
	}
	a.token = auth.token
	defer a.request("DELETE", "sessions/current", nil, nil)
	var caps struct {
		ManagedAccess int
		Platforms     []string
	}
	meta, err := a.request("GET", "capabilities", nil, &caps)
	if meta.status == 404 {
		return d, state, errUpgrade
	}
	if err != nil {
		return d, state, err
	}
	if caps.ManagedAccess != 1 || !slices.Contains(caps.Platforms, platform) {
		return d, state, errUpgrade
	}
	path := filepath.Join(dir, "device.json")
	if err = read(path, &d); errors.Is(err, os.ErrNotExist) {
		d = Device{Server: origin, Platform: platform, Seed: make([]byte, ed25519.SeedSize)}
		rand.Read(d.Seed)
		if err = save(path, d); err != nil {
			return d, state, err
		}
	} else if err != nil || d.Server != origin || d.Platform != platform || len(d.Seed) != ed25519.SeedSize {
		return d, state, errStorage
	}
	key := d.client().key.Public().(ed25519.PublicKey)
	_, err = d.client().request("POST", "devices", map[string]any{
		"host": e.Host, "port": e.Port, "name": name, "platform": platform, "version": version,
		"secret": secret, "publicKey": base64.StdEncoding.EncodeToString(key),
	}, &state)
	if err != nil {
		return d, state, err
	}
	if !validID.MatchString(state.ID) || state.Revoked || (d.ID != "" && state.ID != d.ID) {
		return d, state, errDenied
	}
	d.ID = state.ID
	return d, state, save(path, d)
}

func (d Device) EndTest(lease string) error {
	_, err := d.post("end", map[string]string{"leaseId": lease, "reason": "test"}, nil)
	return err
}
