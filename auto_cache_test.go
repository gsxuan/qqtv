package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestWatchedSeriesAutoSubscribedAndCachesNewEpisodes(t *testing.T) {
	a := newLifecycleTestApp(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "video/mp4")
		_, _ = w.Write([]byte("fake-mp4-data"))
	}))
	defer srv.Close()
	a.gw.client = localIdleClient(time.Second)
	defer a.gw.client.CloseIdleConnections()

	episodes := []Episode{
		{Name: "第01集", URL: srv.URL + "/1.mp4"},
		{Name: "第02集", URL: srv.URL + "/2.mp4"},
		{Name: "第03集", URL: srv.URL + "/3.mp4"},
	}
	a.db.ReplaceDynamicTitle(&Title{ID: "series-1", Title: "测试剧", Year: 2026, SkillID: "test-skill"}, []*Source{
		{ID: "s1", TitleID: "series-1", SkillID: "test-skill", Label: "主线", Kind: "mp4", URL: episodes[0].URL, Enabled: true, InSkill: true, Episodes: episodes},
	})
	a.db.UpsertProgress(Progress{
		DeviceID: "dev1", TitleID: "series-1", SourceID: "s1",
		PositionSec: 30, DurationSec: 600, EpisodeIndex: 1, EpisodeName: "第02集", EpisodeCount: 2,
	})

	a.db.ReplaceDynamicTitle(&Title{ID: "movie-1", Title: "电影", SkillID: "test-skill"}, []*Source{
		{ID: "m1", TitleID: "movie-1", SkillID: "test-skill", Label: "源", Kind: "mp4", URL: srv.URL + "/movie.mp4", Enabled: true, InSkill: true},
	})
	a.db.UpsertProgress(Progress{DeviceID: "dev1", TitleID: "movie-1", SourceID: "m1", PositionSec: 10, DurationSec: 100})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	updated, checked := a.checkFollows(ctx)
	if updated != 1 || checked != 1 {
		t.Fatalf("first check updated=%d checked=%d, want 1/1", updated, checked)
	}
	if a.db.GetFollow("dev1", "movie-1") != nil {
		t.Fatal("single-episode movie should not be auto-subscribed")
	}
	f := a.db.GetFollow("dev1", "series-1")
	if f == nil || !f.AutoCache || !f.AutoSubscribed {
		t.Fatalf("watched series was not auto-subscribed with auto cache: %+v", f)
	}
	if f.LastEpisodeCount != 3 || !strings.Contains(f.LastMessage, "已自动缓存 1 集") {
		t.Fatalf("follow state not updated after auto cache: %+v", f)
	}

	var tasks []*DownloadTask
	deadline := time.Now().Add(5 * time.Second)
	for {
		tasks = a.db.ListDownloads()
		if len(tasks) == 1 && tasks[0].Status == "done" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("auto cache download did not finish: %+v", tasks)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if tasks[0].EpisodeName != "第03集" || !tasks[0].Auto || tasks[0].TitleID != "series-1" {
		t.Fatalf("unexpected auto cache task: %+v", tasks[0])
	}

	updated, checked = a.checkFollows(ctx)
	if updated != 0 || checked != 1 {
		t.Fatalf("second check updated=%d checked=%d, want 0/1", updated, checked)
	}
	if len(a.db.ListDownloads()) != 1 {
		t.Fatalf("second check enqueued duplicate downloads: %d", len(a.db.ListDownloads()))
	}

	mux := http.NewServeMux()
	a.registerAPI(mux)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/titles/series-1?deviceId=dev1", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("detail status=%d body=%s", w.Code, w.Body.String())
	}
	var detail struct {
		Following        bool   `json:"following"`
		AutoCache        bool   `json:"autoCache"`
		EpisodeUpdatedAt string `json:"episodeUpdatedAt"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if !detail.Following || !detail.AutoCache || detail.EpisodeUpdatedAt == "" {
		t.Fatalf("detail missing auto cache/update time fields: %+v", detail)
	}
}

func TestFollowAutoCacheToggleAndDefaults(t *testing.T) {
	a := newLifecycleTestApp(t)
	a.db.ReplaceDynamicTitle(&Title{ID: "series-2", Title: "测试剧 2", SkillID: "test-skill"}, []*Source{
		{ID: "s2", TitleID: "series-2", SkillID: "test-skill", Label: "源", Kind: "mp4", URL: "https://example.com/a.mp4", Enabled: true, InSkill: true, Episodes: []Episode{{Name: "第01集"}, {Name: "第02集"}}},
	})
	post := func(body string) *Follow {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/follows", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		a.handleFollows(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("POST /api/follows = %d %s", w.Code, w.Body.String())
		}
		var out struct {
			Follow *Follow `json:"follow"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out.Follow
	}

	created := post(`{"deviceId":"dev","titleId":"series-2"}`)
	if created == nil || !created.AutoCache || created.AutoSubscribed {
		t.Fatalf("new follow should default to auto cache: %+v", created)
	}
	before := *a.db.GetFollow("dev", "series-2")

	off := post(`{"deviceId":"dev","titleId":"series-2","autoCache":false}`)
	if off == nil || off.AutoCache || off.LastEpisodeCount != before.LastEpisodeCount || !off.CreatedAt.Equal(before.CreatedAt) {
		t.Fatalf("toggle off changed unrelated follow state: before=%+v after=%+v", before, off)
	}
	post(`{"deviceId":"dev","titleId":"series-2","read":true}`)
	if f := a.db.GetFollow("dev", "series-2"); f.AutoCache || f.Unread != 0 {
		t.Fatalf("mark read unexpectedly changed auto cache: %+v", f)
	}
	on := post(`{"deviceId":"dev","titleId":"series-2","autoCache":true}`)
	if on == nil || !on.AutoCache || on.LastEpisodeCount != before.LastEpisodeCount {
		t.Fatalf("toggle on failed: %+v", on)
	}
}

func TestFollowOptOutPreventsAutoResubscribe(t *testing.T) {
	a := newLifecycleTestApp(t)
	a.db.ReplaceDynamicTitle(&Title{ID: "series-3", Title: "测试剧 3", SkillID: "test-skill"}, []*Source{
		{ID: "s3", TitleID: "series-3", SkillID: "test-skill", Label: "源", Kind: "mp4", URL: "https://example.com/c.mp4", Enabled: true, InSkill: true, Episodes: []Episode{{Name: "第01集"}, {Name: "第02集"}}},
	})
	a.db.UpsertProgress(Progress{DeviceID: "dev", TitleID: "series-3", SourceID: "s3", EpisodeIndex: 0, EpisodeName: "第01集", EpisodeCount: 2})

	ctx := context.Background()
	a.checkFollows(ctx)
	if f := a.db.GetFollow("dev", "series-3"); f == nil || !f.AutoSubscribed {
		t.Fatalf("expected watched series auto-subscribed: %+v", f)
	}
	req := httptest.NewRequest(http.MethodDelete, "/api/follows/series-3?deviceId=dev", nil)
	req.SetPathValue("titleId", "series-3")
	w := httptest.NewRecorder()
	a.handleFollows(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("cancel follow status=%d body=%s", w.Code, w.Body.String())
	}
	a.checkFollows(ctx)
	if f := a.db.GetFollow("dev", "series-3"); f != nil {
		t.Fatalf("canceled watch subscription was recreated: %+v", f)
	}
	req = httptest.NewRequest(http.MethodPost, "/api/follows", strings.NewReader(`{"deviceId":"dev","titleId":"series-3"}`))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	a.handleFollows(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("re-follow status=%d body=%s", w.Code, w.Body.String())
	}
	if f := a.db.GetFollow("dev", "series-3"); f == nil || f.AutoSubscribed {
		t.Fatalf("manual re-follow should clear opt-out and not be auto flag: %+v", f)
	}
	if a.db.FollowOptedOut("dev", "series-3") {
		t.Fatal("manual re-follow kept opt-out")
	}
}
