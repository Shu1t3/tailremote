package main

import (
	"embed"
	"net/http"
	"strings"
)

// Only the public application shell is accessible before authentication.
//
//go:embed portal/*
var portal embed.FS

func (a *api) portalRequest(w http.ResponseWriter, r *http.Request) bool {
	if strings.HasPrefix(r.URL.Path, "/api/v1/") {
		ttl := "86400"
		if a.disableCache {
			ttl = "0"
		}
		w.Header().Set("X-Book-Cache-Seconds", ttl)
	}
	name := r.URL.Path
	if name == "/" {
		name = "/index.html"
	}
	switch name {
	case "/index.html":
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
	case "/app.js", "/book.js", "/worker.js":
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	case "/style.css":
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
	case "/icon.svg", "/devices.svg":
		w.Header().Set("Content-Type", "image/svg+xml")
	default:
		return false
	}
	if r.Method != "GET" && r.Method != "HEAD" {
		w.Header().Set("Allow", "GET, HEAD")
		fail(w, 405, "method_not_allowed")
		return true
	}
	data, err := portal.ReadFile("portal" + name)
	if err != nil {
		unavailable(w)
		return true
	}
	w.Header().Set("Content-Security-Policy", "default-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Frame-Options", "DENY")
	if r.Method == "GET" {
		_, _ = w.Write(data)
	}
	return true
}
