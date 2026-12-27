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

func TestCertbot(t *testing.T) {
	const name, domain = "npm-42", "turn.example.test"
	src, dst := t.TempDir(), t.TempDir()
	live, archive := filepath.Join(src, "live", name), filepath.Join(src, "archive", name)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.MkdirAll(live, 0700))
	must(os.MkdirAll(archive, 0700))
	now := time.Now()
	issue := func(n string, names ...string) {
		k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		must(err)
		key, err := x509.MarshalECPrivateKey(k)
		must(err)
		c := &x509.Certificate{SerialNumber: big.NewInt(2), DNSNames: names, NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour)}
		der, err := x509.CreateCertificate(rand.Reader, c, c, &k.PublicKey, k)
		must(err)
		must(os.WriteFile(filepath.Join(archive, "fullchain"+n+".pem"), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0600))
		must(os.WriteFile(filepath.Join(archive, "privkey"+n+".pem"), pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: key}), 0600))
	}
	link := func(file, n string) {
		tmp := filepath.Join(live, "next")
		must(os.Symlink("../../archive/"+name+"/"+file+n+".pem", tmp))
		must(os.Rename(tmp, filepath.Join(live, file+".pem")))
	}
	sync := func() error { return syncCertbot(src, name, dst, domain, os.Getgid(), now) }
	issue("1", domain, "book.example.test")
	link("fullchain", "1")
	link("privkey", "1")
	if sync() == nil {
		t.Fatal("shared key accepted")
	}
	issue("2", domain)
	link("fullchain", "2")
	link("privkey", "2")
	must(sync())
	active := filepath.Join(dst, "current")
	previous, err := os.Readlink(active)
	must(err)
	issue("3", domain)
	link("fullchain", "3")
	if sync() == nil {
		t.Fatal("partial renewal accepted")
	}
	if current, err := os.Readlink(active); err != nil || current != previous {
		t.Fatal("active pair lost")
	}
	link("privkey", "3")
	must(sync())
	if current, err := os.Readlink(active); err != nil || current == previous {
		t.Fatal("rotation failed")
	}
}
