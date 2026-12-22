package store

import (
	"os"
	"path/filepath"
)

// DefaultDBPath returns the default SQLite database location for the gdl server.
// Precedence: $GDL_DB_PATH > $XDG_DATA_HOME/gdl/gdl.db > ~/.local/share/gdl/gdl.db.
func DefaultDBPath() string {
	if env := os.Getenv("GDL_DB_PATH"); env != "" {
		return env
	}
	if xdg := os.Getenv("XDG_DATA_HOME"); xdg != "" {
		return filepath.Join(xdg, "gdl", "gdl.db")
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".local", "share", "gdl", "gdl.db")
	}
	return "gdl.db"
}
