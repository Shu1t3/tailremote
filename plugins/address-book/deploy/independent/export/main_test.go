package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRotation(t *testing.T) {
	const domain = "turn.example.test"
	storage, dest := t.TempDir(), t.TempDir()
	now := time.Now().UTC().Truncate(time.Second)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	install := func(issuer, dns string, offset time.Duration) string {
		t.Helper()
		base := filepath.Join(storage, issuer, domain, domain)
		must(os.MkdirAll(filepath.Dir(base), 0700))
		k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		must(err)
		key, err := x509.MarshalECPrivateKey(k)
		must(err)
		start := now.Add(offset)
		cert := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{dns}, NotBefore: start, NotAfter: start.Add(time.Hour)}
		raw, err := x509.CreateCertificate(rand.Reader, cert, cert, &k.PublicKey, k)
		must(err)
		must(os.WriteFile(base+".crt", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: raw}), 0600))
		must(os.WriteFile(base+".key", pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: key}), 0600))
		return base
	}
	publish := func() error { return syncPair(storage, dest, domain, os.Getgid(), now) }
	current := filepath.Join(dest, "current")
	generation := func() string { target, err := os.Readlink(current); must(err); return target }
	install("expired", domain, -time.Hour)
	install("early", domain, time.Minute)
	install("other", "book.example.test", 0)
	if publish() == nil {
		t.Fatal("published expired, future or wrong-domain certificate")
	}
	old := install("local", domain, -time.Minute)
	must(publish())
	first := generation()
	must(publish())
	if generation() != first {
		t.Fatal("rewrote unchanged certificate")
	}
	next := install("acme", domain, 0)
	must(os.Rename(next+".key", next+".saved"))
	must(os.Rename(old+".key", next+".key"))
	if publish() == nil || generation() != first {
		t.Fatal("accepted mismatched key")
	}
	must(os.Rename(next+".saved", next+".key"))
	must(publish())
	if generation() == first || load(current, "turn", domain, now) == nil {
		t.Fatal("rotation failed")
	}
	files, err := os.ReadDir(current)
	must(err)
	if len(files) != 2 {
		t.Fatal("unexpected files in TURN volume")
	}
	for _, file := range files {
		info, err := file.Info()
		must(err)
		if info.Mode().Perm() != 0440 {
			t.Fatal("unexpected mode")
		}
	}
	if _, err := os.Stat(filepath.Join(dest, first)); !os.IsNotExist(err) {
		t.Fatal("old private key retained")
	}
}
