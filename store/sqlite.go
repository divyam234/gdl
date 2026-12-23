//go:build sqlite

package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/divyam234/gdl"
	_ "modernc.org/sqlite"
)

// Enabled reports whether SQLite persistence was compiled into this binary.
func Enabled() bool { return true }

type sqliteStore struct {
	db *sql.DB
	mu sync.Mutex
}

// Open opens (or creates) a SQLite persistence database at path using modernc.org/sqlite
// in WAL mode with automatic schema migration.
func Open(path string) (gdl.Store, error) {
	if path == "" {
		path = DefaultDBPath()
	}
	if path != ":memory:" {
		if dir := filepath.Dir(path); dir != "" && dir != "." {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return nil, fmt.Errorf("create db directory: %w", err)
			}
		}
	}

	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("open sqlite %s: %w", path, err)
	}
	// Single writer connection eliminates SQLITE_BUSY contention under concurrent RPC calls.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	pragmas := []string{
		"PRAGMA journal_mode=WAL;",
		"PRAGMA synchronous=NORMAL;",
		"PRAGMA busy_timeout=5000;",
		"PRAGMA temp_store=MEMORY;",
		"PRAGMA foreign_keys=ON;",
	}
	for _, p := range pragmas {
		if _, err := db.Exec(p); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("sqlite pragma %q: %w", p, err)
		}
	}

	if err := runMigrations(db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("sqlite migrations: %w", err)
	}

	return &sqliteStore{db: db}, nil
}

func (s *sqliteStore) SaveTask(rec gdl.TaskRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	urisJSON, err := json.Marshal(rec.URIs)
	if err != nil {
		return err
	}
	now := time.Now().UnixNano()
	resumedInt := 0
	if rec.Resumed {
		resumedInt = 1
	}

	_, err = s.db.Exec(`
INSERT INTO downloads (
	gid, uris_json, dir, out, out_path, category, status,
	total_bytes, completed_bytes, error_message,
	split, max_conn_per_server, min_split_size,
	rate_limit, lowest_speed_limit, user_agent, referer,
	resumed, info_hash, torrent_data, select_file, upload_bytes,
	created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(gid) DO UPDATE SET
	uris_json           = excluded.uris_json,
	dir                 = excluded.dir,
	out                 = excluded.out,
	out_path            = excluded.out_path,
	category            = excluded.category,
	status              = excluded.status,
	total_bytes         = excluded.total_bytes,
	completed_bytes     = excluded.completed_bytes,
	error_message       = excluded.error_message,
	split               = excluded.split,
	max_conn_per_server = excluded.max_conn_per_server,
	min_split_size      = excluded.min_split_size,
	rate_limit          = excluded.rate_limit,
	lowest_speed_limit  = excluded.lowest_speed_limit,
	user_agent          = excluded.user_agent,
	referer             = excluded.referer,
	resumed             = excluded.resumed,
	info_hash           = excluded.info_hash,
	torrent_data        = excluded.torrent_data,
	select_file         = excluded.select_file,
	upload_bytes        = excluded.upload_bytes,
	updated_at          = excluded.updated_at
`,
		rec.GID, string(urisJSON), rec.Dir, rec.Out, rec.OutPath, rec.Category, string(rec.Status),
		rec.TotalBytes, rec.CompletedBytes, rec.ErrorMessage,
		rec.Split, rec.MaxConnPerServer, rec.MinSplitSize,
		rec.RateLimit, rec.LowestSpeedLimit, rec.UserAgent, rec.Referer,
		resumedInt, rec.InfoHash, rec.TorrentData, rec.SelectFile, rec.UploadBytes,
		now, now,
	)
	return err
}

func (s *sqliteStore) DeleteTask(gid string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`DELETE FROM downloads WHERE gid = ?`, gid)
	return err
}

func (s *sqliteStore) PurgeStopped() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(
		`DELETE FROM downloads WHERE status IN (?, ?, ?)`,
		string(gdl.StatusComplete), string(gdl.StatusError), string(gdl.StatusRemoved),
	)
	return err
}

func (s *sqliteStore) ListTasks() ([]gdl.TaskRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	rows, err := s.db.Query(`
SELECT gid, uris_json, dir, out, out_path, category, status,
       total_bytes, completed_bytes, error_message,
       split, max_conn_per_server, min_split_size,
       rate_limit, lowest_speed_limit, user_agent, referer, resumed,
       info_hash, torrent_data, select_file, upload_bytes
FROM downloads
ORDER BY created_at ASC
`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []gdl.TaskRecord
	for rows.Next() {
		var rec gdl.TaskRecord
		var urisJSON, statusStr string
		var resumedInt int
		if err := rows.Scan(
			&rec.GID, &urisJSON, &rec.Dir, &rec.Out, &rec.OutPath, &rec.Category, &statusStr,
			&rec.TotalBytes, &rec.CompletedBytes, &rec.ErrorMessage,
			&rec.Split, &rec.MaxConnPerServer, &rec.MinSplitSize,
			&rec.RateLimit, &rec.LowestSpeedLimit, &rec.UserAgent, &rec.Referer,
			&resumedInt, &rec.InfoHash, &rec.TorrentData, &rec.SelectFile, &rec.UploadBytes,
		); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(urisJSON), &rec.URIs)
		rec.Status = gdl.Status(statusStr)
		rec.Resumed = resumedInt != 0
		out = append(out, rec)
	}
	return out, rows.Err()
}

func (s *sqliteStore) GetOptions() (map[string]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	rows, err := s.db.Query(`SELECT key, value FROM settings`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	opts := make(map[string]string)
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		opts[k] = v
	}
	return opts, rows.Err()
}

func (s *sqliteStore) SetOptions(opts map[string]string) error {
	if len(opts) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	stmt, err := tx.Prepare(`
INSERT INTO settings (key, value, updated_at) VALUES (?, ?, ?)
ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at
`)
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	defer stmt.Close()

	now := time.Now().UnixNano()
	for k, v := range opts {
		if _, err := stmt.Exec(k, v, now); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	return tx.Commit()
}

func (s *sqliteStore) ListCategories() ([]gdl.Category, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	rows, err := s.db.Query(`SELECT name, dir, color, extensions FROM categories ORDER BY LOWER(name) ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []gdl.Category
	for rows.Next() {
		var c gdl.Category
		var extRaw string
		if err := rows.Scan(&c.Name, &c.Dir, &c.Color, &extRaw); err != nil {
			return nil, err
		}
		if extRaw != "" {
			_ = json.Unmarshal([]byte(extRaw), &c.Extensions)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *sqliteStore) SaveCategory(cat gdl.Category) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	extJSON, err := json.Marshal(cat.Extensions)
	if err != nil {
		return err
	}
	now := time.Now().UnixNano()
	_, err = s.db.Exec(`
INSERT INTO categories (name, dir, color, extensions, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT(name) DO UPDATE SET
	dir        = excluded.dir,
	color      = excluded.color,
	extensions = excluded.extensions,
	updated_at = excluded.updated_at
`, cat.Name, cat.Dir, cat.Color, string(extJSON), now, now)
	return err
}

func (s *sqliteStore) DeleteCategory(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	_, err := s.db.Exec(`DELETE FROM categories WHERE name = ?`, name)
	return err
}

func (s *sqliteStore) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil
	}
	err := s.db.Close()
	s.db = nil
	return err
}
