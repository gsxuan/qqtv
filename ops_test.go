package main

import (
	"archive/zip"
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func restoreTestZip(t *testing.T, names, data []string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for i, name := range names {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(w, data[i]); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

const validRestoreStore = `{"settings":{},"titles":{},"sources":{},"skills":{}}`

func TestBackupRoundtripSubtitlesAndMemorySnapshot(t *testing.T) {
	a := newLifecycleTestApp(t)
	if err := os.MkdirAll(a.subtitlesDir(), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(a.subtitlesDir(), "sub-test.vtt"), []byte("WEBVTT\n\nsubtitle"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(a.mediaDir, "large-video.mp4"), []byte("not a backup asset"), 0644); err != nil {
		t.Fatal(err)
	}
	a.db.mu.Lock()
	a.db.data.Subtitles["title"] = []*SubtitleRec{{ID: "sub-test", TitleID: "title", File: "sub-test.vtt"}}
	a.db.data.Favorites["user"] = []Favorite{{TitleID: "title"}}
	a.db.mu.Unlock()
	raw, err := a.buildBackupZip()
	if err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, f := range zr.File {
		if f.Name == "media/subtitles/sub-test.vtt" {
			found = true
		}
		if strings.Contains(f.Name, "large-video") {
			t.Fatal("included downloaded media")
		}
	}
	if !found {
		t.Fatal("missing actual subtitle file")
	}
	b := newLifecycleTestApp(t)
	unknown := filepath.Join(b.skillsDir, "keep.txt")
	if err := os.WriteFile(unknown, []byte("keep"), 0644); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	b.handleRestore(w, httptest.NewRequest("POST", "/api/restore", bytes.NewReader(raw)))
	if w.Code != 200 {
		t.Fatalf("roundtrip restore: %d %s", w.Code, w.Body.String())
	}
	got, err := os.ReadFile(filepath.Join(b.subtitlesDir(), "sub-test.vtt"))
	if err != nil || string(got) != "WEBVTT\n\nsubtitle" {
		t.Fatalf("subtitle: %q %v", got, err)
	}
	b.db.mu.RLock()
	favorites := len(b.db.data.Favorites["user"])
	subtitles := len(b.db.data.Subtitles["title"])
	b.db.mu.RUnlock()
	if favorites != 1 || subtitles != 1 {
		t.Fatal("backup read stale disk instead of live snapshot")
	}
	if _, err := os.Stat(unknown); err != nil {
		t.Fatal("deleted unrelated data")
	}
}

func TestRestoreRejectsInvalidShapesAndDuplicateTargets(t *testing.T) {
	a := newLifecycleTestApp(t)
	cases := []struct {
		name        string
		names, data []string
	}{
		{"no-store", []string{"data/user.json"}, []string{`{}`}},
		{"store-null", []string{"store.json"}, []string{`null`}},
		{"store-array", []string{"store.json"}, []string{`[]`}},
		{"store-empty", []string{"store.json"}, []string{`{}`}},
		{"typed-field", []string{"store.json"}, []string{`{"settings":[],"titles":{},"sources":{},"skills":{}}`}},
		{"null-record", []string{"store.json"}, []string{`{"settings":{},"titles":{"x":null},"sources":{},"skills":{}}`}},
		{"duplicate-store", []string{"store.json", "store.json"}, []string{validRestoreStore, validRestoreStore}},
		{"subtitle-alias", []string{"store.json", "media/subtitles/x.vtt", "data/subtitles/x.vtt"}, []string{validRestoreStore, "first", "second"}},
		{"subtitle-case", []string{"store.json", "media/subtitles/x.vtt", "media/subtitles/X.vtt"}, []string{validRestoreStore, "first", "second"}},
		{"traversal", []string{"store.json", "media/subtitles/../x.vtt"}, []string{validRestoreStore, "bad"}},
		{"backslash", []string{"store.json", `skills\bad.json`}, []string{validRestoreStore, `{}`}},
		{"user-array", []string{"store.json", "data/user.json"}, []string{validRestoreStore, `[]`}},
		{"user-type", []string{"store.json", "data/user.json"}, []string{validRestoreStore, `{"downloads":[]}`}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := a.parseRestore(restoreTestZip(t, tc.names, tc.data)); err == nil {
				t.Fatal("accepted invalid restore")
			}
		})
	}
}

func TestRestoreEntryAndSizeLimits(t *testing.T) {
	a := newLifecycleTestApp(t)
	t.Run("subtitle", func(t *testing.T) {
		raw := restoreTestZip(t, []string{"store.json", "media/subtitles/large.vtt"}, []string{validRestoreStore, strings.Repeat("x", maxBackupAsset+1)})
		if _, err := a.parseRestore(raw); err == nil {
			t.Fatal("accepted oversized subtitle")
		}
	})
	t.Run("json", func(t *testing.T) {
		raw := restoreTestZip(t, []string{"store.json"}, []string{validRestoreStore + strings.Repeat(" ", maxBackupJSON)})
		if _, err := a.parseRestore(raw); err == nil {
			t.Fatal("accepted oversized JSON")
		}
	})
	t.Run("count", func(t *testing.T) {
		names, data := []string{"store.json"}, []string{validRestoreStore}
		for i := 0; i < maxBackupEntries; i++ {
			names = append(names, "unknown/"+strings.Repeat("x", i+1))
			data = append(data, "")
		}
		if _, err := a.parseRestore(restoreTestZip(t, names, data)); err == nil {
			t.Fatal("accepted too many entries")
		}
	})
	t.Run("total", func(t *testing.T) {
		names := []string{"store.json", "unknown/a", "unknown/b", "unknown/c", "unknown/d", "unknown/e"}
		part := strings.Repeat("x", 27<<20)
		raw := restoreTestZip(t, names, []string{validRestoreStore, part, part, part, part, part})
		if _, err := a.parseRestore(raw); err == nil {
			t.Fatal("accepted oversized decompressed total")
		}
	})
}

func TestRestoreSafetyBackupFailureDoesNotWrite(t *testing.T) {
	a := newLifecycleTestApp(t)
	if err := os.WriteFile(filepath.Join(a.root, "backups"), []byte("blocks backup directory"), 0644); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	a.handleRestore(w, httptest.NewRequest("POST", "/api/restore", bytes.NewReader(restoreTestZip(t, []string{"store.json"}, []string{validRestoreStore}))))
	if w.Code != 500 {
		t.Fatalf("backup failure status: %d", w.Code)
	}
	if _, err := os.Stat(a.db.path); !os.IsNotExist(err) {
		t.Fatal("restore wrote before safety backup")
	}
}

func TestRestoreWriteFailureRollsBackTouchedFiles(t *testing.T) {
	dir := t.TempDir()
	oldPath, newPath, failPath := filepath.Join(dir, "old.json"), filepath.Join(dir, "new.json"), filepath.Join(dir, "fail.json")
	if err := os.WriteFile(oldPath, []byte("old"), 0644); err != nil {
		t.Fatal(err)
	}
	items := []restoreItem{{oldPath, []byte("changed")}, {newPath, []byte("created")}, {failPath, []byte("failed")}}
	_, err := applyRestoreItems(items, func(path string, data []byte) error {
		if path == failPath {
			return errors.New("disk full")
		}
		return atomicWrite(path, data)
	})
	if err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("write failure: %v", err)
	}
	got, err := os.ReadFile(oldPath)
	if err != nil || string(got) != "old" {
		t.Fatal("failed to restore overwritten file")
	}
	if _, err := os.Stat(newPath); !os.IsNotExist(err) {
		t.Fatal("failed to remove new file on rollback")
	}
}

func TestRestoreRefusesActiveDownloads(t *testing.T) {
	a := newLifecycleTestApp(t)
	a.dl.cancel["active"] = func() {}
	defer delete(a.dl.cancel, "active")
	w := httptest.NewRecorder()
	a.handleRestore(w, httptest.NewRequest("POST", "/api/restore", bytes.NewReader(restoreTestZip(t, []string{"store.json"}, []string{validRestoreStore}))))
	if w.Code != 409 {
		t.Fatalf("active download restore status: %d", w.Code)
	}
	if _, err := os.Stat(a.db.path); !os.IsNotExist(err) {
		t.Fatal("active restore wrote data")
	}
}

func TestNotifyLifecycleAndBound(t *testing.T) {
	a := newLifecycleTestApp(t)
	started := make(chan struct{}, cap(notifySlots))
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		_, _ = w.Write([]byte("x"))
		w.(http.Flusher).Flush()
		started <- struct{}{}
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer srv.Close()
	defer close(release)
	a.gw.client = localIdleClient(time.Second)
	defer a.gw.client.CloseIdleConnections()
	a.db.mu.Lock()
	a.db.data.Settings.Notify.Enabled = true
	a.db.data.Settings.Notify.WebhookURL = srv.URL
	a.db.mu.Unlock()
	before := metrics.notifyFails.Load()
	for i := 0; i < cap(notifySlots)+2; i++ {
		a.notify("test", "local only")
	}
	for i := 0; i < cap(notifySlots); i++ {
		select {
		case <-started:
		case <-time.After(time.Second):
			a.cancel()
			t.Fatal("notification did not start")
		}
	}
	if metrics.notifyFails.Load()-before < 2 {
		t.Fatal("unbounded notification fanout")
	}
	a.cancel()
	waitBackground(t, a)
	if len(notifySlots) != 0 {
		t.Fatal("notifications retained slots after shutdown")
	}
}

type backupZeroReader struct{}

func (backupZeroReader) Read(p []byte) (int, error) { clear(p); return len(p), nil }

func TestRestoreUploadLimit(t *testing.T) {
	a := newLifecycleTestApp(t)
	w := httptest.NewRecorder()
	a.handleRestore(w, httptest.NewRequest("POST", "/api/restore", io.LimitReader(backupZeroReader{}, maxRestoreUpload+1)))
	if w.Code != 413 {
		t.Fatalf("upload limit status: %d %s", w.Code, w.Body.String())
	}
}
