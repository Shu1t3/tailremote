package native

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/json"
)

// Only a platform-protected handle is persisted. Without a working vault
// sessions and offline reads are limited to the running panel.
type vault interface {
	store(scope, token string) string
	load(scope, handle string) string
	remove(scope, handle string)
}

var credentials vault = systemVault{}

type systemVault struct{}

func (p *panel) scope() string { return p.dir + "\n" + p.Server }
func (p *panel) cacheCipher() (cipher.AEAD, error) {
	key := sha256.Sum256([]byte("TailRemote book cache v1\n" + p.Token))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}
func (p *panel) writeCache() error {
	if p.Handle == "" {
		return errStorage
	}
	aead, err := p.cacheCipher()
	if err != nil {
		return err
	}
	raw, err := json.Marshal(p.snapshot)
	if err != nil {
		return err
	}
	return save(p.file("cache"), aead.Seal(nil, nil, raw, []byte(p.scope())))
}
func (p *panel) readCache(out *snapshot) error {
	var blob []byte
	if err := read(p.file("cache"), &blob); err != nil {
		return err
	}
	aead, err := p.cacheCipher()
	if err != nil {
		return err
	}
	data, err := aead.Open(nil, nil, blob, []byte(p.scope()))
	if err != nil {
		return err
	}
	return json.Unmarshal(data, out)
}
