package main

import (
	"fmt"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"
)

func TestProxyConfig(t *testing.T) {
	const valid = "10.77.72.10"
	const secret = "0123456789abcdef"
	for _, tc := range []struct {
		addr, origin, secret string
		ok                   bool
	}{
		{"", "", "123456", true},
		{valid, testOrigin, secret, true},
		{valid, "", secret, false},
		{"0.0.0.0", testOrigin, secret, false},
		{"10.77.72.0/24", testOrigin, secret, false},
		{valid, testOrigin, "         123456         ", false},
	} {
		got, err := proxyConfig(tc.addr, tc.origin, tc.secret)
		if (err == nil) != tc.ok || got.IsValid() != (tc.ok && tc.addr != "") {
			t.Fatalf("bad proxy config %q", tc.addr)
		}
	}
}

func TestProxyTrustBoundary(t *testing.T) {
	a := startTest(t, filepath.Join(t.TempDir(), "book.db"), "secret")
	const proxy = "10.77.72.10"
	request := func(peer string, headers []string, want int) {
		t.Helper()
		r := httptest.NewRequest("POST", testOrigin+auth, strings.NewReader(`{"secret":"invalid"}`))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", testOrigin)
		r.RemoteAddr = peer + ":4567"
		for _, ip := range headers {
			r.Header.Add("X-Forwarded-For", ip)
		}
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("peer=%q XFF=%v got %d want %d", peer, headers, w.Code, want)
		}
	}
	// Old deployments ignore arbitrary forwarding headers.
	for i := range 10 {
		request(proxy, []string{fmt.Sprintf("192.0.2.%d", i)}, 401)
	}
	request(proxy, []string{"192.0.2.11"}, 429)
	a.trustedProxy = netip.MustParseAddr(proxy)
	request("10.77.72.11", []string{"198.51.100.1"}, 403)
	for _, xff := range [][]string{nil, {""}, {"198.51.100.1, 198.51.100.2"}, {"198.51.100.1", "198.51.100.2"}, {"not an IP"}, {"::1%lo"}} {
		request(proxy, xff, 403)
	}
	for range 10 {
		request(proxy, []string{"198.51.100.1"}, 401)
	}
	request(proxy, []string{"::ffff:198.51.100.1"}, 429)
	request(proxy, []string{"198.51.100.2"}, 401)
	request(proxy, []string{"2001:db8::1"}, 401)
	r := httptest.NewRequest("GET", "http://127.0.0.1:8080/readyz", nil)
	r.RemoteAddr = "127.0.0.1:4000"
	w := httptest.NewRecorder()
	a.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatal("local health check blocked")
	}
}
