package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
)

// Keep this local to the administrator. Never include event payloads, names,
// host addresses, registration identifiers or credential material.
type report struct {
	ServerRegistrations int    `json:"serverRegistrations"`
	RelayStatus         string `json:"relayStatus,omitempty"`
	ViewerAssets        bool   `json:"viewerAssets,omitempty"`
	API                 string `json:"api"`
	Schema              int    `json:"schema"`
	Timestamp           int64  `json:"timestamp"`
	LoginFailures       int    `json:"loginFailures24h"`
	InvalidPINs         int    `json:"invalidPins24h"`
	Registered          int    `json:"registered"`
	Stale               int    `json:"staleRegistrations"`
	ActiveLeases        int    `json:"activeLeases"`
}

func diagnostics(ctx context.Context, db *sql.DB, now int64, out io.Writer) error {
	_, viewerErr := portal.ReadFile("portal/viewer/index.html")
	r := report{API: "1.4.0", Timestamp: now, RelayStatus: relayStatus(os.Getenv("TAILREMOTE_TURN_STATUS"), now), ViewerAssets: viewerErr == nil}
	// A single SQLite statement gives consistent counts while the host is live.
	err := db.QueryRowContext(ctx, `
 SELECT (SELECT user_version FROM pragma_user_version),
 (SELECT count(*) FROM audit_events WHERE kind='login_failed' AND created_at>?1 AND created_at<=?2),
 (SELECT count(*) FROM audit_events WHERE kind='access_invalid_pin' AND created_at>?1 AND created_at<=?2),
 (SELECT count(*) FROM devices WHERE revoked=0),
 (SELECT count(*) FROM devices WHERE revoked=0 AND mode='server'),
 (SELECT count(*) FROM devices WHERE revoked=0 AND mode='tailscale' AND (last_seen=0 OR last_seen<=?3)),
 (SELECT count(*) FROM access_requests WHERE lease_id IS NOT NULL AND expires_at>?2)
 `, now-24*60*60, now, now-heartbeatTTL).Scan(&r.Schema, &r.LoginFailures, &r.InvalidPINs, &r.Registered, &r.ServerRegistrations, &r.Stale, &r.ActiveLeases)
	if err != nil {
		return fmt.Errorf("diagnostics: %w", err)
	}
	return json.NewEncoder(out).Encode(r)
}

// A crashed relay cannot remove its health marker. Never accept a stale sample.
func relayStatus(file string, now int64) string {
	if file == "" {
		return ""
	}
	if info, err := os.Lstat(file); err != nil || !info.Mode().IsRegular() || info.Size() > 32 {
		return "degraded"
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return "degraded"
	}
	at, err := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64)
	if err != nil || at > now || at <= now-90 {
		return "degraded"
	}
	return "ready"
}
