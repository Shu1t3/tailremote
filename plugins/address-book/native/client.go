// Package native implements the optional Windows and Linux address-book protocol.
package native

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const cookieName = "__Host-tr-session"

var (
	errOffline  = errors.New("unavailable")
	errDenied   = errors.New("access_denied")
	errLogin    = errors.New("login_required")
	errInvalid  = errors.New("invalid_address")
	errProtocol = errors.New("invalid_response")
	errUpgrade  = errors.New("upgrade_server")
	errStorage  = errors.New("storage_error")
	validID     = regexp.MustCompile("^[A-Za-z0-9_-]{1,128}$")
	label       = regexp.MustCompile("^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$")
	numeric     = regexp.MustCompile("(?i)^(0x[a-f0-9]*|[0-9]+)$")
)

func validHost(host string) bool {
	if ip, err := netip.ParseAddr(host); err == nil {
		return ip.Zone() == ""
	}
	parts := strings.Split(host, ".")
	if len(host) > 253 || numeric.MatchString(parts[len(parts)-1]) {
		return false
	}
	for _, part := range parts {
		if !label.MatchString(part) {
			return false
		}
	}
	return true
}

type Endpoint struct {
	Scheme, Host string
	Port         int
}

func (e Endpoint) URL() string {
	if (e.Scheme != "https" && e.Scheme != "http") || !validHost(e.Host) || e.Port < 1 || e.Port > 65535 {
		return ""
	}
	return e.Scheme + "://" + net.JoinHostPort(e.Host, strconv.Itoa(e.Port))
}
func Parse(raw string) (Endpoint, error) {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Opaque != "" || u.RawPath != "" || (u.Path != "" && u.Path != "/") || strings.ContainsAny(raw, "?#%") || strings.HasSuffix(u.Host, ":") {
		return Endpoint{}, errInvalid
	}
	e := Endpoint{u.Scheme, strings.ToLower(u.Hostname()), 443}
	if e.Scheme == "http" {
		e.Port = 80
	}
	if u.Port() != "" {
		e.Port, _ = strconv.Atoi(u.Port())
	}
	if e.URL() == "" {
		return Endpoint{}, errInvalid
	}
	return e, nil
}
func Origin(raw string) (string, error) {
	e, err := Parse(raw)
	if err != nil || e.Scheme != "https" {
		return "", errInvalid
	}
	return strings.TrimSuffix(e.URL(), ":443"), nil
}
func Tailnet(raw string) (Endpoint, error) {
	e, err := Parse(raw)
	if err != nil || e.Scheme != "https" || !strings.HasSuffix(e.Host, ".ts.net") {
		return Endpoint{}, errInvalid
	}
	return e, nil
}

type api struct {
	server, token string
	key           ed25519.PrivateKey
}
type response struct {
	status int
	token  string
	ttl    int64
}

var transport = &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func (a api) request(method, path string, input, out any) (response, error) {
	return a.wire(method, "/api/v1/"+path, input, out)
}
func (a api) wire(method, path string, input, out any) (response, error) {
	var meta response
	var body []byte
	var err error
	if input != nil {
		body, err = json.Marshal(input)
		if err != nil {
			return meta, errProtocol
		}
	}

	req, err := http.NewRequest(method, a.server+path, bytes.NewReader(body))
	if err != nil {
		return meta, errInvalid
	}
	req.Header.Set("Origin", a.server)
	if a.token != "" {
		req.AddCookie(&http.Cookie{Name: cookieName, Value: a.token})
	}
	if input != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if a.key != nil {
		stamp, nonce := strconv.FormatInt(time.Now().Unix(), 10), rand.Text()
		data := append([]byte(method+"\n"+path+"\n"+stamp+"\n"+nonce+"\n"), body...)
		req.Header.Set("X-Device-Time", stamp)
		req.Header.Set("X-Device-Nonce", nonce)
		req.Header.Set("X-Device-Signature", base64.StdEncoding.EncodeToString(ed25519.Sign(a.key, data)))
	}
	res, err := transport.Do(req)
	if err != nil {
		return meta, errOffline
	}
	defer res.Body.Close()
	meta.status = res.StatusCode
	meta.ttl, _ = strconv.ParseInt(res.Header.Get("X-Book-Cache-Seconds"), 10, 64)
	for _, c := range res.Cookies() {
		if c.Name == cookieName && c.Secure && c.HttpOnly && c.Domain == "" && c.Path == "/" {
			meta.token = c.Value
		}
	}
	if res.StatusCode >= 500 {
		return meta, errOffline
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, 64<<20))
	if err != nil {
		return meta, errOffline
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		var problem struct{ Code string }
		if json.Unmarshal(data, &problem) == nil && validID.MatchString(problem.Code) {
			return meta, errors.New(problem.Code)
		}
		return meta, errDenied
	}
	if out != nil && json.Unmarshal(data, out) != nil {
		return meta, errProtocol
	}
	return meta, nil
}

func save(path string, v any) error {
	dir := filepath.Dir(path)
	if os.MkdirAll(dir, 0700) != nil {
		return errStorage
	}
	f, err := os.CreateTemp(dir, ".book-*")
	if err != nil {
		return errStorage
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(v)
	if err == nil {
		err = f.Sync()
	}
	if f.Close() != nil || err != nil || os.Rename(f.Name(), path) != nil {
		return errStorage
	}
	return nil
}
func read(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}
