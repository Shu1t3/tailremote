package main

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"regexp"
)

const (
	devicesV2        = "/api/v2/devices"
	legacyMode       = "tailscale"
	serverMode       = "server"
	signalingVersion = 1
)

var publicIDPattern = regexp.MustCompile(`^[0-9]{12}$`)

// Separate input keeps endpoint fields out of signed server registrations and
// prevents legacy clients from switching mode by retrying an enrollment.
type serverEnrollment struct {
	Name      string `json:"name"`
	Platform  string `json:"platform"`
	Version   string `json:"version"`
	PublicKey string `json:"publicKey"`
	Secret    string `json:"secret"`
	Mode      string `json:"mode"`
	Signaling int    `json:"signalingVersion"`
}

type modeChange struct {
	PublicID  string `json:"publicId"`
	Mode      string `json:"mode"`
	Signaling int    `json:"signalingVersion"`
	Secret    string `json:"secret"`
}

func checkServerMode(mode string, version int) error {
	if mode != serverMode {
		return problem(400, "invalid_mode")
	}
	if version != signalingVersion {
		return problem(409, "unsupported_version")
	}
	return nil
}

// HTTP registration is not proof of an authorized, live signaling connection.
type deviceV2 struct {
	ID       string `json:"id"`
	PublicID string `json:"publicId"`
	Mode     string `json:"mode"`
	State    string `json:"state"`
	Name     string `json:"name"`
	Platform string `json:"platform"`
	Version  string `json:"version"`
	PINSet   bool   `json:"pinSet"`
	Revoked  bool   `json:"revoked"`
}

const deviceV2SQL = "SELECT id,public_id,mode,name,platform,version,pin_hash IS NOT NULL,revoked FROM devices"

func scanV2(row interface{ Scan(...any) error }) (deviceV2, error) {
	var d deviceV2
	err := row.Scan(&d.ID, &d.PublicID, &d.Mode, &d.Name, &d.Platform, &d.Version, &d.PINSet, &d.Revoked)
	switch {
	case d.Revoked:
		d.State = "revoked"
	case !d.PINSet:
		d.State = "pin_required"
	case d.Mode == serverMode:
		d.State = "control_disabled"
	default:
		d.State = "registered"
	}
	return d, err
}

func (a *api) readDevicesV2(w http.ResponseWriter, r *http.Request, publicID string) {
	ctx := r.Context()
	if publicID != "" {
		d, err := scanV2(a.db.QueryRowContext(ctx, deviceV2SQL+" WHERE public_id=?", publicID))
		if errors.Is(err, sql.ErrNoRows) {
			fail(w, 404, "not_found")
			return
		}
		if err != nil {
			unavailable(w)
			return
		}
		one := []deviceV2{d}
		a.signalStates(one)
		reply(w, 200, one[0])
		return
	}
	rows, err := a.db.QueryContext(ctx, deviceV2SQL+" ORDER BY name,id")
	if err != nil {
		unavailable(w)
		return
	}
	defer rows.Close()
	devices := []deviceV2{}
	for rows.Next() {
		d, err := scanV2(rows)
		if err != nil {
			unavailable(w)
			return
		}
		devices = append(devices, d)
	}
	if rows.Err() != nil {
		unavailable(w)
		return
	}
	rows.Close()
	a.signalStates(devices)
	reply(w, 200, map[string]any{"devices": devices})
}

// Only a signed, explicit switch can remove the legacy endpoint. The trigger
// invalidates legacy grants and the book journal records each changed link.
func switchToServer(ctx context.Context, tx *sql.Tx, id, publicID string, now int64) error {
	var mode, actual string
	if err := tx.QueryRowContext(ctx, "SELECT mode,public_id FROM devices WHERE id=?", id).Scan(&mode, &actual); err != nil {
		return err
	}
	if actual != publicID {
		return problem(409, "identity_mismatch")
	}
	if mode == serverMode {
		return nil
	}
	if mode != legacyMode {
		return problem(409, "mode_conflict")
	}
	if _, err := tx.ExecContext(ctx, `UPDATE devices SET mode='server',host=NULL,port=NULL,
 pending_host='',pending_port=0,last_seen=0 WHERE id=?`, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE book_items SET version=version+1,
 details=json_set(json_remove(details,'$.host','$.port','$.scheme'),'$.publicId',?)
 WHERE kind='entries' AND json_extract(details,'$.deviceId')=?`, publicID, id); err != nil {
		return err
	}
	if err := trimChanges(ctx, tx); err != nil {
		return err
	}
	return deviceEvent(ctx, tx, id, "mode_changed", now)
}
