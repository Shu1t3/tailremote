//go:build !windows && !linux

package native

// Non-target build machines use no persistent credentials.
func (systemVault) store(scope, token string) string { return "" }
func (systemVault) load(scope, handle string) string { return "" }
func (systemVault) remove(scope, handle string)      {}
