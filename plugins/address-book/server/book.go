package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

type bookRoute struct {
	kind, id string
	v2       bool
}

func matchBookRoute(path string) (bookRoute, string) {
	if path == "/api/v2/snapshot" || path == "/api/v2/changes" {
		return bookRoute{kind: strings.TrimPrefix(path, "/api/v2/"), v2: true}, "GET"
	}
	if pathV2, ok := strings.CutPrefix(path, "/api/v2/"); ok {
		kind, id, found := strings.Cut(pathV2, "/")
		if found && id != "" && !strings.Contains(id, "/") {
			switch kind {
			case "entries":
				return bookRoute{kind: kind, id: id, v2: true}, "PUT"
			case "folders":
				return bookRoute{kind: kind, id: id, v2: true}, "DELETE"
			}
		}
	}
	resource, ok := strings.CutPrefix(path, "/api/v1/")
	if !ok {
		return bookRoute{}, ""
	}
	kind, id, single := strings.Cut(resource, "/")
	switch kind {
	case "snapshot", "changes":
		if !single {
			return bookRoute{kind: kind}, "GET"
		}
	case "entries", "folders":
		if !single {
			return bookRoute{kind: kind}, "POST"
		}
		if id != "" && !strings.Contains(id, "/") {
			return bookRoute{kind: kind, id: id}, "GET, PUT, DELETE"
		}
	}
	return bookRoute{}, ""
}

type bookProblem struct {
	status int
	code   string
}

func (p bookProblem) Error() string         { return p.code }
func problem(status int, code string) error { return bookProblem{status, code} }

func (a *api) handleBook(w http.ResponseWriter, r *http.Request, route bookRoute, sid string, now int64) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	validCursor := route.kind == "changes" && len(q["after"]) == 1
	validMove := route.kind == "folders" && r.Method == "DELETE" && len(q["moveTo"]) == 1
	if err != nil || len(q) > 1 || len(q) == 1 && !validCursor && !validMove {
		fail(w, 400, "invalid_query")
		return
	}
	var input bookItem
	if r.Method == "POST" || r.Method == "PUT" {
		input, err = decodeBookItem(w, r, route)
		if err != nil {
			reportBookError(w, err)
			return
		}
	}
	ctx := r.Context()
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		unavailable(w)
		return
	}
	defer tx.Rollback()
	// The session could be revoked while the client is still sending its body.
	if r.Method != "GET" {
		var active bool
		now = a.now().Unix()
		if err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sessions WHERE id=? AND expires_at>?)", sid, now).Scan(&active); err != nil {
			unavailable(w)
			return
		}
		if !active {
			fail(w, 401, "unauthorized")
			return
		}
	}
	var result any
	status := 200
	switch route.kind {
	case "snapshot", "changes":
		after := int64(-1)
		if route.kind == "changes" {
			after, err = strconv.ParseInt(q.Get("after"), 10, 64)
			if err != nil || after < 0 {
				fail(w, 400, "invalid_query")
				return
			}
		}
		result, err = readBook(ctx, tx, after, route.v2)
	default:
		var item bookItem
		status, item, err = route.perform(r, tx, input, sid, now, q)
		if err == nil && status != 204 {
			result, err = item.value(route.kind)
			if err == nil {
				w.Header().Set("ETag", fmt.Sprintf(`"%d"`, item.Version))
			}
		}
	}
	if err != nil {
		reportBookError(w, err)
		return
	}
	if err = tx.Commit(); err != nil {
		unavailable(w)
		return
	}
	switch status {
	case 204:
		w.WriteHeader(status)
	case 412:
		reply(w, status, map[string]any{"code": "version_conflict", "requestId": w.Header().Get("X-Request-ID"), "current": result})
	default:
		reply(w, status, result)
	}
}

func reportBookError(w http.ResponseWriter, err error) {
	var p bookProblem
	if errors.As(err, &p) {
		fail(w, p.status, p.code)
	} else if errors.Is(err, sql.ErrNoRows) {
		fail(w, 404, "not_found")
	} else {
		unavailable(w)
	}
}

func loadItem(ctx context.Context, tx *sql.Tx, kind, id string, serverEntry bool) (bookItem, error) {
	var item bookItem
	// Keep server entries separate from every v1 route, including idempotent retries.
	err := tx.QueryRowContext(ctx, `SELECT id,version,name,coalesce(parent,''),details FROM book_items
 WHERE kind=? AND id=? AND CASE WHEN kind='entries' THEN json_type(details,'$.publicId') IS NOT NULL ELSE 0 END=?`, kind, id, serverEntry).Scan(&item.ID, &item.Version, &item.name, &item.parent, &item.details)
	return item, err
}

func (route bookRoute) perform(r *http.Request, tx *sql.Tx, input bookItem, sid string, now int64, q url.Values) (int, bookItem, error) {
	ctx := r.Context()
	var err error
	var key, hash []byte
	var previous string
	status := 200
	if r.Method == "POST" {
		status = 201
		input.identity = identity{rand.Text(), 1}
		if k := r.Header.Get("Idempotency-Key"); k != "" {
			if len(k) > 128 {
				return 0, input, problem(400, "invalid_key")
			}
			key = digest(sid + "\x00" + k)
			hash = digest(strings.Join([]string{route.kind, input.name, input.parent, input.details}, "\x00"))
			var existing string
			var saved []byte
			err = tx.QueryRowContext(ctx, "SELECT id,creation_hash FROM book_items WHERE creation_key=?", key).Scan(&existing, &saved)
			if err == nil {
				if !bytes.Equal(saved, hash) {
					return 0, input, problem(409, "idempotency_conflict")
				}
				item, err := loadItem(ctx, tx, route.kind, existing, false)
				return status, item, err
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return 0, input, err
			}
		}
	} else {
		old, err := loadItem(ctx, tx, route.kind, route.id, route.v2 && route.kind == "entries")
		if err != nil || r.Method == "GET" {
			return status, old, err
		}
		match := r.Header.Get("If-Match")
		if match == "" {
			return 0, input, problem(428, "version_required")
		}
		if match != fmt.Sprintf(`"%d"`, old.Version) {
			return 412, old, nil
		}
		previous = old.details
		input.identity = identity{old.ID, old.Version + 1}
	}
	if r.Method == "DELETE" {
		status = 204
		err = deleteItem(ctx, tx, route.id, q.Has("moveTo"), q.Get("moveTo"), route.v2)
	} else {
		if route.kind == "entries" {
			if err = checkDeviceLink(ctx, tx, &input, previous); err != nil {
				return 0, input, err
			}
		}
		if err = validateParent(ctx, tx, input.parent, input.ID); err != nil {
			return 0, input, err
		}
		if r.Method == "POST" {
			_, err = tx.ExecContext(ctx, "INSERT INTO book_items(id,kind,parent,name,details,creation_key,creation_hash) VALUES(?,?,nullif(?,''),?,?,?,?)", input.ID, route.kind, input.parent, input.name, input.details, key, hash)
		} else {
			_, err = tx.ExecContext(ctx, "UPDATE book_items SET parent=nullif(?,''),name=?,details=?,version=? WHERE id=?", input.parent, input.name, input.details, input.Version, input.ID)
		}
	}
	if err != nil {
		return 0, input, err
	}
	if err = trimChanges(ctx, tx); err != nil {
		return 0, input, err
	}
	err = record(ctx, tx, route.kind+"_"+strings.ToLower(r.Method), sid, now)
	return status, input, err
}

var labelPattern = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)
var numericLabel = regexp.MustCompile(`(?i)^([0-9]+|0x[0-9a-f]*)$`)

func validHost(host string) bool {
	if ip, err := netip.ParseAddr(host); err == nil {
		return ip.Zone() == ""
	}
	if len(host) > 253 {
		return false
	}
	labels := strings.Split(host, ".")
	// Browsers interpret numeric final labels as legacy IPv4 notation.
	if numericLabel.MatchString(labels[len(labels)-1]) {
		return false
	}
	for _, label := range labels {
		if !labelPattern.MatchString(label) {
			return false
		}
	}
	return true
}

func validText(s string, limit int) bool {
	return s != "" && utf8.RuneCountInString(s) <= limit && strings.IndexFunc(s, unicode.IsControl) < 0
}

func decodeBookItem(w http.ResponseWriter, r *http.Request, route bookRoute) (bookItem, error) {
	var out bookItem
	if t, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || t != "application/json" {
		return out, problem(415, "json_required")
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32768))
	d.DisallowUnknownFields()
	invalid := problem(400, "invalid_body")
	if route.kind == "folders" {
		var in folderInput
		if d.Decode(&in) != nil {
			return out, invalid
		}
		out.name, out.parent = strings.TrimSpace(in.Name), in.ParentID
	} else {
		// Even an empty or null publicId belongs exclusively to v2.
		var in struct {
			entryInput
			PublicID json.RawMessage `json:"publicId"`
		}
		if d.Decode(&in) != nil || in.PublicID != nil {
			return out, invalid
		}
		out.name, out.parent = strings.TrimSpace(in.Name), in.FolderID
		if route.v2 {
			if in.DeviceID != "" || in.Host != "" || in.Port != 0 || in.Scheme != "" {
				return out, problem(400, "invalid_body")
			}
		} else if !validHost(in.Host) || in.Scheme != "https" && in.Scheme != "http" || in.Port < 1 || in.Port > 65535 {
			return out, problem(400, "invalid_address")
		}
		if utf8.RuneCountInString(in.Note) > 2000 || len(in.Tags) > 20 {
			return out, invalid
		}
		if in.Tags == nil {
			in.Tags = []string{}
		}
		for i, s := range in.Tags {
			in.Tags[i] = strings.TrimSpace(s)
			if !validText(in.Tags[i], 32) {
				return out, invalid
			}
		}
		details, err := json.Marshal(in.entryDetails)
		if err != nil {
			return out, err
		}
		out.details = string(details)
	}
	if d.Decode(new(any)) != io.EOF || !validText(out.name, 100) || len(out.parent) > 128 {
		return out, invalid
	}
	return out, nil
}
