package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"os"
)

// Each local trial has a fresh trust root. The private key never leaves
// memory. Production check/apply reject the pilot channel even with this key.
func pilot(target, file string) error {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	defer clear(priv)
	key, meta := file+".pilot.pub", file+".pilot.json"
	if err = writeNew(key, pub); err != nil {
		return err
	}
	if err = signedRelease(priv, pilotChannel, target, "1", file, meta); err != nil {
		os.Remove(key)
		return err
	}
	if err = inspectChannel(key, meta, target, pilotChannel); err != nil {
		os.Remove(meta)
		os.Remove(key)
		return err
	}
	fmt.Printf("Pilot public key SHA-256: %x\n", sha256.Sum256(pub))
	return nil
}
