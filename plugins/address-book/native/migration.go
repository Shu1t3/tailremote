package native

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

// Keep the previous origin with the protected key. The server-v2 file itself
// blocks the old host while the empty v1 marker is being replaced or restored.
type Migration struct {
	From, To string
	Pending  bool
}

func legacyDevice(dir string) (Device, error) {
	path := filepath.Join(dir, "device.json")
	if checkServerFile(path) != nil {
		return Device{}, errStorage
	}
	d, err := Load(dir)
	if err != nil || d.Platform != nativePlatform() || d.PublicID != "" {
		return Device{}, errStorage
	}
	return d, nil
}

func migrationState(dir string) (serverConfig, error) {
	marker := filepath.Join(dir, "managed")
	if checkServerFile(marker) != nil {
		return serverConfig{}, errStorage
	}
	data, err := os.ReadFile(marker)
	if err != nil || (len(data) != 0 && string(data) != markerValue) {
		return serverConfig{}, errStorage
	}
	c, err := readConfig(dir)
	if errors.Is(err, os.ErrNotExist) && len(data) == 0 {
		d, err := legacyDevice(dir)
		if err != nil {
			return serverConfig{}, err
		}
		return serverConfig{Device: d, Migration: Migration{From: d.Server, Pending: true}}, nil
	}
	if err != nil {
		return serverConfig{}, err
	}
	if c.From == "" || c.To != c.Server || c.ID == "" {
		return serverConfig{}, errDenied
	}
	if !absent(filepath.Join(dir, "device.json")) {
		old, err := legacyDevice(dir)
		if err != nil || old.ID != c.ID || old.Server != c.From || !bytes.Equal(old.Seed, c.Seed) {
			return serverConfig{}, errStorage
		}
	}
	return c, nil
}

func MigrationState(dir string) (Migration, error) {
	c, err := migrationState(dir)
	return c.Migration, err
}

// Transition confirms the exact origins shown by the UI before authenticating.
// Replaying /mode after a lost response is idempotent on the server.
func Transition(dir, target, secret string, rollback bool, confirm func(Migration) bool) error {
	release, err := AcquireServer(dir)
	if err != nil {
		return err
	}
	defer release()
	c, err := migrationState(dir)
	if err != nil {
		return err
	}
	if rollback {
		if c.To == "" {
			return errDenied
		}
	} else {
		origin, err := Origin(target)
		if err != nil || !c.Pending || (c.To != "" && c.To != origin) {
			return errInvalid
		}
		c.To = origin
	}
	if secret == "" || confirm == nil || !confirm(c.Migration) {
		return errDenied
	}
	if rollback {
		return restoreLegacy(dir, c, secret)
	}
	c.Server = c.To
	err = withServer(c.Server, secret, func(a api) error {
		var list struct {
			Devices []struct {
				ID, PublicID, Platform, Mode string
				Revoked, PinSet              bool
			}
		}
		if _, err := a.wire("GET", "/api/v2/devices", nil, &list); err != nil {
			return err
		}
		for _, d := range list.Devices {
			if d.ID != c.ID {
				continue
			}
			if d.Platform != nativePlatform() || !d.PinSet || d.Revoked || !publicID.MatchString(d.PublicID) {
				return errDenied
			}
			if c.PublicID == "" {
				if d.Mode != "tailscale" {
					return errDenied
				}
				c.PublicID = d.PublicID
			} else if c.PublicID != d.PublicID || (d.Mode != "tailscale" && d.Mode != "server") {
				return errDenied
			}
			return nil
		}
		return errDenied
	})
	if err != nil {
		return err
	}
	path := filepath.Join(dir, markerValue)
	if err = saveServer(path, c); err != nil {
		return err
	}
	// Remove the credential used by pre-v2 builds before issuing /mode.
	if err = os.Remove(filepath.Join(dir, "device.json")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err = putServerFile(filepath.Join(dir, "managed"), []byte(markerValue)); err != nil {
		return err
	}
	err = c.update("/"+c.ID+"/mode", map[string]any{"publicId": c.PublicID, "mode": "server", "signalingVersion": 1, "secret": secret})
	if err != nil {
		return err
	}
	if !c.PinSet {
		return errDenied
	}
	c.Pending = false
	return saveServer(path, c)
}

// Only a restored v1 registration with the original ID, signing key, approved
// Tailnet address and PIN can be reactivated. No automatic fallback.
func restoreLegacy(dir string, c serverConfig, secret string) error {
	d := c.Device
	d.Server, d.PublicID = c.From, ""
	a := api{server: d.Server}
	auth, err := a.request("POST", "auth", map[string]string{"secret": secret}, nil)
	if err != nil {
		return err
	}
	if !validID.MatchString(auth.token) {
		return errDenied
	}
	a.token = auth.token
	defer a.request("DELETE", "sessions/current", nil, nil)
	var list struct{ Devices []Report }
	if _, err = a.request("GET", "devices", nil, &list); err != nil {
		return err
	}
	for _, r := range list.Devices {
		if r.ID != d.ID || r.Revoked || !r.PinSet || r.PendingHost != "" {
			continue
		}
		e := Endpoint{"https", r.Host, r.Port}
		if _, err = Tailnet(e.URL()); err != nil {
			return err
		}
		check, err := d.Heartbeat(e, "trbook/1")
		if err != nil {
			return err
		}
		if !check.PinSet || check.Host != e.Host || check.Port != e.Port || check.PendingHost != "" {
			return errDenied
		}
		c.Active = false
		if err = saveServer(filepath.Join(dir, markerValue), c); err != nil {
			return err
		}
		if err = putServerFile(filepath.Join(dir, "managed"), nil); err != nil {
			return err
		}
		raw, err := json.Marshal(d)
		if err != nil {
			return err
		}
		if err = putServerFile(filepath.Join(dir, "device.json"), raw); err != nil {
			return err
		}
		return os.Remove(filepath.Join(dir, markerValue))
	}
	return errDenied
}
