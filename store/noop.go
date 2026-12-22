//go:build !sqlite

package store

import "github.com/divyam234/gdl"

// Enabled reports whether SQLite persistence was compiled into this binary.
func Enabled() bool { return false }

// Open returns nil when built without the "sqlite" build tag so Go library consumers
// never pull in SQLite dependencies.
func Open(string) (gdl.Store, error) {
	return nil, nil
}
