package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type hotTestResp struct {
	Items      []hotItem `json:"items"`
	Refreshing bool      `json:"refreshing"`
	UpdatedAt  string    `json:"updatedAt"`
	Error      string    `json:"error"`
}

func newHotTestApp(t *testing.T, handler http.HandlerFunc) (*App, *httptest.Server) {
	t.Helper()
	root := t.TempDir()
	db, err := OpenDB(filepath.Join(root, "store.json"))
	if err != nil {
		t.Fatal(err)
	}
	db.UpdateSecurity(func(config *SecurityConfig) { config.AllowPrivateUpstream = true })
	srv := httptest.NewServer(handler)
	ctx, cancel := context.WithCancel(context.Background())
	a := &App{root: root, db: db, xptx: newXptxState(), gw: &Gateway{client: srv.Client()}, ctx: ctx, cancel: cancel}
	t.Cleanup(func() {
		a.stopBackground()
		_ = db.Close()
		srv.Close()
	})
	return a, srv
}

func setMockHotSkills(a *App, base string, includeAdult bool) {
	skill := &XptxSkill{ID: "mock", Name: "模拟源", IncludeAdult: includeAdult}
	add := func(key, name, provider string, cfg func(*XptxSite)) {
		site := &XptxSite{
			Key: key, SkillID: skill.ID, SkillName: skill.Name, Name: name, Type: 1,
			API: base + "?p=" + provider, TimeoutSec: 3, Enabled: true, Supported: true, Searchable: true,
		}
		if cfg != nil {
			cfg(site)
		}
		skill.Sites = append(skill.Sites, site)
	}
	add("mock:a", "甲站", "1", nil)
	add("mock:b", "乙站", "2", nil)
	add("mock:c", "丙站", "3", nil)
	add("mock:cloud", "云站", "4", nil)
	add("mock:adult", "成人站", "adult", func(s *XptxSite) { s.Adult = true })
	add("mock:off", "停用站", "disabled", func(s *XptxSite) { s.Enabled = false })
	a.setXptxSkills(map[string]*XptxSkill{skill.ID: skill})
}

func hotRespFor(a *App, dev, query string) hotTestResp {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/hot?deviceId="+dev+query, nil)
	a.handleHot(rec, req)
	var out hotTestResp
	if rec.Code != http.StatusOK {
		panic(fmt.Sprintf("hot status = %d", rec.Code))
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		panic(err)
	}
	return out
}

func waitHot(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for hot refresh")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestHotUsesOnlineSourcesInsteadOfWatchHistory(t *testing.T) {
	var mu sync.Mutex
	hits := map[string]int{}
	authQuery := map[string]bool{}
	handler := func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Query().Get("p")
		mu.Lock()
		hits[p]++
		if r.URL.Query().Get("ac") == "videolist" && r.URL.Query().Get("pg") == "1" && r.URL.Query().Get("wd") == "" {
			authQuery[p] = true
		}
		mu.Unlock()
		switch p {
		case "1":
			_, _ = w.Write([]byte(`{"list":[
				{"vod_name":"热播剧甲","vod_year":"2026","type_name":"国产剧","vod_pic":"https://img.example/a.jpg","vod_remarks":"更新至第08集","vod_time":"2026-12-18 10:00:00","vod_play_from":"主线$$$云播","vod_play_url":"第1集$https://cdn1.example/a/1.m3u8#第2集$https://cdn1.example/a/2.m3u8$$$第1集$https://page.example/cloud/1"},
				{"vod_name":"同名片","vod_year":"2026","type_name":"国产剧","vod_time":"2026-12-18 09:00:00","vod_play_url":"正片$https://cdn1.example/same2026.m3u8"},
				{"vod_name":"仅云播","vod_year":"2026","type_name":"国产剧","vod_play_url":"正片$https://page.example/cloud/only"}
			]}`))
		case "2":
			_, _ = w.Write([]byte(`{"list":[
				{"vod_name":"热播剧甲","vod_year":"2026","type_name":"内地剧","vod_remarks":"第2集","vod_time":"2026-12-18 11:00:00","vod_play_url":"第1集$https://cdn2.example/a/1.m3u8#第2集$https://cdn2.example/a/2.m3u8"},
				{"vod_name":"同名片","vod_year":"2025","type_name":"国产剧","vod_time":"2026-12-18 08:00:00","vod_play_url":"正片$https://cdn2.example/same2025.m3u8"},
				{"vod_name":"热播剧甲","vod_year":"2026","type_name":"电影","vod_time":"2026-12-18 07:00:00","vod_play_url":"正片$https://cdn2.example/movie.m3u8"}
			]}`))
		case "3":
			_, _ = w.Write([]byte(`{"list":[
				{"vod_name":"热播剧甲","vod_year":"2026","type_name":"国产剧","vod_time":"2026-12-18 12:00:00","vod_play_url":"正片$https://cdn3.example/a/1.m3u8"}
			]}`))
		case "4":
			_, _ = w.Write([]byte(`{"list":[{"vod_name":"仅云播","vod_year":"2026","type_name":"国产剧","vod_play_url":"正片$https://page.example/only"}]}`))
		case "adult", "disabled":
			_, _ = w.Write([]byte(`{"list":[{"vod_name":"不应出现","vod_year":"2026","type_name":"国产剧","vod_play_url":"正片$https://cdn.example/bad.m3u8"}]}`))
		default:
			_, _ = w.Write([]byte(`{"list":[]}`))
		}
	}
	a, base := newHotTestApp(t, handler)
	setMockHotSkills(a, base.URL, false)

	// A watched catalog title must never be pulled into the online hot list.
	a.db.mu.Lock()
	a.db.data.Titles["local-hist"] = &Title{ID: "local-hist", Title: "历史看过", Year: 2020}
	a.db.data.Sources["local-hist#s"] = &Source{
		ID: "local-hist#s", TitleID: "local-hist", SkillID: "local", Label: "本地", Kind: "mp4",
		URL: "https://cdn.example/local.mp4", Enabled: true, InSkill: true, Episodes: []Episode{{Name: "正片", URL: "https://cdn.example/local.mp4"}},
	}
	a.db.mu.Unlock()
	a.db.UpsertProgress(Progress{DeviceID: "dev1", TitleID: "local-hist", SourceID: "local-hist#s", PositionSec: 30, DurationSec: 100, EpisodeName: "正片", EpisodeCount: 1})

	if err := a.refreshHotSync(context.Background()); err != nil {
		t.Fatal(err)
	}
	resp := hotRespFor(a, "dev1", "")
	if len(resp.Items) < 3 {
		t.Fatalf("items = %d, want aggregated online titles: %+v", len(resp.Items), resp.Items)
	}
	if resp.Items[0].Title.Title != "热播剧甲" || resp.Items[0].SiteCount != 3 || resp.Items[0].SourceCount != 3 {
		t.Fatalf("top hot item = %+v", resp.Items[0].Title)
	}
	if resp.Items[0].Year != 2026 || resp.Items[0].Reason != "网络热播" || resp.Items[0].EpisodeCount != 2 || resp.Items[0].LatestEpisode != "第2集" {
		t.Fatalf("top hot metadata = %+v", resp.Items[0])
	}
	if resp.Items[0].Title.TypeName != "国产剧" {
		t.Fatalf("top hot typeName = %q, want 国产剧", resp.Items[0].Title.TypeName)
	}
	seenTitles := map[string]bool{}
	for _, it := range resp.Items {
		if it.Title.Title == "历史看过" || it.Title.Title == "仅云播" || it.Title.Title == "不应出现" {
			t.Fatalf("unexpected hot title %q", it.Title.Title)
		}
		seenTitles[fmt.Sprintf("%s|%d", it.Title.Title, it.Year)] = true
		srcs := a.db.SourcesForTitle(it.ID)
		if len(srcs) == 0 {
			t.Fatalf("hot title %s has no playable source", it.ID)
		}
		for _, s := range srcs {
			if !looksLikeDirectMedia(s.URL) {
				t.Fatalf("non-direct hot source stored: %s", s.URL)
			}
			if s.SkillID != hotSkillID || !s.InSkill || !s.Enabled {
				t.Fatalf("unexpected source metadata: %+v", s)
			}
		}
	}
	if !seenTitles["同名片|2026"] || !seenTitles["同名片|2025"] {
		t.Fatalf("same-name different-year works were merged or missing: %+v", seenTitles)
	}
	seriesCount := 0
	for _, it := range resp.Items {
		if it.Title.Title == "热播剧甲" {
			seriesCount++
			if it.Year != 2026 {
				t.Fatalf("热播剧甲 year = %d", it.Year)
			}
		}
	}
	if seriesCount != 2 {
		t.Fatalf("same-name different-kind works should stay separate: count=%d", seriesCount)
	}
	for _, it := range resp.Items {
		if it.Title.Title == "同名片" && it.SiteCount != 1 {
			t.Fatalf("同名片 should not merge across years/kinds: %+v", it)
		}
	}

	mu.Lock()
	if hits["adult"] != 0 || hits["disabled"] != 0 {
		t.Fatalf("adult/disabled sites were requested: %+v", hits)
	}
	if hits["1"] == 0 || hits["2"] == 0 || hits["3"] == 0 || !authQuery["1"] || !authQuery["2"] {
		t.Fatalf("expected list requests without wd: hits=%+v auth=%+v", hits, authQuery)
	}
	mu.Unlock()

	// Watch history on a hot title may show progress, but must not reorder the list.
	before := make([]string, 0, len(resp.Items))
	for _, it := range resp.Items {
		before = append(before, it.ID)
	}
	last := resp.Items[len(resp.Items)-1]
	a.db.UpsertProgress(Progress{DeviceID: "dev1", TitleID: last.ID, PositionSec: 80, DurationSec: 100, EpisodeName: "正片"})
	resp2 := hotRespFor(a, "dev1", "")
	if len(resp2.Items) != len(before) {
		t.Fatalf("hot item count changed after progress: %d vs %d", len(resp2.Items), len(before))
	}
	for i, it := range resp2.Items {
		if it.ID != before[i] {
			t.Fatalf("hot order changed by progress at %d: %s vs %s", i, it.ID, before[i])
		}
	}
	var foundProgress bool
	for _, it := range resp2.Items {
		if it.ID == last.ID && it.Progress != nil && it.Progress.PositionSec == 80 {
			foundProgress = true
		}
	}
	if !foundProgress {
		t.Fatal("device progress marker missing on hot card")
	}
}

func TestHotCategoryHelpersAndClassSelection(t *testing.T) {
	if got := hotCategoryOfTypeName("国产动漫", ""); got != "国漫" {
		t.Fatalf("国产动漫 category = %q", got)
	}
	if got := hotCategoryOfTypeName("日韩动漫", ""); got != "动漫" {
		t.Fatalf("日韩动漫 category = %q", got)
	}
	if got := hotCategoryOfTypeName("动作片", ""); got != "电影" {
		t.Fatalf("动作片 category = %q", got)
	}
	if got := hotCategoryOfTypeName("国产剧", ""); got != "电视剧" {
		t.Fatalf("国产剧 category = %q", got)
	}
	if got := hotCategoryOfTypeName("大陆综艺", ""); got != "综艺" {
		t.Fatalf("大陆综艺 category = %q", got)
	}
	if got := hotCategoryOfTypeName("纪录片", ""); got != "纪录片" {
		t.Fatalf("纪录片 category = %q", got)
	}
	classes := []hotClass{
		{ID: "10", Name: "喜剧片"},
		{ID: "11", Name: "动作片"},
		{ID: "12", Name: "欧美动漫"},
		{ID: "13", Name: "日韩动漫"},
		{ID: "14", Name: "国产动漫"},
		{ID: "15", Name: "大陆综艺"},
		{ID: "16", Name: "国产剧"},
		{ID: "17", Name: "纪录片"},
	}
	cases := map[string]string{
		"电视剧": "16", "电影": "11", "综艺": "15", "动漫": "13", "国漫": "14", "纪录片": "17",
	}
	for cat, want := range cases {
		if got := hotPickClassID(classes, cat); got != want {
			t.Fatalf("hotPickClassID(%s) = %q, want %q", cat, got, want)
		}
	}
	if got := hotPickClassID(classes, "国漫"); got == "13" {
		t.Fatal("国漫 must not fall back to non-domestic anime")
	}
}

func TestHotTopUpFetchesCategoryPagesToTwentyEach(t *testing.T) {
	classJSON := `{"class":[
		{"type_id":1,"type_name":"国产剧"},
		{"type_id":2,"type_name":"动作片"},
		{"type_id":3,"type_name":"大陆综艺"},
		{"type_id":4,"type_name":"日韩动漫"},
		{"type_id":5,"type_name":"国产动漫"},
		{"type_id":6,"type_name":"纪录片"},
		{"type_id":7,"type_name":"伦理片"}
	]}`
	categoryNames := map[string]string{"1": "国产剧", "2": "动作片", "3": "大陆综艺", "4": "日韩动漫", "5": "国产动漫", "6": "纪录片"}
	var mu sync.Mutex
	reqs := map[string]int{}
	handler := func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		ac, pg, typ, provider := q.Get("ac"), q.Get("pg"), q.Get("t"), q.Get("p")
		mu.Lock()
		reqs[ac+"|"+pg+"|"+typ+"|"+provider]++
		mu.Unlock()
		switch ac {
		case "list":
			_, _ = w.Write([]byte(classJSON))
		case "videolist":
			if typ == "" {
				_, _ = w.Write([]byte(fmt.Sprintf(`{"list":[{"vod_name":"首页剧%s","vod_year":"2026","type_name":"国产剧","vod_time":"2026-12-18 10:00:00","vod_play_url":"正片$https://cdn.example/first-%s.m3u8"}]}`, provider, provider)))
				return
			}
			tn := categoryNames[typ]
			if tn == "" {
				_, _ = w.Write([]byte(`{"list":[]}`))
				return
			}
			var items []map[string]any
			for i := 0; i < 20; i++ {
				items = append(items, map[string]any{
					"vod_name":     fmt.Sprintf("分类%s-%s-%02d", typ, provider, i),
					"vod_year":     "2026",
					"type_name":    tn,
					"vod_time":     "2026-12-18 10:00:00",
					"vod_play_url": fmt.Sprintf("正片$https://cdn.example/cat-%s-%s-%02d.m3u8", typ, provider, i),
				})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"list": items})
		default:
			_, _ = w.Write([]byte(`{"list":[]}`))
		}
	}
	a, base := newHotTestApp(t, handler)
	skill := &XptxSkill{ID: "mock", Name: "模拟源"}
	skill.Sites = []*XptxSite{
		{Key: "mock:1", SkillID: "mock", Name: "一号站", Type: 1, API: base.URL + "?p=1", TimeoutSec: 3, Enabled: true, Supported: true},
		{Key: "mock:2", SkillID: "mock", Name: "二号站", Type: 1, API: base.URL + "?p=2", TimeoutSec: 3, Enabled: true, Supported: true},
	}
	a.setXptxSkills(map[string]*XptxSkill{skill.ID: skill})
	if err := a.refreshHotSync(context.Background()); err != nil {
		t.Fatal(err)
	}
	resp := hotRespFor(a, "dev1", "&limit=240")
	if len(resp.Items) == 0 || len(resp.Items) > hotMaxTitles {
		t.Fatalf("hot items = %d, want 1..%d", len(resp.Items), hotMaxTitles)
	}
	counts := map[string]int{}
	for _, it := range resp.Items {
		if cat := hotCategoryOfTypeName(it.TypeName, ""); cat != "" {
			counts[cat]++
		}
	}
	for _, cat := range hotPriorityCategories {
		if counts[cat] < hotCategoryTarget {
			t.Fatalf("category %s has %d items, want >= %d (all=%v)", cat, counts[cat], hotCategoryTarget, counts)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if reqs["list|1||1"] == 0 || reqs["list|1||2"] == 0 {
		t.Fatalf("class maps were not fetched: %+v", reqs)
	}
	for typ := range categoryNames {
		if reqs["videolist|1|"+typ+"|1"] == 0 || reqs["videolist|1|"+typ+"|2"] == 0 {
			t.Fatalf("category page not fetched for type %s: %+v", typ, reqs)
		}
	}
	if reqs["videolist|1|7|1"] != 0 || reqs["videolist|1|7|2"] != 0 {
		t.Fatalf("adult category was requested: %+v", reqs)
	}
}

func TestHomeCategoryConfigNormalizesAndPersists(t *testing.T) {
	a := newLifecycleTestApp(t)
	get := func() ([]string, []string) {
		rec := httptest.NewRecorder()
		a.handleHomeConfig(rec, httptest.NewRequest(http.MethodGet, "/api/home/config", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET status = %d: %s", rec.Code, rec.Body.String())
		}
		var out struct {
			Categories []string `json:"categories"`
			Default    []string `json:"defaultCategories"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out.Categories, out.Default
	}
	cats, defs := get()
	if !reflect.DeepEqual(cats, defaultHotCategories) || !reflect.DeepEqual(defs, defaultHotCategories) {
		t.Fatalf("default config = %v / %v", cats, defs)
	}
	post := func(body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/home/config", strings.NewReader(body))
		a.handleHomeConfig(rec, req)
		return rec
	}
	rec := post(`{"categories":["国漫","动漫","电影","电视剧","综艺","纪录片"]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST status = %d: %s", rec.Code, rec.Body.String())
	}
	want := []string{"国漫", "动漫", "电影", "电视剧", "综艺", "纪录片"}
	if got := a.db.GetHotCategories(); !reflect.DeepEqual(got, want) {
		t.Fatalf("stored order = %v, want %v", got, want)
	}
	if rec := post(`{"categories":["国漫","未知分类"]}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown category status = %d, want 400", rec.Code)
	}
	if rec := post(`{"categories":["国漫","国漫"]}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("duplicate category status = %d, want 400", rec.Code)
	}
	if rec := post(`{"categories":[]}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("empty category status = %d, want 400", rec.Code)
	}
	if got := a.db.GetHotCategories(); !reflect.DeepEqual(got, want) {
		t.Fatalf("invalid POST changed order: %v", got)
	}
}

func TestPreferHotTypeNameKeepsSpecificGuoman(t *testing.T) {
	cases := [][3]string{
		{"", "动作片", "动作片"},
		{"动漫", "国产动漫", "国产动漫"},
		{"国产动漫", "动漫", "国产动漫"},
		{"国产动画", "日韩动漫", "国产动画"},
		{"国产剧", "电视剧", "国产剧"},
		{"国产动漫", "   ", "国产动漫"},
	}
	for _, c := range cases {
		if got := preferHotTypeName(c[0], c[1]); got != c[2] {
			t.Fatalf("preferHotTypeName(%q, %q) = %q, want %q", c[0], c[1], got, c[2])
		}
	}
}

func TestReplaceHotTitlesPrunesUnreferencedAndKeepsReferenced(t *testing.T) {
	db := newTestDB(t)
	mk := func(id, title string) *Title {
		return &Title{ID: id, Title: title, Year: 2026, SkillID: hotSkillID, SkillName: "网络热播", Dynamic: true}
	}
	src := func(titleID, siteKey, url string) *Source {
		id := titleID + "#" + siteKey
		return &Source{
			ID: id, TitleID: titleID, SkillID: hotSkillID, Label: siteKey, Kind: "hls", URL: url,
			Enabled: true, InSkill: true, SiteKey: siteKey,
			Episodes: []Episode{{Name: "正片", URL: url}},
		}
	}
	aSrc := src("hot-a", "s1", "https://cdn.example/a1.m3u8")
	bSrc := src("hot-b", "s2", "https://cdn.example/b1.m3u8")
	cSrc := src("hot-c", "s3", "https://cdn.example/c1.m3u8")
	dSrc := src("hot-d", "s4", "https://cdn.example/d1.m3u8")
	db.ReplaceHotTitles([]*Title{mk("hot-a", "甲"), mk("hot-b", "乙"), mk("hot-c", "丙"), mk("hot-d", "丁")},
		map[string][]*Source{"hot-a": {aSrc}, "hot-b": {bSrc}, "hot-c": {cSrc}, "hot-d": {dSrc}})
	db.mu.Lock()
	db.data.Sources[aSrc.ID].Stats.Attempts = 7
	db.data.Sources[aSrc.ID].Stats.OK = 5
	db.mu.Unlock()
	db.UpsertProgress(Progress{DeviceID: "dev1", TitleID: "hot-b", PositionSec: 12, DurationSec: 60})
	pl, err := db.CreatePlaylist("dev1", "收藏", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.AddPlaylistItem("dev1", pl.ID, "hot-c"); err != nil {
		t.Fatal(err)
	}

	newASrc := src("hot-a", "s1", "https://cdn.example/a2.m3u8")
	if removed := db.ReplaceHotTitles([]*Title{mk("hot-a", "甲")}, map[string][]*Source{"hot-a": {newASrc}}); removed != 1 {
		t.Fatalf("removed = %d, want 1", removed)
	}
	if got := db.GetTitle("hot-d"); got != nil {
		t.Fatal("unreferenced stale hot title survived")
	}
	if db.GetTitle("hot-b") == nil || db.GetTitle("hot-c") == nil {
		t.Fatal("referenced hot titles were pruned")
	}
	if p := db.GetProgress("dev1", "hot-b"); p == nil || p.PositionSec != 12 {
		t.Fatal("progress for referenced hot title was lost")
	}
	if pls := db.PlaylistsFor("dev1"); len(pls) != 1 || len(pls[0].Items) != 1 {
		t.Fatalf("playlist reference lost: %+v", pls)
	}
	if srcB := db.GetSource(bSrc.ID); srcB == nil {
		t.Fatal("source for referenced hot title was deleted")
	}
	gotA := db.GetSource(newASrc.ID)
	if gotA == nil || gotA.URL != "https://cdn.example/a2.m3u8" {
		t.Fatalf("refreshed source = %+v", gotA)
	}
	if gotA.Stats.OK != 5 || gotA.Stats.Attempts != 7 {
		t.Fatalf("source stats not preserved across refresh: %+v", gotA.Stats)
	}
	ids := db.HotTitleIDs()
	if len(ids) != 3 {
		t.Fatalf("HotTitleIDs = %v, want a/b/c", ids)
	}
}

func TestHotCacheIsNonBlockingSingleFlightAndFallsBackOnError(t *testing.T) {
	var calls atomic.Int32
	var fail atomic.Bool
	release := make(chan struct{})
	handler := func(w http.ResponseWriter, r *http.Request) {
		if fail.Load() {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		if r.URL.Query().Get("p") != "1" {
			_, _ = w.Write([]byte(`{"list":[{"vod_name":"缓存热剧","vod_year":"2026","type_name":"国产剧","vod_play_url":"正片$https://cdn2.example/hot.m3u8"}]}`))
			return
		}
		calls.Add(1)
		select {
		case <-release:
			_, _ = w.Write([]byte(`{"list":[{"vod_name":"缓存热剧","vod_year":"2026","type_name":"国产剧","vod_play_url":"正片$https://cdn1.example/hot.m3u8"}]}`))
		case <-r.Context().Done():
		}
	}
	a, base := newHotTestApp(t, handler)
	skill := &XptxSkill{ID: "mock", Name: "模拟源"}
	skill.Sites = []*XptxSite{
		{Key: "mock:1", SkillID: "mock", Name: "一号站", Type: 1, API: base.URL + "?p=1", TimeoutSec: 3, Enabled: true, Supported: true},
		{Key: "mock:2", SkillID: "mock", Name: "二号站", Type: 1, API: base.URL + "?p=2", TimeoutSec: 3, Enabled: true, Supported: true},
	}
	a.setXptxSkills(map[string]*XptxSkill{skill.ID: skill})

	released := false
	defer func() {
		if !released {
			close(release)
		}
	}()
	start := time.Now()
	first := hotRespFor(a, "dev1", "")
	if time.Since(start) > time.Second {
		t.Fatalf("handleHot blocked on upstream for %v", time.Since(start))
	}
	if len(first.Items) != 0 || !first.Refreshing {
		t.Fatalf("first response = %+v, want refreshing placeholder", first)
	}
	waitHot(t, func() bool { return calls.Load() == 1 })
	_ = hotRespFor(a, "dev1", "")
	if calls.Load() != 1 {
		t.Fatalf("single-flight violated: calls = %d", calls.Load())
	}
	close(release)
	released = true
	waitHot(t, func() bool {
		resp := hotRespFor(a, "dev1", "")
		return len(resp.Items) == 1 && !resp.Refreshing && resp.Items[0].Title.Title == "缓存热剧"
	})
	resp := hotRespFor(a, "dev1", "")
	wantID := resp.Items[0].ID
	before := calls.Load()
	_ = hotRespFor(a, "dev1", "")
	_ = hotRespFor(a, "dev1", "")
	if calls.Load() != before {
		t.Fatal("fresh cache triggered another upstream refresh")
	}

	// Force a stale cache and make the next refresh fail; old items stay available.
	fail.Store(true)
	a.hotMu.Lock()
	a.hotCache.attemptedAt = time.Now().Add(-hotCacheTTL - time.Second)
	a.hotMu.Unlock()
	resp = hotRespFor(a, "dev1", "")
	if len(resp.Items) != 1 || resp.Items[0].ID != wantID {
		t.Fatalf("stale cached items missing during refresh: %+v", resp)
	}
	waitHot(t, func() bool {
		a.hotMu.Lock()
		defer a.hotMu.Unlock()
		return !a.hotRefreshing && a.hotCache != nil && a.hotCache.lastErr != ""
	})
	after := hotRespFor(a, "dev1", "")
	if len(after.Items) != 1 || after.Items[0].ID != wantID || after.Error != "" {
		t.Fatalf("failed refresh dropped cached items or leaked error: %+v", after)
	}
	// limit=6 is honored and persisted titles survive an empty in-memory snapshot.
	limited := hotRespFor(a, "dev1", "&limit=6")
	if len(limited.Items) != 1 {
		t.Fatalf("limited response = %+v", limited)
	}
	a.hotMu.Lock()
	a.hotCache = nil
	a.hotMu.Unlock()
	persisted := hotRespFor(a, "dev1", "")
	if len(persisted.Items) != 1 || persisted.Items[0].ID != wantID {
		t.Fatalf("persisted hot titles not used as restart fallback: %+v", persisted)
	}
}

func TestLoadSkillsPreservesPersistedHotSources(t *testing.T) {
	a := newLifecycleTestApp(t)
	if err := os.WriteFile(filepath.Join(a.skillsDir, "mock.json"), []byte(`{"id":"mock","name":"模拟源","type":"catalog","items":[]}`), 0644); err != nil {
		t.Fatal(err)
	}
	hot := &Title{ID: "hot-restart", Title: "重启热播", Year: 2026, SkillID: hotSkillID, SkillName: "网络热播", Dynamic: true}
	src := &Source{
		ID: "hot-restart#s1", TitleID: hot.ID, SkillID: hotSkillID, Label: "甲站", Kind: "hls",
		URL: "https://cdn.example/hot.m3u8", Enabled: true, InSkill: true, SiteKey: "mock:a",
		Episodes: []Episode{{Name: "正片", URL: "https://cdn.example/hot.m3u8"}},
	}
	a.db.ReplaceHotTitles([]*Title{hot}, map[string][]*Source{hot.ID: {src}})
	if err := a.db.Save(); err != nil {
		t.Fatal(err)
	}
	if err := a.db.ReloadFromDisk(); err != nil {
		t.Fatal(err)
	}
	if err := a.LoadSkills(); err != nil {
		t.Fatal(err)
	}
	got := a.db.GetSource(src.ID)
	if got == nil || !got.Enabled || !got.InSkill {
		t.Fatalf("hot source lost on skill reload: %+v", got)
	}
	if ids := a.db.HotTitleIDs(); len(ids) != 1 || ids[0] != hot.ID {
		t.Fatalf("HotTitleIDs after LoadSkills = %v, want %s", ids, hot.ID)
	}
}
