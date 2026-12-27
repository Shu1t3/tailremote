package main

import (
	"context"
	"database/sql"
	"encoding/json"
)

// Folder links use SQL NULL for the root. A single parent index covers moves
// of both kinds. The journal stores IDs only, never old addresses or notes.
const bookSchema = `
CREATE TABLE book_items(
 id TEXT PRIMARY KEY, kind TEXT NOT NULL CHECK(kind IN ('folders','entries')),
 parent TEXT REFERENCES book_items(id), name TEXT NOT NULL, details TEXT NOT NULL,
 version INTEGER NOT NULL DEFAULT 1,
 creation_key BLOB UNIQUE, creation_hash BLOB
);
CREATE INDEX book_children ON book_items(parent);
CREATE TABLE book_changes(
 seq INTEGER PRIMARY KEY AUTOINCREMENT, item TEXT NOT NULL, kind TEXT NOT NULL
);
CREATE INDEX book_latest ON book_changes(item,seq);
CREATE TRIGGER book_insert AFTER INSERT ON book_items BEGIN
 INSERT INTO book_changes(item,kind) VALUES(new.id,new.kind);
END;
CREATE TRIGGER book_update AFTER UPDATE ON book_items BEGIN
 INSERT INTO book_changes(item,kind) VALUES(new.id,new.kind);
END;
CREATE TRIGGER book_delete AFTER DELETE ON book_items BEGIN
 INSERT INTO book_changes(item,kind) VALUES(old.id,old.kind);
END;
PRAGMA user_version=2;
`

type folderInput struct {
	Name     string `json:"name"`
	ParentID string `json:"parentId"`
}
type entryDetails struct {
	DeviceID string   `json:"deviceId,omitempty"`
	PublicID string   `json:"publicId,omitempty"`
	Scheme   string   `json:"scheme,omitempty"`
	Host     string   `json:"host,omitempty"`
	Port     int      `json:"port,omitempty"`
	Tags     []string `json:"tags"`
	Note     string   `json:"note"`
}
type entryInput struct {
	Name     string `json:"name"`
	FolderID string `json:"folderId"`
	entryDetails
}
type identity struct {
	ID      string `json:"id"`
	Version int64  `json:"version"`
}
type folder struct {
	identity
	folderInput
}
type entry struct {
	identity
	entryInput
}
type bookItem struct {
	identity
	name, parent, details string
}

func (i bookItem) value(kind string) (any, error) {
	if kind == "folders" {
		return folder{i.identity, folderInput{i.name, i.parent}}, nil
	}
	var d entryDetails
	if err := json.Unmarshal([]byte(i.details), &d); err != nil {
		return nil, err
	}
	return entry{i.identity, entryInput{i.name, i.parent, d}}, nil
}

type snapshot struct {
	Cursor  int64    `json:"cursor"`
	Folders []folder `json:"folders"`
	Entries []entry  `json:"entries"`
}
type delta struct {
	snapshot
	DeletedFolders []string `json:"deletedFolders"`
	DeletedEntries []string `json:"deletedEntries"`
	More           bool     `json:"more"`
}

const pageSize = 250

func readBook(ctx context.Context, tx *sql.Tx, after int64, v2 bool) (any, error) {
	var first, last int64
	if err := tx.QueryRowContext(ctx, "SELECT coalesce((SELECT min(seq) FROM book_changes),0),coalesce((SELECT max(seq) FROM book_changes),0)").Scan(&first, &last); err != nil {
		return nil, err
	}
	out := delta{snapshot: snapshot{Cursor: last, Folders: []folder{}, Entries: []entry{}}, DeletedFolders: []string{}, DeletedEntries: []string{}}
	// A snapshot and its cursor always come from the same read transaction.
	query := `SELECT 0,kind,id,version,name,coalesce(parent,''),details FROM book_items ORDER BY rowid`
	var args []any
	if after >= 0 {
		if after < first-1 || after > last {
			return nil, problem(410, "cursor_expired")
		}
		if after == last {
			return out, nil
		}
		// Collapse repeated edits to the last change for each item. Only advance
		// past revisions included in this page, even if writes occur between pages.
		query = `SELECT c.seq,c.kind,c.item,coalesce(b.version,0),coalesce(b.name,''),coalesce(b.parent,''),coalesce(b.details,'')
 FROM book_changes c LEFT JOIN book_items b ON c.item=b.id
 WHERE c.seq>? AND c.seq=(SELECT max(seq) FROM book_changes WHERE item=c.item)
 ORDER BY c.seq LIMIT ?`
		args = []any{after, pageSize + 1}
	}
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		if after >= 0 && count == pageSize {
			out.More = true
			break
		}
		count++
		var i bookItem
		var kind string
		var seq int64
		if err := rows.Scan(&seq, &kind, &i.ID, &i.Version, &i.name, &i.parent, &i.details); err != nil {
			return nil, err
		}
		if after >= 0 {
			out.Cursor = seq
		}
		if i.Version == 0 {
			if kind == "folders" {
				out.DeletedFolders = append(out.DeletedFolders, i.ID)
			} else {
				out.DeletedEntries = append(out.DeletedEntries, i.ID)
			}
			continue
		}
		obj, err := i.value(kind)
		if err != nil {
			return nil, err
		}
		switch v := obj.(type) {
		case folder:
			out.Folders = append(out.Folders, v)
		case entry:
			// Advance the cursor even for hidden entries. A former v1 endpoint
			// must disappear from every client that previously cached it.
			if !v2 && v.PublicID != "" {
				if after >= 0 {
					out.DeletedEntries = append(out.DeletedEntries, i.ID)
				}
				continue
			}
			out.Entries = append(out.Entries, v)
		}
	}
	if after < 0 {
		return out.snapshot, rows.Err()
	}
	return out, rows.Err()
}

func validateParent(ctx context.Context, tx *sql.Tx, parent, id string) error {
	if parent == "" {
		return nil
	}
	var exists, cycle bool
	err := tx.QueryRowContext(ctx, `
 WITH RECURSIVE ancestors(id,parent) AS (
 SELECT id,parent FROM book_items WHERE kind='folders' AND id=?
 UNION SELECT b.id,b.parent FROM book_items b JOIN ancestors a ON b.id=a.parent
 )
 SELECT EXISTS(SELECT 1 FROM ancestors),EXISTS(SELECT 1 FROM ancestors WHERE id=?)`, parent, id).Scan(&exists, &cycle)
	if err != nil {
		return err
	}
	if !exists {
		return problem(400, "invalid_parent")
	}
	if cycle {
		return problem(409, "folder_cycle")
	}
	return nil
}

func deleteItem(ctx context.Context, tx *sql.Tx, id string, move bool, target string, v2 bool) error {
	if move && !v2 {
		// A v1 moveTo must not silently reparent an invisible v2 target.
		var hidden bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM book_items
 WHERE parent=? AND kind='entries' AND json_type(details,'$.publicId') IS NOT NULL)`, id).Scan(&hidden); err != nil {
			return err
		}
		if hidden {
			return problem(409, "folder_not_empty")
		}
	}
	if move {
		if err := validateParent(ctx, tx, target, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE book_items SET parent=nullif(?,''),version=version+1 WHERE parent=?", target, id); err != nil {
			return err
		}
	} else {
		var nonempty bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM book_items WHERE parent=?)", id).Scan(&nonempty); err != nil {
			return err
		}
		if nonempty {
			return problem(409, "folder_not_empty")
		}
	}
	_, err := tx.ExecContext(ctx, "DELETE FROM book_items WHERE id=?", id)
	return err
}

func trimChanges(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, "DELETE FROM book_changes WHERE seq<=(SELECT max(seq) FROM book_changes)-10000")
	return err
}
