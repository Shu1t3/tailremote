package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
)

// Keep this local to the administrator. Never include event payloads, names,
// host addresses, registration identifiers or credential material.
type report struct {
	API           string `json:"api"`
	Schema        int    `json:"schema"`
	Timestamp     int64  `json:"timestamp"`
	LoginFailures int    `json:"loginFailures24h"`
	InvalidPINs   int    `json:"invalidPins24h"`
	Registered    int    `json:"registered"`
	Stale         int    `json:"staleRegistrations"`
	ActiveLeases  int    `json:"activeLeases"`
}

func diagnostics(ctx context.Context, db *sql.DB, now int64, out io.Writer) error {
	r := report{API: "1.4.0", Timestamp: now}
	// A single SQLite statement gives consistent counts while the host is live.
	err := db.QueryRowContext(ctx, `
 SELECT (SELECT user_version FROM pragma_user_version),
 (SELECT count(*) FROM audit_events WHERE kind='login_failed' AND created_at>?1 AND created_at<=?2),
 (SELECT count(*) FROM audit_events WHERE kind='access_invalid_pin' AND created_at>?1 AND created_at<=?2),
 (SELECT count(*) FROM devices WHERE revoked=0),
 (SELECT count(*) FROM devices WHERE revoked=0 AND (last_seen=0 OR last_seen<=?3)),
 (SELECT count(*) FROM access_requests WHERE lease_id IS NOT NULL AND expires_at>?2)
 `, now-24*60*60, now, now-heartbeatTTL).Scan(&r.Schema, &r.LoginFailures, &r.InvalidPINs, &r.Registered, &r.Stale, &r.ActiveLeases)
	if err != nil {
		return fmt.Errorf("diagnostics: %w", err)
	}
	return json.NewEncoder(out).Encode(r)
}
