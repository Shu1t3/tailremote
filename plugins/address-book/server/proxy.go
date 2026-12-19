package main

import (
	"errors"
	"net/http"
	"net/netip"
	"strings"
)

func proxyConfig(raw, origin, secret string) (netip.Addr, error) {
	if raw == "" {
		return netip.Addr{}, nil
	}
	proxy, err := netip.ParseAddr(raw)
	if err != nil || proxy.Zone() != "" || proxy.IsUnspecified() || proxy.IsMulticast() {
		return netip.Addr{}, errors.New("TAILREMOTE_TRUSTED_PROXY must be a single proxy IP")
	}
	if origin == "" || len(strings.TrimSpace(secret)) < 16 {
		return netip.Addr{}, errors.New("proxy mode requires TAILREMOTE_ORIGIN and a server secret of at least 16 bytes")
	}
	return proxy.Unmap(), nil
}

// In proxy mode the dedicated Caddy peer overwrites X-Forwarded-For with
// the socket address. Reject forwarding chains instead of guessing a hop.
func (a *api) acceptProxy(r *http.Request) bool {
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	if peer.Addr().IsLoopback() && r.URL.Path == "/readyz" {
		return true
	}
	if peer.Addr().Unmap() != a.trustedProxy || len(r.Header.Values("X-Forwarded-For")) != 1 {
		return false
	}
	client, err := netip.ParseAddr(r.Header.Get("X-Forwarded-For"))
	if err != nil || client.Zone() != "" {
		return false
	}
	// Preserve the host:port form used by all login, enrollment and PIN limiters.
	r.RemoteAddr = netip.AddrPortFrom(client.Unmap(), 0).String()
	return true
}
