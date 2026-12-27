// Publish only a validated TURN pair from read-only Caddy or Certbot storage.
package main

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type pair struct {
	cert, key []byte
	leaf      *x509.Certificate
}

func load(dir, base, domain string, now time.Time) *pair {
	return readPair(dir, base+".crt", base+".key", domain, now)
}

func readPair(dir, certPath, keyPath, domain string, now time.Time) *pair {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil
	}
	defer root.Close()
	cert, err := root.ReadFile(certPath)
	if err != nil {
		return nil
	}
	key, err := root.ReadFile(keyPath)
	if err != nil {
		return nil
	}
	parsed, err := tls.X509KeyPair(cert, key)
	if err != nil {
		return nil
	}
	leaf := parsed.Leaf
	if leaf == nil || leaf.IsCA || now.Before(leaf.NotBefore) || !now.Before(leaf.NotAfter) || leaf.VerifyHostname(domain) != nil {
		return nil
	}
	return &pair{cert, key, leaf}
}

// A partial renewal must never replace a usable pair. Search all issuers
// because Caddy may switch ACME providers during renewal.
func syncPair(storage, dest, domain string, group int, now time.Time) error {
	issuers, err := os.ReadDir(storage)
	if err != nil {
		return err
	}
	var best *pair
	for _, issuer := range issuers {
		if !issuer.IsDir() {
			continue
		}
		p := load(filepath.Join(storage, issuer.Name()), filepath.Join(domain, domain), domain, now)
		if p != nil && (best == nil || p.leaf.NotBefore.After(best.leaf.NotBefore) || (p.leaf.NotBefore.Equal(best.leaf.NotBefore) && p.leaf.NotAfter.After(best.leaf.NotAfter))) {
			best = p
		}
	}
	return publish(best, dest, domain, group, now)
}

// Certbot replaces relative links in live/<name> after renewal. Only this
// lineage and its archive are mounted below storage, never the entire volume.
func syncCertbot(storage, name, dest, domain string, group int, now time.Time) error {
	if !strings.HasPrefix(name, "npm-") || strings.ContainsAny(name, "/\\") {
		return errors.New("invalid NPM certificate name")
	}
	live := filepath.Join("live", name)
	p := readPair(storage, filepath.Join(live, "fullchain.pem"), filepath.Join(live, "privkey.pem"), domain, now)
	if p != nil && (len(p.leaf.DNSNames) != 1 || p.leaf.DNSNames[0] != domain || len(p.leaf.IPAddresses) != 0) {
		return errors.New("expected a dedicated TURN certificate")
	}
	return publish(p, dest, domain, group, now)
}

func publish(best *pair, dest, domain string, group int, now time.Time) error {
	if best == nil {
		return errors.New("waiting for valid TURN certificate")
	}
	current := filepath.Join(dest, "current")
	active := load(current, "turn", domain, now)
	if active != nil && bytes.Equal(active.cert, best.cert) && bytes.Equal(active.key, best.key) {
		return nil
	}
	dir, err := os.MkdirTemp(dest, "pair-")
	if err != nil {
		return err
	}
	published := false
	defer func() {
		if !published {
			os.RemoveAll(dir)
		}
	}()
	for name, data := range map[string][]byte{"turn.crt": best.cert, "turn.key": best.key} {
		file := filepath.Join(dir, name)
		if err := os.WriteFile(file, data, 0440); err != nil {
			return err
		}
		if err := os.Chown(file, -1, group); err != nil {
			return err
		}
	}
	if err := os.Chown(dir, -1, group); err != nil {
		return err
	}
	if err := os.Chmod(dir, 0750); err != nil {
		return err
	}
	next := filepath.Join(dest, ".next")
	if err := os.Remove(next); err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := os.Symlink(filepath.Base(dir), next); err != nil {
		return err
	}
	if err := os.Rename(next, current); err != nil {
		return err
	}
	published = true
	log.Print("TURN certificate published")
	// Remove retired generations, including leftovers from interrupted writes.
	entries, err := os.ReadDir(dest)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.IsDir() && strings.HasPrefix(entry.Name(), "pair-") && entry.Name() != filepath.Base(dir) {
			if err := os.RemoveAll(filepath.Join(dest, entry.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}

func main() {
	domain := os.Getenv("TURN_DOMAIN")
	if domain == "" || strings.ContainsAny(domain, "/\\") || strings.Contains(domain, "..") || domain == "." {
		log.Fatal("invalid TURN_DOMAIN")
	}
	if len(os.Args) > 1 {
		if len(os.Args) != 2 || os.Args[1] != "healthcheck" || load("/tls/current", "turn", domain, time.Now()) == nil {
			os.Exit(1)
		}
		return
	}
	waiting := false
	for {
		var err error
		if name := os.Getenv("NPM_TURN_CERT"); name != "" {
			err = syncCertbot("/npm", name, "/tls", domain, 65534, time.Now())
		} else {
			err = syncPair("/data/caddy/certificates", "/tls", domain, 65534, time.Now())
		}
		if err != nil && !waiting {
			log.Print("TURN certificate unavailable, retrying")
		}
		waiting = err != nil
		time.Sleep(10 * time.Second)
	}
}
