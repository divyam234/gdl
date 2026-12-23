//go:build sqlite

package store_test

import (
	"bytes"
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/divyam234/gdl"
	"github.com/divyam234/gdl/bt"
	"github.com/divyam234/gdl/rpc"
	"github.com/divyam234/gdl/store"
	_ "modernc.org/sqlite"
)

func TestSQLiteEnabledAndOptionsRoundTrip(t *testing.T) {
	if !store.Enabled() {
		t.Fatal("expected store.Enabled() == true with sqlite build tag")
	}

	dbPath := filepath.Join(t.TempDir(), "gdl.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	want := map[string]string{
		"dir":                        "/tmp/downloads",
		"max-concurrent-downloads":   "12",
		"max-connection-per-server":  "16",
		"split":                      "10",
		"max-overall-download-limit": "5242880",
		"auto-file-renaming":         "false",
	}
	if err := st.SetOptions(want); err != nil {
		t.Fatalf("SetOptions: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Reopen and verify persistence across restart.
	st2, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("re-Open: %v", err)
	}
	defer st2.Close()

	got, err := st2.GetOptions()
	if err != nil {
		t.Fatalf("GetOptions: %v", err)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("option %q = %q, want %q", k, got[k], v)
		}
	}

	cfg := gdl.DefaultConfig()
	rpc.ApplyGlobalOptions(&cfg, got)
	if cfg.Dir != "/tmp/downloads" || cfg.MaxConcurrent != 12 || cfg.MaxConnPerServer != 16 || cfg.Split != 10 || cfg.GlobalRateLimit != 5242880 || cfg.AutoFileRename {
		t.Fatalf("ApplyGlobalOptions mismatch: %+v", cfg)
	}
}

func TestSQLiteManagerRestartRecovery(t *testing.T) {
	payload := []byte("hello sqlite persistence world")
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write(payload)
	}))
	defer ts.Close()

	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "gdl.db")
	dlDir := filepath.Join(tmp, "downloads")

	// Session 1: complete one download and add one paused download.
	st1, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("Open 1: %v", err)
	}
	cfg1 := gdl.DefaultConfig()
	cfg1.Dir = dlDir
	client1, err := gdl.NewClient(cfg1)
	if err != nil {
		t.Fatalf("NewClient 1: %v", err)
	}
	mgr1 := gdl.NewManager(client1)
	mgr1.SetStore(st1)

	doneTask, err := mgr1.Add(gdl.Request{
		URIs: []string{ts.URL + "/file1.bin"},
		Out:  "file1.bin",
	})
	if err != nil {
		t.Fatalf("Add file1: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := doneTask.Wait(ctx); err != nil {
		t.Fatalf("Wait file1: %v", err)
	}

	pausedTask, err := mgr1.Add(gdl.Request{
		URIs:   []string{ts.URL + "/file2.bin"},
		Out:    "file2.bin",
		Paused: true,
	})
	if err != nil {
		t.Fatalf("Add file2: %v", err)
	}

	mgr1.Shutdown()
	client1.Close()
	if err := st1.Close(); err != nil {
		t.Fatalf("Close 1: %v", err)
	}

	// Session 2: reopen store, restore into fresh Manager.
	st2, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("Open 2: %v", err)
	}
	defer st2.Close()

	cfg2 := gdl.DefaultConfig()
	cfg2.Dir = dlDir
	client2, err := gdl.NewClient(cfg2)
	if err != nil {
		t.Fatalf("NewClient 2: %v", err)
	}
	defer client2.Close()

	mgr2 := gdl.NewManager(client2)
	defer mgr2.Shutdown()
	mgr2.SetStore(st2)
	if err := mgr2.RestoreFromStore(); err != nil {
		t.Fatalf("RestoreFromStore: %v", err)
	}

	snap1, ok := mgr2.Get(doneTask.GID)
	if !ok {
		t.Fatalf("completed task %s not restored", doneTask.GID)
	}
	if snap1.Status != gdl.StatusComplete {
		t.Errorf("restored file1 status = %s, want complete", snap1.Status)
	}
	if snap1.Progress.CompletedBytes != int64(len(payload)) {
		t.Errorf("restored file1 bytes = %d, want %d", snap1.Progress.CompletedBytes, len(payload))
	}

	snap2, ok := mgr2.Get(pausedTask.GID)
	if !ok {
		t.Fatalf("paused task %s not restored", pausedTask.GID)
	}
	if snap2.Status != gdl.StatusPaused {
		t.Errorf("restored file2 status = %s, want paused", snap2.Status)
	}

	// PurgeStopped should remove completed task from SQLite while keeping paused task.
	mgr2.PurgeStopped()
	recs, err := st2.ListTasks()
	if err != nil {
		t.Fatalf("ListTasks after purge: %v", err)
	}
	if len(recs) != 1 || recs[0].GID != pausedTask.GID {
		t.Fatalf("expected only paused task %s after purge, got %+v", pausedTask.GID, recs)
	}
}

func TestSQLiteCategoriesAndEditTaskPersistence(t *testing.T) {
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "gdl.db")

	st1, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("Open 1: %v", err)
	}
	cfg := gdl.DefaultConfig()
	cfg.Dir = filepath.Join(tmp, "downloads")
	c1, err := gdl.NewClient(cfg)
	if err != nil {
		t.Fatalf("NewClient 1: %v", err)
	}
	m1 := gdl.NewManager(c1)
	m1.SetStore(st1)

	catDir := filepath.Join(tmp, "isos")
	if err := m1.SaveCategory(gdl.Category{Name: "ISOs", Dir: catDir, Color: "#38bdf8"}); err != nil {
		t.Fatalf("SaveCategory: %v", err)
	}
	task, err := m1.Add(gdl.Request{
		URIs:     []string{"http://example.invalid/old.iso"},
		Out:      "locked.iso",
		Category: "ISOs",
		Paused:   true,
	})
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	if snap, ok := m1.Get(task.GID); !ok || snap.Dir != catDir || snap.Category != "ISOs" {
		t.Fatalf("expected category default dir %q and category ISOs, got %+v", catDir, snap)
	}

	split := 12
	maxConn := 6
	rate := int64(2048000)
	ua := "gdl-test/2.0"
	ref := "https://mirror.example/ref"
	if err := m1.EditTask(task.GID, gdl.TaskEdit{
		URIs:             []string{"http://example.invalid/new1.iso", "http://example.invalid/new2.iso"},
		Split:            &split,
		MaxConnPerServer: &maxConn,
		RateLimit:        &rate,
		UserAgent:        &ua,
		Referer:          &ref,
	}); err != nil {
		t.Fatalf("EditTask: %v", err)
	}

	m1.Shutdown()
	c1.Close()
	_ = st1.Close()

	// Reopen and verify category + edited task fields + immutable Out persisted.
	st2, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("Open 2: %v", err)
	}
	defer st2.Close()

	c2, err := gdl.NewClient(cfg)
	if err != nil {
		t.Fatalf("NewClient 2: %v", err)
	}
	defer c2.Close()
	m2 := gdl.NewManager(c2)
	defer m2.Shutdown()
	m2.SetStore(st2)
	if err := m2.RestoreFromStore(); err != nil {
		t.Fatalf("RestoreFromStore: %v", err)
	}

	cats := m2.ListCategories()
	var foundISO bool
	for _, c := range cats {
		if c.Name == "ISOs" && c.Dir == catDir && c.Color == "#38bdf8" {
			foundISO = true
		}
	}
	if !foundISO {
		t.Fatalf("restored categories missing ISOs: %+v", cats)
	}
	if len(cats) < len(gdl.DefaultCategories())+1 {
		t.Fatalf("expected default IDM categories + ISOs, got %+v", cats)
	}

	snap, ok := m2.Get(task.GID)
	if !ok {
		t.Fatalf("restored task %s missing", task.GID)
	}
	if snap.Out != "locked.iso" {
		t.Errorf("Out = %q, want locked.iso", snap.Out)
	}
	if len(snap.URIs) != 2 || snap.URIs[0] != "http://example.invalid/new1.iso" {
		t.Errorf("URIs = %v, want updated mirrors", snap.URIs)
	}
	if snap.Split != 12 || snap.MaxConnPerServer != 6 || snap.RateLimit != 2048000 || snap.UserAgent != ua || snap.Referer != ref {
		t.Errorf("restored edited fields mismatch: %+v", snap)
	}

	if err := m2.DeleteCategory("ISOs"); err != nil {
		t.Fatalf("DeleteCategory: %v", err)
	}
	for _, c := range m2.ListCategories() {
		if c.Name == "ISOs" {
			t.Fatalf("expected ISOs category to be deleted")
		}
	}

	// Verify auto-categorization by extension uses default IDM categories.
	autoTask, err := m2.Add(gdl.Request{
		URIs:   []string{"http://example.invalid/ubuntu-24.04.iso"},
		Paused: true,
	})
	if err != nil {
		t.Fatalf("Add autoTask: %v", err)
	}
	if autoSnap, ok := m2.Get(autoTask.GID); !ok || autoSnap.Category != "Programs" {
		t.Fatalf("expected .iso to auto-categorize into Programs, got %+v", autoSnap)
	}
	zipTask, err := m2.Add(gdl.Request{
		URIs:   []string{"http://example.invalid/archive.tar.gz"},
		Paused: true,
	})
	if err != nil {
		t.Fatalf("Add zipTask: %v", err)
	}
	if zipSnap, ok := m2.Get(zipTask.GID); !ok || zipSnap.Category != "Compressed" {
		t.Fatalf("expected .tar.gz to auto-categorize into Compressed, got %+v", zipSnap)
	}
}

func TestGracefulShutdownCheckpointsActiveTask(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "1048576")
		w.Header().Set("Accept-Ranges", "bytes")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(make([]byte, 4096))
		if fl, ok := w.(http.Flusher); ok {
			fl.Flush()
		}
		select {
		case <-started:
		default:
			close(started)
		}
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer func() {
		close(release)
		srv.Close()
	}()

	dir := t.TempDir()
	dbPath := filepath.Join(dir, "shutdown.db")
	st1, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("Open 1: %v", err)
	}

	cfg := gdl.DefaultConfig()
	cfg.Dir = dir
	cfg.Split = 1
	cfg.MaxConnPerServer = 1
	c1, err := gdl.NewClient(cfg)
	if err != nil {
		t.Fatalf("NewClient 1: %v", err)
	}
	m1 := gdl.NewManager(c1)
	m1.SetStore(st1)

	task, err := m1.Add(gdl.Request{
		URIs: []string{srv.URL + "/stream.bin"},
		Out:  "stream.bin",
	})
	if err != nil {
		t.Fatalf("Add: %v", err)
	}

	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("download never started")
	}

	// Graceful shutdown (called twice to verify idempotency) must happen before st1.Close().
	m1.Shutdown()
	m1.Shutdown()
	if err := st1.Close(); err != nil {
		t.Fatalf("Close 1: %v", err)
	}

	// Reopen DB and verify active task was persisted as paused (resumable), not errored.
	st2, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("Open 2: %v", err)
	}
	defer st2.Close()

	c2, err := gdl.NewClient(cfg)
	if err != nil {
		t.Fatalf("NewClient 2: %v", err)
	}
	defer c2.Close()
	m2 := gdl.NewManager(c2)
	defer m2.Shutdown()
	m2.SetStore(st2)
	if err := m2.RestoreFromStore(); err != nil {
		t.Fatalf("RestoreFromStore: %v", err)
	}

	snap, ok := m2.Get(task.GID)
	if !ok {
		t.Fatalf("task %s missing after restart", task.GID)
	}
	if snap.Status != gdl.StatusPaused {
		t.Fatalf("status after graceful shutdown = %q, want %q (err=%v)", snap.Status, gdl.StatusPaused, snap.Err)
	}
	if snap.Err != nil {
		t.Fatalf("expected nil error on gracefully checkpointed task, got %v", snap.Err)
	}
}

func TestSQLiteLegacySchemaMigrationAndIdempotency(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "legacy.db")

	// Simulate an older database before schema_migrations, downloads.category, and categories.extensions existed.
	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("raw sql.Open: %v", err)
	}
	legacySchema := `
CREATE TABLE settings (
	key        TEXT PRIMARY KEY,
	value      TEXT NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE TABLE downloads (
	gid                 TEXT PRIMARY KEY,
	uris_json           TEXT NOT NULL,
	dir                 TEXT NOT NULL DEFAULT '',
	out                 TEXT NOT NULL DEFAULT '',
	out_path            TEXT NOT NULL DEFAULT '',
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
CREATE TABLE categories (
	name       TEXT PRIMARY KEY,
	dir        TEXT NOT NULL DEFAULT '',
	color      TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
INSERT INTO downloads (gid, uris_json, out, status, created_at, updated_at)
VALUES ('legacy0000000001', '["http://example.invalid/old.zip"]', 'old.zip', 'complete', 1, 1);
`
	if _, err := rawDB.Exec(legacySchema); err != nil {
		_ = rawDB.Close()
		t.Fatalf("seed legacy schema: %v", err)
	}
	_ = rawDB.Close()

	// Opening with store.Open must migrate cleanly, preserve existing tasks, and seed IDM defaults once.
	st1, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("store.Open (migrate): %v", err)
	}
	tasks, err := st1.ListTasks()
	if err != nil {
		t.Fatalf("ListTasks: %v", err)
	}
	if len(tasks) != 1 || tasks[0].GID != "legacy0000000001" {
		t.Fatalf("expected legacy task preserved, got %+v", tasks)
	}
	cats, err := st1.ListCategories()
	if err != nil {
		t.Fatalf("ListCategories: %v", err)
	}
	if len(cats) != len(gdl.DefaultCategories()) {
		t.Fatalf("expected %d seeded categories, got %d", len(gdl.DefaultCategories()), len(cats))
	}
	// Delete one default category and reopen to verify migration v3 does NOT re-seed it.
	if err := st1.DeleteCategory("Music"); err != nil {
		t.Fatalf("DeleteCategory(Music): %v", err)
	}
	_ = st1.Close()

	st2, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("store.Open (reopen): %v", err)
	}
	defer st2.Close()
	cats2, err := st2.ListCategories()
	if err != nil {
		t.Fatalf("ListCategories after reopen: %v", err)
	}
	if len(cats2) != len(gdl.DefaultCategories())-1 {
		t.Fatalf("expected deleted default category to stay deleted, got %d categories", len(cats2))
	}

	// Verify schema_migrations table recorded all 5 migrations.
	checkDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("check sql.Open: %v", err)
	}
	defer checkDB.Close()
	var count int
	if err := checkDB.QueryRow(`SELECT COUNT(*) FROM schema_migrations`).Scan(&count); err != nil {
		t.Fatalf("query schema_migrations: %v", err)
	}
	if count != 5 {
		t.Fatalf("expected 5 recorded migrations, got %d", count)
	}
}

func TestSQLitePerTaskExtendedOptionsRoundTrip(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "ext.db")
	st1, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("Open 1: %v", err)
	}

	ratio := 1.5
	zeroRatio := 0.0
	seedDur := 45 * time.Minute
	zeroDur := time.Duration(0)
	seqTrue := true
	seqFalse := false

	headers := http.Header{
		"Authorization": {"Bearer secret-token"},
		"X-Multi":       {"alpha", "beta"},
	}

	allSet := gdl.TaskRecord{
		GID:          "ext-all-set",
		URIs:         []string{"http://example.invalid/all.bin"},
		Dir:          t.TempDir(),
		Out:          "all.bin",
		Status:       gdl.StatusPaused,
		UploadLimit:  512000,
		SeedRatio:    &ratio,
		SeedTime:     &seedDur,
		BTSequential: &seqTrue,
		BTMaxPeers:   80,
		Checksum:     "sha-256=deadbeef",
		Headers:      headers,
		AllProxy:     "http://127.0.0.1:8888",
	}
	zeroAndFalse := gdl.TaskRecord{
		GID:          "ext-zero-false",
		URIs:         []string{"http://example.invalid/zero.bin"},
		Dir:          t.TempDir(),
		Out:          "zero.bin",
		Status:       gdl.StatusPaused,
		SeedRatio:    &zeroRatio,
		SeedTime:     &zeroDur,
		BTSequential: &seqFalse,
	}
	nilDefaults := gdl.TaskRecord{
		GID:    "ext-nil-defaults",
		URIs:   []string{"http://example.invalid/nil.bin"},
		Dir:    t.TempDir(),
		Out:    "nil.bin",
		Status: gdl.StatusPaused,
	}

	for _, rec := range []gdl.TaskRecord{allSet, zeroAndFalse, nilDefaults} {
		if err := st1.SaveTask(rec); err != nil {
			t.Fatalf("SaveTask(%s): %v", rec.GID, err)
		}
	}
	if err := st1.Close(); err != nil {
		t.Fatalf("Close 1: %v", err)
	}

	st2, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("Open 2: %v", err)
	}
	defer st2.Close()

	cfg := gdl.DefaultConfig()
	cfg.Dir = t.TempDir()
	client, err := gdl.NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	mgr := gdl.NewManager(client)
	defer mgr.Shutdown()
	mgr.SetStore(st2)
	if err := mgr.RestoreFromStore(); err != nil {
		t.Fatalf("RestoreFromStore: %v", err)
	}

	// Verify all-set task restored into Manager snapshot.
	sAll, ok := mgr.Get("ext-all-set")
	if !ok {
		t.Fatal("missing ext-all-set")
	}
	if sAll.UploadLimit != 512000 || sAll.BTMaxPeers != 80 || sAll.Checksum != "sha-256=deadbeef" || sAll.AllProxy != "http://127.0.0.1:8888" {
		t.Fatalf("all-set scalar fields mismatch: %+v", sAll)
	}
	if sAll.SeedRatio == nil || *sAll.SeedRatio != 1.5 {
		t.Fatalf("all-set SeedRatio = %v, want 1.5", sAll.SeedRatio)
	}
	if sAll.SeedTime == nil || *sAll.SeedTime != 45*time.Minute {
		t.Fatalf("all-set SeedTime = %v, want 45m", sAll.SeedTime)
	}
	if sAll.BTSequential == nil || !*sAll.BTSequential {
		t.Fatalf("all-set BTSequential = %v, want true", sAll.BTSequential)
	}

	// Verify Headers persisted in SQLite ListTasks.
	recs, err := st2.ListTasks()
	if err != nil {
		t.Fatalf("ListTasks: %v", err)
	}
	byGID := make(map[string]gdl.TaskRecord, len(recs))
	for _, r := range recs {
		byGID[r.GID] = r
	}
	gotHeaders := byGID["ext-all-set"].Headers
	if gotHeaders.Get("Authorization") != "Bearer secret-token" || len(gotHeaders["X-Multi"]) != 2 || gotHeaders["X-Multi"][0] != "alpha" || gotHeaders["X-Multi"][1] != "beta" {
		t.Fatalf("Headers round-trip mismatch: %+v", gotHeaders)
	}

	// Verify explicit 0/false are preserved and NOT treated as NULL/nil.
	sZero, ok := mgr.Get("ext-zero-false")
	if !ok {
		t.Fatal("missing ext-zero-false")
	}
	if sZero.SeedRatio == nil || *sZero.SeedRatio != 0 {
		t.Fatalf("zero-false SeedRatio = %v, want non-nil 0", sZero.SeedRatio)
	}
	if sZero.SeedTime == nil || *sZero.SeedTime != 0 {
		t.Fatalf("zero-false SeedTime = %v, want non-nil 0", sZero.SeedTime)
	}
	if sZero.BTSequential == nil || *sZero.BTSequential {
		t.Fatalf("zero-false BTSequential = %v, want non-nil false", sZero.BTSequential)
	}

	// Verify omitted pointer fields stay nil (SQL NULL).
	sNil, ok := mgr.Get("ext-nil-defaults")
	if !ok {
		t.Fatal("missing ext-nil-defaults")
	}
	if sNil.SeedRatio != nil || sNil.SeedTime != nil || sNil.BTSequential != nil {
		t.Fatalf("nil-defaults expected nil pointers, got ratio=%v time=%v seq=%v", sNil.SeedRatio, sNil.SeedTime, sNil.BTSequential)
	}
	if len(byGID["ext-nil-defaults"].Headers) != 0 {
		t.Fatalf("expected empty headers for nil-defaults, got %+v", byGID["ext-nil-defaults"].Headers)
	}
}

func TestSQLiteTorrentRestartPersistenceAndLegacyOutHealing(t *testing.T) {
	workDir := t.TempDir()
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(workDir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })

	relDir := "downloads"
	if err := os.MkdirAll(relDir, 0o755); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(workDir, "bt.db")

	// Build a single-file torrent and write piece 0 + resume file with non-zero uploadBytes.
	srcFile := filepath.Join(t.TempDir(), "linux.iso")
	data := bytes.Repeat([]byte("L"), 64*1024)
	if err := os.WriteFile(srcFile, data, 0o644); err != nil {
		t.Fatal(err)
	}
	torrentBytes, meta, err := bt.BuildTorrent(srcFile, 32*1024, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	btSt, err := bt.OpenStorageWithOptions(meta, relDir, bt.StorageOptions{AllocMode: "none"})
	if err != nil {
		t.Fatal(err)
	}
	if err := btSt.WritePiece(0, data[:32*1024]); err != nil {
		t.Fatal(err)
	}
	const wantUpload int64 = 98765
	if err := btSt.SaveResume(wantUpload); err != nil {
		t.Fatal(err)
	}
	if err := btSt.Close(); err != nil {
		t.Fatal(err)
	}

	// Persist two legacy poisoned paused records directly into SQLite:
	// 1. Out = <infoHash> (legacy magnet without dn=)
	// 2. Out = "downloads/linux.iso" (legacy double-joined relative dir)
	st1, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	poisonedHashGID := "bt-poisoned-hash"
	poisonedDoubleGID := "bt-poisoned-double"
	if err := st1.SaveTask(gdl.TaskRecord{
		GID:            poisonedHashGID,
		URIs:           []string{"magnet:?xt=urn:btih:" + meta.InfoHash.Hex()},
		Dir:            relDir,
		Out:            meta.InfoHash.Hex(),
		OutPath:        filepath.Join(relDir, meta.InfoHash.Hex()),
		Status:         gdl.StatusPaused,
		TotalBytes:     int64(len(data)),
		CompletedBytes: 32 * 1024,
		InfoHash:       meta.InfoHash.Hex(),
		TorrentData:    torrentBytes,
		UploadBytes:    wantUpload,
	}); err != nil {
		t.Fatal(err)
	}
	if err := st1.SaveTask(gdl.TaskRecord{
		GID:            poisonedDoubleGID,
		URIs:           []string{"magnet:?xt=urn:btih:" + meta.InfoHash.Hex()},
		Dir:            relDir,
		Out:            filepath.Join(relDir, "linux.iso"),
		OutPath:        filepath.Join(relDir, relDir, "linux.iso"),
		Status:         gdl.StatusPaused,
		TotalBytes:     int64(len(data)),
		CompletedBytes: 32 * 1024,
		InfoHash:       meta.InfoHash.Hex(),
		TorrentData:    torrentBytes,
		UploadBytes:    wantUpload,
	}); err != nil {
		t.Fatal(err)
	}
	_ = st1.Close()

	// Reopen store and RestoreFromStore.
	st2, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()

	cfg := gdl.DefaultConfig()
	cfg.Dir = relDir
	client, err := gdl.NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	mgr := gdl.NewManager(client)
	defer mgr.Shutdown()
	mgr.SetStore(st2)
	if err := mgr.RestoreFromStore(); err != nil {
		t.Fatalf("RestoreFromStore: %v", err)
	}

	for _, gid := range []string{poisonedHashGID, poisonedDoubleGID} {
		snap, ok := mgr.Get(gid)
		if !ok {
			t.Fatalf("task %s missing after RestoreFromStore", gid)
		}
		if snap.Out != "" {
			t.Fatalf("expected legacy poisoned Out healed to empty for %s, got %q", gid, snap.Out)
		}
		if snap.FileMissing {
			t.Fatalf("expected FileMissing=false after restore for %s", gid)
		}
		if snap.InfoHash != meta.InfoHash.Hex() {
			t.Fatalf("InfoHash = %q, want %q", snap.InfoHash, meta.InfoHash.Hex())
		}
		if snap.Progress.CompletedBytes != 32*1024 {
			t.Fatalf("CompletedBytes = %d, want 32768", snap.Progress.CompletedBytes)
		}
		if snap.Progress.UploadBytes != wantUpload {
			t.Fatalf("UploadBytes = %d, want %d", snap.Progress.UploadBytes, wantUpload)
		}
		if snap.BTSnapshot == nil || len(snap.BTSnapshot.Files) != 1 || snap.BTSnapshot.Bitfield == "" {
			t.Fatalf("expected offline BTSnapshot restored for %s, got %+v", gid, snap.BTSnapshot)
		}
		if got := mgr.ResolveOutPath(snap); got != filepath.Join(relDir, "linux.iso") {
			t.Fatalf("ResolveOutPath(%s) = %q, want %q", gid, got, filepath.Join(relDir, "linux.iso"))
		}
	}
}
