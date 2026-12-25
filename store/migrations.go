//go:build sqlite

package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/divyam234/gdl"
)

type migration struct {
	version int
	name    string
	up      func(tx *sql.Tx) error
}

// migrations is the ordered, append-only list of SQLite schema migrations.
// Each migration runs inside its own transaction and is recorded in schema_migrations.
var migrations = []migration{
	{
		version: 1,
		name:    "initial_schema",
		up: func(tx *sql.Tx) error {
			_, err := tx.Exec(`
CREATE TABLE IF NOT EXISTS settings (
	key        TEXT PRIMARY KEY,
	value      TEXT NOT NULL,
	updated_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS downloads (
	gid                 TEXT PRIMARY KEY,
	uris_json           TEXT NOT NULL,
	dir                 TEXT NOT NULL DEFAULT '',
	out                 TEXT NOT NULL DEFAULT '',
	out_path            TEXT NOT NULL DEFAULT '',
	category            TEXT NOT NULL DEFAULT '',
	status              TEXT NOT NULL,
	total_bytes         INTEGER NOT NULL DEFAULT 0,
	completed_bytes     INTEGER NOT NULL DEFAULT 0,
	error_message       TEXT NOT NULL DEFAULT '',
	split               INTEGER NOT NULL DEFAULT 0,
	max_conn_per_server INTEGER NOT NULL DEFAULT 0,
	min_split_size      INTEGER NOT NULL DEFAULT 0,
	rate_limit          INTEGER NOT NULL DEFAULT 0,
	lowest_speed_limit  INTEGER NOT NULL DEFAULT 0,
	user_agent          TEXT NOT NULL DEFAULT '',
	referer             TEXT NOT NULL DEFAULT '',
	resumed             INTEGER NOT NULL DEFAULT 0,
	created_at          INTEGER NOT NULL,
	updated_at          INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_downloads_created_at ON downloads(created_at ASC);

CREATE TABLE IF NOT EXISTS categories (
	name       TEXT PRIMARY KEY,
	dir        TEXT NOT NULL DEFAULT '',
	color      TEXT NOT NULL DEFAULT '',
	extensions TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
`)
			return err
		},
	},
	{
		version: 2,
		name:    "add_category_and_extensions_columns",
		up: func(tx *sql.Tx) error {
			if err := addColumnIfMissing(tx, "downloads", "category", "TEXT NOT NULL DEFAULT ''"); err != nil {
				return err
			}
			if err := addColumnIfMissing(tx, "categories", "extensions", "TEXT NOT NULL DEFAULT ''"); err != nil {
				return err
			}
			return nil
		},
	},
	{
		version: 3,
		name:    "seed_default_idm_categories",
		up: func(tx *sql.Tx) error {
			var existing int
			if err := tx.QueryRow(`SELECT COUNT(*) FROM categories`).Scan(&existing); err != nil {
				return err
			}
			if existing > 0 {
				return nil
			}
			now := time.Now().UnixNano()
			for _, cat := range gdl.DefaultCategories() {
				extJSON, err := json.Marshal(cat.Extensions)
				if err != nil {
					return err
				}
				if _, err := tx.Exec(
					`INSERT OR IGNORE INTO categories (name, dir, color, extensions, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)`,
					cat.Name, cat.Dir, cat.Color, string(extJSON), now, now,
				); err != nil {
					return err
				}
			}
			return nil
		},
	},
	{
		version: 4,
		name:    "add_bittorrent_columns",
		up: func(tx *sql.Tx) error {
			cols := []struct {
				name string
				def  string
			}{
				{"info_hash", "TEXT NOT NULL DEFAULT ''"},
				{"torrent_data", "BLOB"},
				{"select_file", "TEXT NOT NULL DEFAULT ''"},
				{"upload_bytes", "INTEGER NOT NULL DEFAULT 0"},
			}
			for _, c := range cols {
				if err := addColumnIfMissing(tx, "downloads", c.name, c.def); err != nil {
					return err
				}
			}
			return nil
		},
	},
	{
		version: 5,
		name:    "add_per_task_extended_options",
		up: func(tx *sql.Tx) error {
			cols := []struct {
				name string
				def  string
			}{
				{"upload_limit", "INTEGER NOT NULL DEFAULT 0"},
				{"seed_ratio", "REAL"},
				{"seed_time_ns", "INTEGER"},
				{"bt_sequential", "INTEGER"},
				{"bt_max_peers", "INTEGER NOT NULL DEFAULT 0"},
				{"checksum", "TEXT NOT NULL DEFAULT ''"},
				{"headers_json", "TEXT NOT NULL DEFAULT ''"},
				{"all_proxy", "TEXT NOT NULL DEFAULT ''"},
			}
			for _, c := range cols {
				if err := addColumnIfMissing(tx, "downloads", c.name, c.def); err != nil {
					return err
				}
			}
			return nil
		},
	},
	{
		version: 6,
		name:    "add_package_columns",
		up: func(tx *sql.Tx) error {
			if err := addColumnIfMissing(tx, "downloads", "package_id", "TEXT NOT NULL DEFAULT ''"); err != nil {
				return err
			}
			if err := addColumnIfMissing(tx, "downloads", "package_name", "TEXT NOT NULL DEFAULT ''"); err != nil {
				return err
			}
			return nil
		},
	},
}

func runMigrations(db *sql.DB) error {
	if _, err := db.Exec(`
CREATE TABLE IF NOT EXISTS schema_migrations (
	version    INTEGER PRIMARY KEY,
	name       TEXT NOT NULL,
	applied_at INTEGER NOT NULL
);
`); err != nil {
		return fmt.Errorf("create schema_migrations table: %w", err)
	}

	applied := make(map[int]bool)
	rows, err := db.Query(`SELECT version FROM schema_migrations`)
	if err != nil {
		return fmt.Errorf("read schema_migrations: %w", err)
	}
	for rows.Next() {
		var v int
		if err := rows.Scan(&v); err != nil {
			_ = rows.Close()
			return fmt.Errorf("scan schema_migrations: %w", err)
		}
		applied[v] = true
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	_ = rows.Close()

	prevVersion := 0
	for _, m := range migrations {
		if m.version <= prevVersion {
			return fmt.Errorf("invalid migration order: version %d follows %d", m.version, prevVersion)
		}
		prevVersion = m.version
		if applied[m.version] {
			continue
		}

		tx, err := db.Begin()
		if err != nil {
			return fmt.Errorf("begin migration %d (%s): %w", m.version, m.name, err)
		}
		if err := m.up(tx); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("migration %d (%s): %w", m.version, m.name, err)
		}
		if _, err := tx.Exec(
			`INSERT INTO schema_migrations (version, name, applied_at) VALUES (?, ?, ?)`,
			m.version, m.name, time.Now().UnixNano(),
		); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("record migration %d (%s): %w", m.version, m.name, err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("commit migration %d (%s): %w", m.version, m.name, err)
		}
	}
	return nil
}

func addColumnIfMissing(tx *sql.Tx, table, column, definition string) error {
	rows, err := tx.Query(fmt.Sprintf(`PRAGMA table_info(%s)`, table))
	if err != nil {
		return err
	}
	defer rows.Close()

	for rows.Next() {
		var (
			cid        int
			name       string
			colType    string
			notNull    int
			defaultVal sql.NullString
			pk         int
		)
		if err := rows.Scan(&cid, &name, &colType, &notNull, &defaultVal, &pk); err != nil {
			return err
		}
		if strings.EqualFold(name, column) {
			return nil
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	_, err = tx.Exec(fmt.Sprintf(`ALTER TABLE %s ADD COLUMN %s %s`, table, column, definition))
	return err
}
