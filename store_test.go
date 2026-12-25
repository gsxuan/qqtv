package main

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newTestDB(t *testing.T) *DB {
	t.Helper()
	db, err := OpenDB(filepath.Join(t.TempDir(), "store.json"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	return db
}

func TestCorruptShardsAreRejected(t *testing.T) {
	for _, name := range []string{"progress.json", "ai.json", "user.json"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.Mkdir(filepath.Join(dir, "data"), 0755); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "data", name)
			for _, raw := range []string{"{bad", "null", "", "[]"} {
				if err := os.WriteFile(path, []byte(raw), 0644); err != nil {
					t.Fatal(err)
				}
				if db, err := OpenDB(filepath.Join(dir, "store.json")); err == nil {
					db.Close()
					t.Fatalf("accepted %q", raw)
				}
				got, err := os.ReadFile(path)
				if err != nil || string(got) != raw {
					t.Fatalf("corrupt shard changed: %q %v", got, err)
				}
			}
		})
	}
}

func TestQueuedProgressIsCoalesced(t *testing.T) {
	dir := t.TempDir()
	db := &DB{path: filepath.Join(dir, "store.json"), dataDir: filepath.Join(dir, "data"), data: newDBData()}
	for i := 0; i < 100; i++ {
		db.UpsertProgress(Progress{DeviceID: "d", TitleID: "t", PositionSec: float64(i)})
	}
	if len(db.pending) != 1 {
		t.Fatalf("pending writes: %d", len(db.pending))
	}
	if err := db.FlushPersistence(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(db.dataDir, "progress.json"))
	if err != nil {
		t.Fatal(err)
	}
	var shard progressShard
	if err := json.Unmarshal(data, &shard); err != nil {
		t.Fatal(err)
	}
	if shard.Progress[progressKey("d", "t")].PositionSec != 99 {
		t.Fatal("latest progress not persisted")
	}
}

func TestPersistenceFailureIsNotSuccessfulResponse(t *testing.T) {
	dir := t.TempDir()
	parent := filepath.Join(dir, "blocked")
	if err := os.WriteFile(parent, []byte("file"), 0644); err != nil {
		t.Fatal(err)
	}
	db := &DB{path: filepath.Join(parent, "store.json"), dataDir: filepath.Join(parent, "data"), data: newDBData()}
	a := &App{db: db}
	h := a.persistenceMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		db.UpdateSecurity(func(c *SecurityConfig) { c.Username = "admin" })
		http.SetCookie(w, &http.Cookie{Name: "qqtv_auth", Value: "not-a-real-token"})
		writeJSON(w, 200, map[string]any{"ok": true})
	}))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/test", strings.NewReader("{}")))
	if w.Code != 500 || w.Header().Get("Set-Cookie") != "" {
		t.Fatalf("code=%d cookie=%q", w.Code, w.Header().Get("Set-Cookie"))
	}
	if db.PersistenceError() == nil {
		t.Fatal("missing persistence error")
	}
	if err := os.Remove(parent); err != nil {
		t.Fatal(err)
	}
	if err := db.FlushPersistence(); err != nil {
		t.Fatal(err)
	}
	if db.PersistenceError() != nil {
		t.Fatal("error did not clear after successful retry")
	}
}

func TestQueuedIODoesNotBlockDatabaseReaders(t *testing.T) {
	db := newTestDB(t)
	db.UpdateSecurity(func(c *SecurityConfig) { c.Username = "admin" })
	db.writeMu.Lock()
	flushed := make(chan error, 1)
	go func() { flushed <- db.FlushPersistence() }()
	read := make(chan SecurityConfig, 1)
	go func() { read <- db.GetSecurity() }()
	select {
	case c := <-read:
		if c.Username != "admin" {
			t.Error("wrong security state")
		}
	case <-time.After(time.Second):
		t.Error("disk writer blocked database reader")
	}
	db.writeMu.Unlock()
	if err := <-flushed; err != nil {
		t.Fatal(err)
	}
}

func TestCloseFlushesProgress(t *testing.T) {
	dir := t.TempDir()
	db, err := OpenDB(filepath.Join(dir, "store.json"))
	if err != nil {
		t.Fatal(err)
	}
	db.UpsertProgress(Progress{DeviceID: "d", TitleID: "t", PositionSec: 42})
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "data", "progress.json"))
	if err != nil || !strings.Contains(string(data), `"positionSec":42`) {
		t.Fatalf("progress: %s, %v", data, err)
	}
}

func TestSecurityCopiesAreIndependent(t *testing.T) {
	db := newTestDB(t)
	db.UpdateSecurity(func(c *SecurityConfig) {
		c.RevokedTokens = map[string]int64{"hash": 123}
		c.AllowedOrigins = []string{"https://example.test"}
	})
	c := db.GetSecurity()
	c.RevokedTokens["hash"] = 999
	c.AllowedOrigins[0] = "changed"
	actual := db.GetSecurity()
	if actual.RevokedTokens["hash"] != 123 || actual.AllowedOrigins[0] != "https://example.test" {
		t.Fatal("mutable security state escaped lock")
	}
}

func TestRunListenerFailureStopsWorkers(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "skills"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "skills", "empty.json"), []byte(`{"id":"empty","name":"Empty","type":"catalog","items":[]}`), 0644); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- run(listener.Addr().String(), root) }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("occupied listener was accepted")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("listener failure did not stop background workers")
	}
}
