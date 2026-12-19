package native

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// Absolute path, bounded wait, and stdin only for the session secret.
func keyring(action, scope, handle, token string) string {
	if !validID.MatchString(handle) {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	args := []string{action}
	if action == "store" {
		args = append(args, "--label=TailRemote address book")
	}
	args = append(args, "application", "TailRemote", "profile", fmt.Sprintf("%x", sha256.Sum256([]byte(scope))), "session", handle)
	cmd := exec.CommandContext(ctx, "/usr/bin/secret-tool", args...)
	cmd.Stdin = strings.NewReader(token)
	output, err := cmd.Output()
	if err != nil {
		return ""
	}
	if action == "store" {
		return handle
	}
	return strings.TrimSpace(string(output))
}
func (systemVault) store(scope, token string) string {
	return keyring("store", scope, rand.Text(), token)
}
func (systemVault) load(scope, handle string) string { return keyring("lookup", scope, handle, "") }
func (systemVault) remove(scope, handle string)      { keyring("clear", scope, handle, "") }
