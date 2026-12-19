package native

import (
	"path/filepath"
	"sync"
)

var hosts, panels sync.Map

// Dispatch is the single native ABI entry point. State is scoped by profile.
func Dispatch(op, dir, a, b, c, d string) (string, error) {
	if !filepath.IsAbs(dir) {
		return "", errStorage
	}
	dir = filepath.Clean(dir)
	switch op {
	case "login", "list", "list2", "filter", "add", "favorite", "logout", "server":
		p, ok := panels.Load(dir)
		if !ok {
			p, _ = panels.LoadOrStore(dir, openPanel(dir))
		}
		return p.(*panel).call(op, a, b)
	default:
		h, _ := hosts.LoadOrStore(dir, &host{dir: dir})
		return h.(*host).call(op, a, b, c, d)
	}
}
