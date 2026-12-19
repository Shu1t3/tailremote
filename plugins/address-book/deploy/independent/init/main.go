// Startup validator and local TURN health-check credential generator.
package main

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1" // TURN REST protocol
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const keyFile = "/keys/secret"

var label = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

func domain(s string) bool {
	if len(s) > 253 || !strings.Contains(s, ".") {
		return false
	}
	for _, part := range strings.Split(s, ".") {
		if !label.MatchString(part) {
			return false
		}
	}
	return s[len(s)-1] >= 'a'
}

func validate(get func(string) string) error {
	book, turn := get("BOOK_DOMAIN"), get("TURN_DOMAIN")
	if !domain(book) || !domain(turn) || book == turn {
		return errors.New("BOOK_DOMAIN and TURN_DOMAIN must be distinct lowercase DNS names")
	}
	ip, err := netip.ParseAddr(get("TURN_PUBLIC_IP"))
	if get("LAB_ONLY") == "1" {
		if book != "book.lab.test" || turn != "turn.lab.test" || ip.String() != "10.77.72.12" {
			return errors.New("invalid lab configuration")
		}
	} else {
		if err != nil || !ip.Is4() || !ip.IsGlobalUnicast() || ip.IsPrivate() {
			return errors.New("TURN_PUBLIC_IP must be a public IPv4")
		}
		for _, cidr := range []string{"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4"} {
			if netip.MustParsePrefix(cidr).Contains(ip) {
				return errors.New("reserved TURN_PUBLIC_IP")
			}
		}
	}
	lo, hi := get("TURN_MIN_PORT"), get("TURN_MAX_PORT")
	a, _ := strconv.Atoi(lo)
	b, _ := strconv.Atoi(hi)
	if a < 1024 || b > 65535 || b-a < 3 || b-a >= 1024 || strconv.Itoa(a) != lo || strconv.Itoa(b) != hi {
		return errors.New("expected 4..1024 consecutive UDP relay ports between 1024 and 65535")
	}
	if a <= 3478 && b >= 3478 {
		return errors.New("relay range overlaps TURN listener")
	}
	secret := get("TAILREMOTE_SERVER_SECRET")
	if len(strings.TrimSpace(secret)) < 16 || len(secret) > 1024 {
		return errors.New("server password must contain 16..1024 bytes")
	}
	if s := get("TAILREMOTE_DISABLE_BOOK_CACHE"); s != "0" && s != "1" {
		return errors.New("invalid cache setting")
	}
	return nil
}

func readKey(path string) ([]byte, error) {
	key, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if _, err := hex.DecodeString(string(key)); err != nil || len(key) != 64 {
		return nil, errors.New("invalid TURN secret; restore the private volume")
	}
	return key, nil
}

func provision(path string, group int) error {
	if _, err := readKey(path); errors.Is(err, os.ErrNotExist) {
		raw := make([]byte, 32)
		rand.Read(raw)
		f, err := os.CreateTemp(filepath.Dir(path), ".new-*")
		if err != nil {
			return err
		}
		defer os.Remove(f.Name())
		defer f.Close()
		if _, err = f.WriteString(hex.EncodeToString(raw)); err != nil {
			return err
		}
		if err = f.Sync(); err != nil {
			return err
		}
		if err = os.Link(f.Name(), path); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
	} else if err != nil {
		return err
	}
	if err := os.Chown(path, -1, group); err != nil {
		return err
	}
	return os.Chmod(path, 0440)
}

func main() {
	if filepath.Base(os.Args[0]) == "auth" {
		key, err := readKey(keyFile)
		if err != nil {
			log.Fatal(err)
		}
		ttl := 120
		if len(os.Args) > 1 {
			ttl, err = strconv.Atoi(os.Args[1])
			if len(os.Args) != 2 || err != nil || ttl < 1 || ttl > 120 {
				log.Fatal("expected diagnostic TTL in seconds, 1..120")
			}
		}
		user := fmt.Sprintf("%d:probe-%s", time.Now().Unix()+int64(ttl), rand.Text())
		mac := hmac.New(sha1.New, key)
		mac.Write([]byte(user))
		fmt.Printf("%s\n%s\n", user, base64.StdEncoding.EncodeToString(mac.Sum(nil)))
		return
	}
	if err := validate(os.Getenv); err != nil {
		log.Fatal(err)
	}
	if err := provision(keyFile, 65534); err != nil {
		log.Fatal(err)
	}
	if err := os.Chown("/status", 65534, 65534); err != nil {
		log.Fatal(err)
	}
}
