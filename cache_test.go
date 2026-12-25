package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBatchCacheQueuesDeduplicatesAndResolvesEpisodes(t *testing.T) {
	a := newLifecycleTestApp(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "video/mp4")
		_, _ = w.Write([]byte("fake-episode-" + r.URL.Path))
	}))
	defer srv.Close()
	a.gw.client = localIdleClient(time.Second)
	defer a.gw.client.CloseIdleConnections()
	a.db.ReplaceDynamicTitle(&Title{ID: "series", Title: "缓存测试剧", SkillID: "test"}, []*Source{{
		ID: "s1", TitleID: "series", SkillID: "test", Label: "主线", Kind: "mp4",
		URL: srv.URL + "/1.mp4", Enabled: true, InSkill: true,
		Episodes: []Episode{{Name: "第01集", URL: srv.URL + "/1.mp4"}, {Name: "第02集", URL: srv.URL + "/2.mp4"}},
	}})

	w := httptest.NewRecorder()
	a.handleDownloads(w, httptest.NewRequest(http.MethodPost, "/api/downloads", strings.NewReader(`{"sourceId":"s1","episodeIndexes":[0,1,0]}`)))
	if w.Code != http.StatusOK {
		t.Fatalf("batch cache status=%d body=%s", w.Code, w.Body.String())
	}
	var resp struct {
		Tasks    []*DownloadTask `json:"tasks"`
		Existing []*DownloadTask `json:"existing"`
		Queued   int             `json:"queued"`
		Failed   []any           `json:"failed"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Queued != 2 || len(resp.Tasks) != 2 || len(resp.Failed) != 0 {
		t.Fatalf("batch response = %+v", resp)
	}
	waitBackground(t, a)
	done := a.db.ListDownloads()
	if len(done) != 2 {
		t.Fatalf("downloads = %d, want 2", len(done))
	}
	for _, task := range done {
		if task.Status != "done" || task.LocalRef == "" {
			t.Fatalf("task not finished: %+v", task)
		}
		if _, ok := mediaPath(a.mediaDir, task.LocalRef); !ok {
			t.Fatalf("missing local ref %q", task.LocalRef)
		}
	}
	if _, err := os.Stat(mustMediaPath(t, a.mediaDir, done[0].LocalRef)); err != nil {
		t.Fatalf("cached file missing: %v", err)
	}

	w = httptest.NewRecorder()
	a.handleDownloads(w, httptest.NewRequest(http.MethodPost, "/api/downloads", strings.NewReader(`{"sourceId":"s1","episodeIndexes":[0,1]}`)))
	if w.Code != http.StatusOK {
		t.Fatalf("repeat cache status=%d body=%s", w.Code, w.Body.String())
	}
	resp = struct {
		Tasks    []*DownloadTask `json:"tasks"`
		Existing []*DownloadTask `json:"existing"`
		Queued   int             `json:"queued"`
		Failed   []any           `json:"failed"`
	}{}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Queued != 0 || len(resp.Existing) != 2 {
		t.Fatalf("repeat cache response = %+v", resp)
	}
	if len(a.db.ListDownloads()) != 2 {
		t.Fatalf("duplicate tasks cached: %d", len(a.db.ListDownloads()))
	}

	w = httptest.NewRecorder()
	a.handleDownloads(w, httptest.NewRequest(http.MethodPost, "/api/downloads", strings.NewReader(`{"sourceId":"s1","episodeIndexes":[9]}`)))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("out-of-range cache status=%d body=%s", w.Code, w.Body.String())
	}

	w = httptest.NewRecorder()
	a.handleDownloads(w, httptest.NewRequest(http.MethodPost, "/api/downloads", strings.NewReader(`{"sourceId":"s1","episodeIndex":0}`)))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"existing":true`) {
		t.Fatalf("single dedup status=%d body=%s", w.Code, w.Body.String())
	}
}

func mustMediaPath(t *testing.T, mediaDir, ref string) string {
	t.Helper()
	p, ok := mediaPath(mediaDir, ref)
	if !ok {
		t.Fatalf("invalid media ref %q", ref)
	}
	return p
}

func TestCacheViewClearAndSegmentCacheToggle(t *testing.T) {
	a := newLifecycleTestApp(t)
	segDir := filepath.Join(a.root, "cache", "segments")
	if err := os.MkdirAll(segDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(segDir, "one.bin"), make([]byte, 100), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(segDir, "one.ct"), []byte("video"), 0644); err != nil {
		t.Fatal(err)
	}

	localDir := filepath.Join(a.mediaDir, "downloads", "缓存测试剧")
	if err := os.MkdirAll(localDir, 0755); err != nil {
		t.Fatal(err)
	}
	localFile := filepath.Join(localDir, "第01集.mp4")
	if err := os.WriteFile(localFile, make([]byte, 50), 0644); err != nil {
		t.Fatal(err)
	}
	doneTask := &DownloadTask{ID: "dl-done", TitleID: "t1", TitleName: "缓存测试剧", SourceID: "s1", EpisodeIndex: 0, EpisodeName: "第01集", Status: "done", Bytes: 50, LocalRef: "local:downloads/缓存测试剧/第01集.mp4"}
	a.db.SaveDownload(doneTask)
	a.addDownloadSource(doneTask, doneTask.LocalRef)
	a.db.SaveDownload(&DownloadTask{ID: "dl-active", TitleID: "t1", TitleName: "缓存测试剧", SourceID: "s1", EpisodeIndex: 1, Status: "queued", Bytes: 0})
	activeDir := filepath.Join(a.mediaDir, "downloads", "dl-active")
	if err := os.MkdirAll(activeDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(activeDir, "seg_00000.ts"), []byte("partial"), 0644); err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	a.handleCache(rec, httptest.NewRequest(http.MethodGet, "/api/cache", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("cache status=%d body=%s", rec.Code, rec.Body.String())
	}
	var view struct {
		SegmentCache struct {
			Bytes   int64 `json:"bytes"`
			Files   int   `json:"files"`
			LimitMB int   `json:"limitMB"`
			Enabled bool  `json:"enabled"`
		} `json:"segmentCache"`
		Downloads struct {
			Total     int   `json:"total"`
			Done      int   `json:"done"`
			Active    int   `json:"active"`
			DiskBytes int64 `json:"diskBytes"`
		} `json:"downloads"`
		TotalBytes int64 `json:"totalBytes"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if view.SegmentCache.Bytes != 105 || view.SegmentCache.Files != 2 || view.SegmentCache.LimitMB != 128 || !view.SegmentCache.Enabled {
		t.Fatalf("segment cache view = %+v", view.SegmentCache)
	}
	if view.Downloads.Total != 2 || view.Downloads.Done != 1 || view.Downloads.Active != 1 || view.Downloads.DiskBytes < 57 {
		t.Fatalf("downloads view = %+v", view.Downloads)
	}
	if view.TotalBytes != view.SegmentCache.Bytes+view.Downloads.DiskBytes {
		t.Fatalf("total bytes = %d", view.TotalBytes)
	}

	rec = httptest.NewRecorder()
	a.handleClearSegmentCache(rec, httptest.NewRequest(http.MethodDelete, "/api/cache/segments", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"removed":2`) {
		t.Fatalf("clear segments status=%d body=%s", rec.Code, rec.Body.String())
	}
	if entries, err := os.ReadDir(segDir); err != nil || len(entries) != 0 {
		t.Fatalf("segments not cleared: %v entries=%d", err, len(entries))
	}

	rec = httptest.NewRecorder()
	a.handleClearFinishedDownloads(rec, httptest.NewRequest(http.MethodDelete, "/api/cache/downloads", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"removed":1`) {
		t.Fatalf("clear downloads status=%d body=%s", rec.Code, rec.Body.String())
	}
	if a.db.GetDownload("dl-done") != nil || a.db.GetDownload("dl-active") == nil {
		t.Fatal("finished cache task should be removed and active task preserved")
	}
	if a.db.GetSource("dl-dl-done") != nil || a.db.GetSource("dl-done") != nil {
		t.Fatal("finished cache local source should be removed")
	}
	if _, err := os.Stat(localFile); !os.IsNotExist(err) {
		t.Fatalf("cached file still exists: %v", err)
	}
	if _, err := os.Stat(filepath.Join(activeDir, "seg_00000.ts")); err != nil {
		t.Fatalf("active task files were removed: %v", err)
	}

	rec = httptest.NewRecorder()
	a.handlePlaybackConfig(rec, httptest.NewRequest(http.MethodPost, "/api/playback/config", strings.NewReader(`{"segmentCacheMB":0}`)))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"segmentCacheMB":0`) {
		t.Fatalf("disable segment cache status=%d body=%s", rec.Code, rec.Body.String())
	}
	if a.db.GetPlayback().segmentCacheMB() != 0 {
		t.Fatal("segment cache should be disabled")
	}
	rec = httptest.NewRecorder()
	a.handlePlaybackConfig(rec, httptest.NewRequest(http.MethodPost, "/api/playback/config", strings.NewReader(`{"segmentCacheMB":32}`)))
	if rec.Code != http.StatusOK || a.db.GetPlayback().segmentCacheMB() != 32 {
		t.Fatalf("enable segment cache status=%d body=%s", rec.Code, rec.Body.String())
	}
}
