package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"net/http"
	"sync"
)

const invitationsPath = "/api/v2/invitations"
const invitationTTL = 600

// Invitations are deliberately ephemeral. A restart or restoring a backup
// cannot resurrect an invitation, and the token never enters the database.
type invitations struct {
	mu      sync.Mutex
	pending map[[32]byte]session
}

func (i *invitations) issue(s session, now int64) (string, int64) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.pending == nil {
		i.pending = make(map[[32]byte]session)
	}
	for hash, entry := range i.pending {
		if entry.Expires <= now {
			delete(i.pending, hash)
		}
	}
	if len(i.pending) >= 512 {
		return "", 0
	}
	var raw [32]byte
	rand.Read(raw[:])
	token := "tr1_" + base64.RawURLEncoding.EncodeToString(raw[:])
	s.Expires = min(s.Expires, now+invitationTTL)
	i.pending[sha256.Sum256([]byte(token))] = s
	return token, s.Expires
}

func (a *api) createInvitation(w http.ResponseWriter, r *http.Request, s session, now int64) {
	if r.ContentLength != 0 {
		fail(w, 400, "invalid_body")
		return
	}
	token, expires := a.invitations.issue(s, now)
	if token == "" {
		fail(w, 429, "rate_limited")
		return
	}
	reply(w, 201, map[string]any{"token": token, "expiresAt": expires})
}

// Reject unknown tokens before recording a device nonce. Only a verified
// signature can claim an invitation. The second lookup and deletion are atomic.
func (i *invitations) lookup(token string, now int64, claim bool) string {
	i.mu.Lock()
	defer i.mu.Unlock()
	hash := sha256.Sum256([]byte(token))
	entry, ok := i.pending[hash]
	if !ok || entry.Expires <= now {
		return ""
	}
	if claim {
		delete(i.pending, hash)
	}
	return entry.ID
}

func (i *invitations) claim(ctx context.Context, tx *sql.Tx, token string, now int64) error {
	issuer := i.lookup(token, now, true)
	if issuer == "" {
		return problem(401, "unauthorized")
	}
	// Re-check the issuer in the same transaction as the device insertion.
	var active int
	err := tx.QueryRowContext(ctx, "SELECT 1 FROM sessions WHERE id=? AND expires_at>?", issuer, now).Scan(&active)
	if errors.Is(err, sql.ErrNoRows) {
		return problem(401, "unauthorized")
	}
	return err
}
