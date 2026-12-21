package main

import (
	"database/sql"
	"embed"
	"errors"
	"html"
	"io/fs"
	"net/http"
	"path"
	"regexp"
	"strings"
)

// Only the public application shell is accessible before authentication.
//
//go:embed portal/*
var portal embed.FS

func (a *api) portalRequest(w http.ResponseWriter, r *http.Request) bool {
	if strings.HasPrefix(r.URL.Path, "/api/v2/") {
		w.Header().Set("X-Book-Cache-Seconds", "0")
	} else if strings.HasPrefix(r.URL.Path, "/api/v1/") {
		ttl := "86400"
		if a.disableCache {
			ttl = "0"
		}
		w.Header().Set("X-Book-Cache-Seconds", ttl)
	}
	if a.trustedProxy.IsValid() && strings.HasPrefix(r.URL.Path, "/viewer/") {
		a.viewerResource(w, r)
		return true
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

// Only the independent build embeds the upstream viewer.
func (a *api) viewerResource(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" && r.Method != "HEAD" {
		w.Header().Set("Allow", "GET, HEAD")
		fail(w, 405, "method_not_allowed")
		return
	}
	cookie, err := r.Cookie(cookieName)
	if err != nil {
		fail(w, 401, "unauthorized")
		return
	}
	if _, err = current(r.Context(), a.db, cookie.Value, a.now().Unix()); errors.Is(err, sql.ErrNoRows) {
		fail(w, 401, "unauthorized")
		return
	} else if err != nil {
		unavailable(w)
		return
	}
	name := strings.TrimPrefix(r.URL.Path, "/viewer/")
	if name == "" {
		name = "index.html"
	}
	if !fs.ValidPath(name) || (r.URL.RawQuery != "" && !viewerLanguage.MatchString(r.URL.RequestURI())) || r.URL.ForceQuery {
		fail(w, 404, "not_found")
		return
	}
	mime := map[string]string{".js": "text/javascript; charset=utf-8", ".css": "text/css; charset=utf-8", ".json": "application/json", ".png": "image/png", ".svg": "image/svg+xml"}[path.Ext(name)]
	data, err := portal.ReadFile("portal/viewer/" + name)
	if a.signals != nil {
		switch name {
		case "bridge.js", "bridge.css", "api.js", "transfer.js":
			data, err = portal.ReadFile("portal/adapter/" + name)
		case "index.html":
			mime = "text/html; charset=utf-8"
			var turn string
			if a.signals.ice != nil {
				turn = a.signals.ice.domain
			}
			if err == nil {
				data, err = viewerHTML(data, turn)
			}
		case "session.js", "app.js", "overlay.js", "input-sender.js":
			if err == nil {
				data, err = viewerModule(name, data)
			}
		}
	}
	if name == "index.html" && (a.signals == nil || err != nil) || errors.Is(err, errViewerVersion) {
		fail(w, 503, "viewer_unavailable")
		return
	}
	if mime == "" || err != nil {
		fail(w, 404, "not_found")
		return
	}
	w.Header().Set("Content-Type", mime)
	w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; media-src blob:; connect-src 'self' "+strings.Replace(a.origin, "https://", "wss://", 1)+"; base-uri 'none'; frame-ancestors 'none'; form-action 'none'")
	w.Header().Set("Permissions-Policy", "clipboard-read=(), clipboard-write=(), camera=(), microphone=()")
	w.Header().Set("Referrer-Policy", "no-referrer")
	if r.Method == "GET" {
		w.Write(data)
	}
}

var viewerLanguage = regexp.MustCompile(`^/viewer/i18n/[A-Za-z-]+\.json\?v=[a-f0-9]+$`)
var errViewerVersion = errors.New("incompatible viewer")

// Keep the upstream files untouched. An unmatched hook after an upstream
// update must disable the independent viewer instead of falling back to HTTP.
func viewerHTML(data []byte, turn string) ([]byte, error) {
	before, rest, ok := strings.Cut(string(data), "<script>")
	_, after, body := strings.Cut(rest, `<body class="view-mode">`)
	if !ok || !body || strings.Contains(after, "<script") || strings.Contains(before, "<script") {
		return nil, errViewerVersion
	}
	panel, err := portal.ReadFile("portal/adapter/control.html")
	if err != nil {
		return nil, err
	}
	before = strings.ReplaceAll(before, `href="/`, `href="/viewer/`)
	before = strings.ReplaceAll(before, `<link rel="manifest" href="/viewer/viewer.webmanifest" />`, "")
	return []byte(before + `<link rel="stylesheet" href="./bridge.css">
 <meta name="turn-domain" content="` + html.EscapeString(turn) + `">
 <script type="module" src="./bridge.js"></script></head><body class="view-mode">` + string(panel) + after), nil
}

func viewerModule(name string, data []byte) ([]byte, error) {
	src := string(data)
	hooks := map[string][][2]string{
		"session.js": {
			{"import { api, getClientId }", "import { api, getClientId, createPeer }"},
			{"new RTCPeerConnection({ iceServers: [] })", "createPeer()"},
			{"fetch(path, { method: 'DELETE', keepalive: pageExit })", "api(path, 'DELETE')"},
			{"const tabChannel = typeof BroadcastChannel === 'function' ? new BroadcastChannel('tailremote.sessions') : null;", "const tabChannel = null;"},
			{"channel.send(text);", "if (text !== 'video-ready' && text !== 'request-keyframe') return false; channel.send(text);"},
			{"channel.onmessage = async ({ data }) => {", "channel.onmessage = async ({ data }) => {\n        if (!(data instanceof ArrayBuffer) || data.byteLength > 257) return;"},
			{"if (!msg || current !== session) return;", "if (!msg || current !== session || !['cursor-shape','cursor-embedded'].includes(msg.type)) return;"},
		},
		"input-sender.js": {
			// Independent hosts accept only mouse, wheel and key opcodes 1–6.
			{"const sender = (event) => {", "const sender = (event) => {\n    if (!['pointer','wheel','key'].includes(event.type)) return false;"},
		},
		"app.js": {
			{"const path = '/display/' + encodeURIComponent(display.id);", "const path = '/viewer/';"},
			{"const id = routeID ?? localStorage.getItem('tailremote.lastDisplay');", "const id = null;"},
			{"localStorage.setItem('tailremote.lastDisplay', display.id);", "prefs.audio = host.audio;"},
			{"const prefKey = () => 'tailremote.display.' + display.id;", "const prefKey = () => 'tailremote.viewer.preferences';"},
		},
		"overlay.js": {
			{"fetch('/api/status', { cache: 'no-store', signal: AbortSignal.timeout(Math.min(remaining, 2000)) })", "api('/api/status').then(status => Response.json(status))"},
		},
	}
	for _, h := range hooks[name] {
		if strings.Count(src, h[0]) != 1 {
			return nil, errViewerVersion
		}
		src = strings.Replace(src, h[0], h[1], 1)
	}
	return []byte(src), nil
}
