// trbook-update is installed separately from the replaceable application.
package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const maxSize = 512 << 20
const validity = 30 * 24 * time.Hour

type release struct {
	Channel, Target, File, SHA256 string
	Sequence, Size, Expires       int64
}
type manifest struct {
	Release   release
	Signature []byte
}

func (r release) bytes() []byte { b, _ := json.Marshal(r); return b }

const updateChannel = "tailremote-book-v1"
const pilotChannel = "tailremote-book-pilot-v1"

func (r release) valid() bool {
	switch r.Target {
	case "server-compose":
		if r.Channel != pilotChannel {
			return false
		}
	case "darwin-arm64", "linux-arm64", "linux-amd64", "windows-amd64":
	default:
		return false
	}
	if (r.Channel != updateChannel && r.Channel != pilotChannel) || r.Sequence < 1 || r.Size < 1 || r.Size > maxSize || len(r.File) > 200 || strings.HasPrefix(r.File, ".") {
		return false
	}
	for _, c := range r.File {
		if !strings.ContainsRune("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789.-_", c) {
			return false
		}
	}
	suffix := ".zip"
	if strings.HasPrefix(r.Target, "linux-") || r.Target == "server-compose" {
		suffix = ".tar.gz"
	}
	return strings.HasSuffix(r.File, suffix) || r.Channel == updateChannel &&
		((r.Target == "windows-amd64" && strings.HasSuffix(r.File, ".msi")) ||
			(r.Target == "darwin-arm64" && strings.HasSuffix(r.File, ".dmg")))
}
func number(s string) (int64, error) {
	v, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil || v < 1 {
		return 0, errors.New("invalid release sequence")
	}
	return v, nil
}
func writeNew(name string, b []byte) error {
	f, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err = f.Write(b); err != nil {
		return err
	}
	return f.Sync()
}
func keys(dir string) error {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	if err = os.Mkdir(dir, 0700); err != nil {
		return err
	}
	if err = writeNew(filepath.Join(dir, "private.key"), priv.Seed()); err != nil {
		return err
	}
	return writeNew(filepath.Join(dir, "public.key"), pub)
}
func sign(seedPath, target, seq, file, output string) error {
	key, err := os.ReadFile(seedPath)
	if err != nil || len(key) != ed25519.SeedSize {
		return errors.New("invalid signing key")
	}
	defer clear(key)
	priv := ed25519.NewKeyFromSeed(key)
	defer clear(priv)
	return signedRelease(priv, updateChannel, target, seq, file, output)
}

func signedRelease(priv ed25519.PrivateKey, channel, target, seq, file, output string) error {
	n, err := number(seq)
	if err != nil {
		return err
	}
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	hash := sha256.New()
	size, err := io.Copy(hash, io.LimitReader(f, maxSize+1))
	if err != nil {
		return err
	}
	r := release{channel, target, filepath.Base(file), hex.EncodeToString(hash.Sum(nil)), n, size, time.Now().Add(validity).Unix()}
	if !r.valid() {
		return errors.New("invalid package or target")
	}
	b, err := json.MarshalIndent(manifest{r, ed25519.Sign(priv, r.bytes())}, "", "  ")
	if err != nil {
		return err
	}
	return writeNew(output, b)
}

func fetch(ctx context.Context, c *http.Client, u *url.URL, w io.Writer, limit int64) error {
	req, err := http.NewRequestWithContext(ctx, "GET", u.String(), nil)
	if err != nil {
		return err
	}
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("update HTTP %d", resp.StatusCode)
	}
	n, err := io.Copy(w, io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return err
	}
	if n > limit {
		return errors.New("response too large")
	}
	return nil
}
func verify(m manifest, key []byte, target string, now time.Time) error {
	return verifyChannel(m, key, target, now, updateChannel)
}
func verifyChannel(m manifest, key []byte, target string, now time.Time, channel string) error {
	r := m.Release
	if r.Channel != channel {
		return errors.New("wrong release channel")
	}
	if len(key) != ed25519.PublicKeySize || !ed25519.Verify(key, r.bytes(), m.Signature) || !r.valid() || r.Target != target || r.Expires <= now.Unix() || r.Expires > now.Add(validity+time.Minute).Unix() {
		return errors.New("invalid, expired or incompatible signed release")
	}
	return nil
}
func check(client *http.Client, raw, keyPath, state, target string, install func(string) error) error {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || !strings.HasSuffix(u.Path, ".json") {
		return errors.New("expected HTTPS manifest URL")
	}
	if !filepath.IsAbs(keyPath) || !filepath.IsAbs(state) {
		return errors.New("absolute key and state paths required")
	}
	key, err := os.ReadFile(keyPath)
	if err != nil {
		return err
	}
	lock := filepath.Join(state, "update.lock")
	if err = os.Mkdir(lock, 0700); err != nil {
		return fmt.Errorf("lock update: %w", err)
	}
	defer func() {
		if !errors.Is(err, errKeepStage) {
			os.RemoveAll(lock)
		}
	}()
	path := filepath.Join(state, "sequence")
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	current, err := number(string(data))
	if err != nil {
		return err
	}
	c := *client
	c.CheckRedirect = releaseRedirect
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	var b strings.Builder
	if err = fetch(ctx, &c, u, &b, 16384); err != nil {
		return err
	}
	var m manifest
	if err = json.Unmarshal([]byte(b.String()), &m); err != nil {
		return err
	}
	if err = verify(m, key, runtime.GOOS+"-"+runtime.GOARCH, time.Now()); err != nil {
		return err
	}
	r := m.Release
	if r.Sequence < current {
		return errors.New("refusing older release")
	}
	if r.Sequence == current {
		fmt.Println("Up to date", current)
		return nil
	}
	archive := filepath.Join(lock, r.File)
	f, err := os.OpenFile(archive, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	h := sha256.New()
	err = fetch(ctx, &c, u.ResolveReference(&url.URL{Path: r.File}), io.MultiWriter(f, h), r.Size)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	info, err := os.Stat(archive)
	if err != nil || info.Size() != r.Size || hex.EncodeToString(h.Sum(nil)) != r.SHA256 {
		return errors.New("package integrity check failed")
	}
	fmt.Println("Verified", r.Target, r.Sequence, r.File)
	if install == nil {
		return nil
	}
	if !filepath.IsAbs(target) {
		return errors.New("absolute installation path required")
	}
	next := filepath.Join(lock, "sequence")
	if err = writeNew(next, []byte(fmt.Sprintln(r.Sequence))); err != nil {
		return err
	}
	if err = install(archive); err != nil {
		return err
	}
	if err = os.Rename(next, path); err != nil {
		return fmt.Errorf("installed, failed to record sequence %d: %w", r.Sequence, err)
	}
	return nil
}

// Inspect a downloaded archive without installing it or changing update state.
func inspect(pub, meta, target string) error {
	return inspectChannel(pub, meta, target, updateChannel)
}
func inspectChannel(pub, meta, target, channel string) error {
	key, err := os.ReadFile(pub)
	if err != nil {
		return err
	}
	b, err := os.ReadFile(meta)
	if err != nil {
		return err
	}
	var m manifest
	if err = json.Unmarshal(b, &m); err != nil {
		return err
	}
	if err = verifyChannel(m, key, target, time.Now(), channel); err != nil {
		return err
	}
	r := m.Release
	file, err := os.Open(filepath.Join(filepath.Dir(meta), r.File))
	if err != nil {
		return err
	}
	defer file.Close()
	hash := sha256.New()
	size, err := io.Copy(hash, io.LimitReader(file, r.Size+1))
	if err != nil {
		return err
	}
	if size != r.Size || hex.EncodeToString(hash.Sum(nil)) != r.SHA256 {
		return errors.New("package integrity check failed")
	}
	fmt.Println("Verified", target, r.Sequence, r.File)
	return nil
}

func apply(archive, target string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	dir := filepath.Dir(exe)
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command(filepath.Join(os.Getenv("ProgramFiles"), "PowerShell", "7", "pwsh.exe"), "-NoProfile", "-NonInteractive", "-File", filepath.Join(dir, "apply-windows.ps1"), archive, target)
	case "darwin":
		cmd = exec.Command(filepath.Join(dir, "apply-macos.sh"), archive, target)
	case "linux":
		cmd = exec.Command(filepath.Join(dir, "apply-linux.sh"), archive, target)
	default:
		return errors.New("unsupported OS")
	}
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	return cmd.Run()
}
func run(a []string) error {
	switch {
	case len(a) == 1 && a[0] == "github":
		return githubUpdate()
	case len(a) == 4 && a[0] == "verify-pilot":
		return inspectChannel(a[1], a[2], a[3], pilotChannel)
	case len(a) == 3 && a[0] == "pilot":
		return pilot(a[1], a[2])
	case len(a) == 4 && a[0] == "verify":
		return inspect(a[1], a[2], a[3])
	case len(a) == 2 && a[0] == "keygen":
		return keys(a[1])
	case len(a) == 6 && a[0] == "sign":
		return sign(a[1], a[2], a[3], a[4], a[5])
	case len(a) == 4 && a[0] == "check":
		return check(http.DefaultClient, a[1], a[2], a[3], "", nil)
	case len(a) == 5 && a[0] == "apply":
		return check(http.DefaultClient, a[1], a[2], a[3], a[4], func(archive string) error { return apply(archive, a[4]) })
	}
	return errors.New("usage: trbook-update pilot TARGET PACKAGE | verify-pilot PUBLIC MANIFEST TARGET | keygen DIR | sign PRIVATE TARGET SEQUENCE PACKAGE OUTPUT | verify PUBLIC MANIFEST TARGET | check URL PUBLIC STATE | apply URL PUBLIC STATE INSTALL")
}
func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
