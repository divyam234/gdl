//go:build !sqlite

package store

import "testing"

func TestNoopStoreDisabled(t *testing.T) {
	if Enabled() {
		t.Fatal("expected store.Enabled() == false without sqlite build tag")
	}
	st, err := Open("")
	if err != nil {
		t.Fatalf("unexpected error from noop Open: %v", err)
	}
	if st != nil {
		t.Fatalf("expected nil store from noop Open, got %T", st)
	}
}

func TestDefaultDBPathEnv(t *testing.T) {
	t.Setenv("GDL_DB_PATH", "/tmp/custom-gdl.db")
	if got := DefaultDBPath(); got != "/tmp/custom-gdl.db" {
		t.Fatalf("DefaultDBPath() = %q, want /tmp/custom-gdl.db", got)
	}
}
