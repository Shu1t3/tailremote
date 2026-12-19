// External HTTPS + WSS deployment check. No media or device enrollment.
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

func main() {
	domain, secret := os.Getenv("BOOK_DOMAIN"), os.Getenv("TAILREMOTE_SERVER_SECRET")
	if domain == "" || strings.ContainsAny(domain, "/:?#@") || secret == "" {
		log.Fatal("Set BOOK_DOMAIN and TAILREMOTE_SERVER_SECRET")
	}
	base := &url.URL{Scheme: "https", Host: domain}
	jar, _ := cookiejar.New(nil)
	client := http.Client{Timeout: 10 * time.Second, Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	request := func(method, path string, body []byte, status int) error {
		req, err := http.NewRequest(method, base.String()+path, bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Origin", base.String())
		req.Header.Set("Content-Type", "application/json")
		res, err := client.Do(req)
		if err != nil {
			return err
		}
		defer res.Body.Close()
		if res.StatusCode != status {
			return fmt.Errorf("%s unexpected HTTP %d", path, res.StatusCode)
		}
		_, err = io.Copy(io.Discard, io.LimitReader(res.Body, 1<<20))
		return err
	}
	check := func() error {
		for path, status := range map[string]int{"/readyz": 200, "/": 200, "/viewer/app.js": 401, "/api/v2/ws/probe": 401, "/offer": 404, "/device": 404, "/api/v2/ws/host": 403, "/api/v2/ws/viewer": 401} {
			if err := request("GET", path, nil, status); err != nil {
				return err
			}
		}
		b, _ := json.Marshal(map[string]string{"secret": secret})
		if err := request("POST", "/api/v1/auth", b, 200); err != nil {
			return err
		}
		fmt.Println("HTTPS, routing and login OK")
		for path, status := range map[string]int{"/api/v2/snapshot": 200, "/viewer/app.js": 200, "/viewer/": 200, "/viewer/../app.js": 404} {
			if err := request("GET", path, nil, status); err != nil {
				return err
			}
		}
		hdr := http.Header{"Origin": {base.String()}}
		for _, c := range jar.Cookies(base) {
			if c.Name == "__Host-tr-session" {
				hdr.Set("Cookie", c.String())
			}
		}
		d := websocket.Dialer{HandshakeTimeout: 5 * time.Second}
		host, _, err := d.Dial("wss://"+domain+"/api/v2/ws/host", nil)
		if err != nil {
			return err
		}
		host.SetReadLimit(2048)
		host.SetReadDeadline(time.Now().Add(5 * time.Second))
		var challenge struct {
			Type    string
			Version int
		}
		err = host.ReadJSON(&challenge)
		host.Close()
		if err != nil || challenge.Type != "challenge" || challenge.Version != 1 {
			return fmt.Errorf("invalid host challenge")
		}
		viewer, _, err := d.Dial("wss://"+domain+"/api/v2/ws/viewer", hdr)
		if err != nil {
			return err
		}
		viewer.Close()
		fmt.Println("Host challenge and authenticated viewer WSS upgrade OK")
		conn, _, err := d.Dial("wss://"+domain+"/api/v2/ws/probe", hdr)
		if err != nil {
			return err
		}
		defer conn.Close()
		conn.SetReadLimit(16)
		if err = conn.SetReadDeadline(time.Now().Add(6 * time.Second)); err != nil {
			return err
		}
		if err = conn.WriteMessage(websocket.TextMessage, []byte("ping")); err != nil {
			return err
		}
		kind, msg, err := conn.ReadMessage()
		if err != nil || kind != websocket.TextMessage || string(msg) != "pong" {
			return fmt.Errorf("invalid WSS response")
		}
		_, _, err = conn.ReadMessage()
		if !websocket.IsCloseError(err, websocket.CloseNormalClosure) {
			return fmt.Errorf("expected WSS close 1000")
		}
		fmt.Println("Viewer assets, WSS ping/pong and close OK")
		return nil
	}
	err := check()
	if len(jar.Cookies(base)) > 0 {
		if logout := request("DELETE", "/api/v1/sessions/current", nil, 204); logout != nil {
			log.Fatal(logout)
		}
	}
	if err != nil {
		log.Fatal(err)
	}
}
