package native

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

type folder struct{ ID, ParentID, Name string }
type entry struct {
	ID, Name, FolderID, DeviceID, PublicID string
	Tags                                   []string
	Endpoint
}
type device struct {
	ID, Host, PendingHost, Mode, State, PublicID string
	Port                                         int
	Online, PinSet, Revoked                      bool
}
type page struct {
	Cursor                         int64
	Folders                        []folder
	Entries                        []entry
	DeletedFolders, DeletedEntries []string
	More                           bool
}
type snapshot struct {
	Server                 string
	Updated, Until, Cursor int64
	Folders                map[string]folder
	Entries                map[string]entry
	Devices                map[string]device
}
type session struct {
	Server, Handle string
	Token          string `json:"-"`
	ExpiresAt      int64
}
type panel struct {
	sync.Mutex
	dir string
	session
	snapshot   *snapshot
	favorites  map[string]bool
	offline    bool
	serverView bool
}

func (p *panel) file(kind string) string {
	return filepath.Join(p.dir, fmt.Sprintf("%x-%s.json", sha256.Sum256([]byte(p.Server)), kind))
}
func (p *panel) sessionFile() string { return filepath.Join(p.dir, "session.json") }
func (p *panel) api() api            { return api{server: p.Server, token: p.Token} }
func (p *panel) clear() {
	if p.Handle != "" {
		credentials.remove(p.scope(), p.Handle)
	}
	p.Token = ""
	p.Handle = ""
	p.ExpiresAt = 0
	p.snapshot = nil
	p.favorites = nil
	os.Remove(p.file("cache"))
	if save(p.sessionFile(), p.session) != nil {
		os.Remove(p.sessionFile())
	}
}

func openPanel(dir string) *panel {
	p := &panel{dir: dir, offline: true}
	var s session
	if read(p.sessionFile(), &s) != nil {
		return p
	}
	if origin, err := Origin(s.Server); err != nil || origin != s.Server {
		return p
	}
	p.session = s
	if s.Handle == "" {
		return p
	}
	if s.ExpiresAt <= time.Now().Unix() {
		p.clear()
		return p
	}
	p.Token = credentials.load(p.scope(), s.Handle)
	if !validID.MatchString(p.Token) {
		p.Token = ""
		return p
	}
	var cached snapshot
	if p.readCache(&cached) == nil && cached.Server == s.Server && cached.Until <= s.ExpiresAt && cached.Until > time.Now().Unix() && cached.Entries != nil && cached.Folders != nil {
		p.snapshot = &cached
	}
	return p
}

func (p *panel) login(server, secret string) error {
	origin, err := Origin(server)
	if err != nil {
		return err
	}
	var s session
	res, err := (api{server: origin}).request("POST", "auth", map[string]string{"secret": secret}, &s)
	if err != nil {
		return err
	}
	if !validID.MatchString(res.token) || s.ExpiresAt <= time.Now().Unix() {
		return errProtocol
	}
	if p.Token != "" {
		p.api().request("DELETE", "sessions/current", nil, nil)
		p.clear()
	}
	p.offline = true
	if p.Handle != "" {
		p.clear()
	}
	p.session = session{Server: origin, Token: res.token, ExpiresAt: s.ExpiresAt}
	p.Handle = credentials.store(p.scope(), p.Token)
	if err = save(p.sessionFile(), p.session); err != nil {
		p.clear()
		return err
	}
	return nil
}

func (p *panel) fetch() error {
	now := time.Now().Unix()
	ttl := min(int64(86400), p.ExpiresAt-now)
	if p.serverView {
		ttl = 0
	}
	get := func(path string, dst any) (response, error) {
		version := "/api/v1/"
		if p.serverView {
			version = "/api/v2/"
		}
		meta, err := p.api().wire("GET", version+path, nil, dst)
		if meta.status == 401 {
			p.clear()
			return meta, errLogin
		}
		if meta.status != 0 && meta.status < 500 {
			ttl = min(ttl, meta.ttl)
			if ttl <= 0 {
				if !p.serverView {
					os.Remove(p.file("cache"))
				}
				if p.snapshot != nil {
					p.snapshot.Until = 0
				}
			}
		}
		return meta, err
	}
	reset := p.snapshot == nil || p.offline
	var pages []page
	var cursor int64
	if !reset {
		cursor = p.snapshot.Cursor
	}
	for {
		path := fmt.Sprintf("changes?after=%d", cursor)
		if reset {
			path = "snapshot"
		}
		var batch page
		meta, err := get(path, &batch)
		if !reset && meta.status == 410 {
			reset = true
			pages = nil
			continue
		}
		if err != nil {
			return err
		}
		if batch.Entries == nil || batch.Folders == nil || (batch.More && batch.Cursor <= cursor) {
			return errProtocol
		}
		pages = append(pages, batch)
		cursor = batch.Cursor
		if !batch.More {
			break
		}
		if reset {
			return errProtocol
		}
	}
	var registry struct{ Devices []device }
	meta, err := get("devices", &registry)
	if err != nil && meta.status != 404 {
		return err
	}
	// Apply only after all pages and the independent registry succeeded.
	s := p.snapshot
	if reset {
		s = &snapshot{Server: p.Server, Entries: map[string]entry{}, Folders: map[string]folder{}}
	}
	for _, batch := range pages {
		for _, e := range batch.Entries {
			s.Entries[e.ID] = e
		}
		for _, f := range batch.Folders {
			s.Folders[f.ID] = f
		}
		for _, id := range batch.DeletedEntries {
			delete(s.Entries, id)
		}
		for _, id := range batch.DeletedFolders {
			delete(s.Folders, id)
		}
	}
	s.Devices = map[string]device{}
	for _, d := range registry.Devices {
		s.Devices[d.ID] = d
	}
	changed := reset || cursor != s.Cursor || now-s.Updated >= 60
	s.Cursor = cursor
	s.Updated = now
	s.Until = now + ttl
	p.snapshot = s
	p.offline = false
	if !p.serverView && ttl > 0 && changed {
		if p.writeCache() != nil {
			os.Remove(p.file("cache"))
		}
	}
	return nil
}

type row struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	URL      string `json:"url"`
	Address  string `json:"address"`
	Folder   string `json:"folder"`
	Favorite bool   `json:"favorite"`
	Status   string `json:"status"`
}

func (s *snapshot) folder(id string) string {
	names := []string{}
	for id != "" && len(names) < 128 {
		f, ok := s.Folders[id]
		if !ok {
			break
		}
		names = append(names, f.Name)
		id = f.ParentID
	}
	for i, j := 0, len(names)-1; i < j; i, j = i+1, j-1 {
		names[i], names[j] = names[j], names[i]
	}
	return strings.Join(names, " / ")
}
func (p *panel) rows(query string, favoritesOnly bool) string {
	s := p.snapshot
	rows := make([]row, 0, len(s.Entries))
	query = strings.ToLower(strings.TrimSpace(query))
	for _, e := range s.Entries {
		r := row{ID: e.ID, Name: e.Name, URL: e.URL(), Folder: s.folder(e.FolderID), Favorite: p.favorites[e.ID], Status: "unknown"}
		r.Address = r.URL
		if favoritesOnly && !r.Favorite {
			continue
		}
		if query != "" && !strings.Contains(strings.ToLower(strings.Join([]string{e.Name, e.Host, e.PublicID, r.Folder, strings.Join(e.Tags, " ")}, " ")), query) {
			continue
		}
		if p.serverView {
			// Independent panels only launch the authenticated portal. Even a
			// malformed snapshot containing an endpoint must not open it directly.
			if !publicID.MatchString(e.PublicID) {
				continue
			}
			r.URL = ""
			r.Address = "ID " + e.PublicID
			d, ok := s.Devices[e.DeviceID]
			if ok && d.Mode == "server" && d.PublicID == e.PublicID && !p.offline {
				r.Status = d.State
				if d.State == "online" && d.PinSet && !d.Revoked {
					r.URL = p.Server + "/#connect=" + e.PublicID
				}
			}
		} else if e.DeviceID != "" {
			d, ok := s.Devices[e.DeviceID]
			switch {
			case p.offline || !ok:
				r.URL = ""
			case d.Revoked:
				r.Status = "revoked"
				r.URL = ""
			case !d.PinSet || d.PendingHost != "" || d.Host != e.Host || d.Port != e.Port || e.Scheme != "https" || !strings.HasSuffix(e.Host, ".ts.net"):
				r.Status = "pending"
				r.URL = ""
			case d.Online:
				r.Status = "online"
			default:
				r.Status = "offline"
			}
		}
		if p.offline {
			r.URL = ""
		}
		rows = append(rows, r)
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Name == rows[j].Name {
			return rows[i].ID < rows[j].ID
		}
		return rows[i].Name < rows[j].Name
	})
	data, _ := json.Marshal(map[string]any{"server": p.Server, "updated": s.Updated, "offline": p.offline, "entries": rows})
	return string(data)
}

func (p *panel) call(op, a, b string) (string, error) {
	p.Lock()
	defer p.Unlock()
	switch op {
	case "login":
		return "OK", p.login(a, b)
	case "server":
		return p.Server, nil
	case "logout":
		if p.Token != "" {
			p.api().request("DELETE", "sessions/current", nil, nil)
		}
		p.clear()
		return "OK", nil
	}
	if p.Token == "" || p.ExpiresAt <= time.Now().Unix() {
		if p.Token != "" {
			p.clear()
		}
		return "", errLogin
	}
	if p.favorites == nil {
		read(p.file("favorites"), &p.favorites)
		if p.favorites == nil {
			p.favorites = map[string]bool{}
		}
	}
	if op == "list" || op == "list2" {
		if p.serverView != (op == "list2") {
			p.serverView = op == "list2"
			p.snapshot = nil
			p.offline = true
		}
		if err := p.fetch(); err != nil {
			p.offline = true
			if !errors.Is(err, errOffline) || p.snapshot == nil {
				return "", err
			}
		}
	}
	if p.offline && p.snapshot != nil && p.snapshot.Until <= time.Now().Unix() {
		p.snapshot = nil
		if !p.serverView {
			os.Remove(p.file("cache"))
		}
	}
	switch op {
	case "list", "list2", "filter":
		if p.snapshot == nil {
			return "", errOffline
		}
		return p.rows(a, b == "1"), nil
	case "favorite":
		if p.offline || p.snapshot == nil || p.snapshot.Entries[a].ID == "" {
			return "", errDenied
		}
		if p.favorites[a] {
			delete(p.favorites, a)
		} else {
			p.favorites[a] = true
		}
		return "OK", save(p.file("favorites"), p.favorites)
	case "add":
		if p.serverView {
			return "", errDenied
		}
		if p.offline && p.snapshot != nil {
			return "", errOffline
		}
		e, err := Parse(b)
		if err != nil {
			return "", err
		}
		meta, err := p.api().request("POST", "entries", map[string]any{"name": a, "scheme": e.Scheme, "host": e.Host, "port": e.Port}, nil)
		if meta.status == 401 {
			p.clear()
			return "", errLogin
		}
		return "OK", err
	}
	return "", errDenied
}
