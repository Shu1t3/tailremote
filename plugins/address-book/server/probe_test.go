package main

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestDiagnosticProbe(t *testing.T) {
	a := startTest(t, filepath.Join(t.TempDir(), "server.db"), "001234")
	cookie := signIn(t, a)
	call(t, a, 404, "GET", probePath, testOrigin, "", cookie)
	a.trustedProxy = netip.MustParseAddr("127.0.0.1")
	ts := httptest.NewTLSServer(a)
	defer ts.Close()
	a.origin = ts.URL
	dialer := websocket.Dialer{TLSClientConfig: ts.Client().Transport.(*http.Transport).TLSClientConfig, HandshakeTimeout: 5 * time.Second}
	dial := func(origin, path, session string, status int) *websocket.Conn {
		t.Helper()
		h := http.Header{}
		h.Set("Origin", origin)
		h.Set("X-Forwarded-For", "192.0.2.1")
		h.Set("Cookie", session)
		conn, res, err := dialer.Dial("wss"+strings.TrimPrefix(ts.URL, "https")+path, h)
		if res == nil || res.StatusCode != status || (err == nil) != (status == 101) {
			t.Fatalf("unexpected handshake for %s expected %d err=%v", path, status, err)
		}
		res.Body.Close()
		if conn != nil {
			t.Cleanup(func() { conn.Close() })
			conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		}
		return conn
	}
	session := cookie.Name + "=" + cookie.Value
	dial("", probePath, session, 403)
	dial("https://example.net", probePath, session, 403)
	dial(ts.URL, probePath+"?ticket=x", session, 400)
	dial(ts.URL, probePath, "", 401)
	dial(ts.URL, "/api/v2/ws/host", session, 404)
	for _, tc := range []struct {
		kind int
		msg  string
		code int
	}{
		{websocket.TextMessage, "ping", 1000},
		{websocket.BinaryMessage, "ping", 1008},
		{websocket.TextMessage, "test", 1008},
		{websocket.TextMessage, "oversize", 1009},
	} {
		conn := dial(ts.URL, probePath, session, 101)
		if err := conn.WriteMessage(tc.kind, []byte(tc.msg)); err != nil {
			t.Fatal(err)
		}
		if tc.code == 1000 {
			typ, data, err := conn.ReadMessage()
			if err != nil || typ != websocket.TextMessage || string(data) != "pong" {
				t.Fatal("missing diagnostic answer", err)
			}
		}
		if _, _, err := conn.ReadMessage(); !websocket.IsCloseError(err, tc.code) {
			t.Fatalf("unexpected close %v", err)
		}
	}
	for range 6 {
		dial(ts.URL, probePath, session, 101).Close()
	}
	dial(ts.URL, probePath, session, 429)
	if err := revoke(t.Context(), a.db, "", true, time.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	dial(ts.URL, probePath, session, 401)
}
