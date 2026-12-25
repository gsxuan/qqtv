package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPinyinTitleMatchingAndInitials(t *testing.T) {
	cases := []struct {
		title string
		query string
		want  bool
	}{
		{"三体", "santi", true},
		{"三体", "st", true},
		{"三体", "san ti", true},
		{"三体", "sant", true},
		{"三体", "sani", true},
		{"三体", "xyz", false},
		{"庆余年 第二季", "qingyunian", true},
		{"庆余年 第二季", "qyn", true},
		{"流浪地球", "The Wandering Earth", true},
		{"流浪地球", "wanderingearth", true},
		{"流浪地球", "liulangdiqiu", true},
		{"流浪地球", "lldq", true},
	}
	for _, tc := range cases {
		title := &Title{Title: tc.title}
		if tc.title == "流浪地球" {
			title.OriginalTitle = "The Wandering Earth"
		}
		if got := fuzzyTitleMatch(title, nil, tc.query); got != tc.want {
			t.Fatalf("fuzzyTitleMatch(%q, %q) = %v, want %v", tc.title, tc.query, got, tc.want)
		}
	}
	full, initials := titlePinyinParts("三体")
	if full != "santi" || initials != "st" {
		t.Fatalf("titlePinyinParts = %q/%q", full, initials)
	}
}

func TestResolveSearchQueryAndSuggestEndpoint(t *testing.T) {
	a := newLifecycleTestApp(t)
	a.db.ReplaceDynamicTitle(&Title{ID: "t-santi", Title: "三体", Year: 2023, SkillID: "test"}, []*Source{{
		ID: "s-santi", TitleID: "t-santi", SkillID: "test", Label: "主线", Kind: "mp4",
		URL: "https://example.com/1.mp4", Enabled: true, InSkill: true,
	}})
	if got := a.resolveSearchQuery("santi"); got != "三体" {
		t.Fatalf("resolve santi = %q", got)
	}
	if got := a.resolveSearchQuery("st"); got != "三体" {
		t.Fatalf("resolve initials = %q", got)
	}
	if got := a.resolveSearchQuery("完全不存在"); got != "完全不存在" {
		t.Fatalf("Chinese query changed: %q", got)
	}
	if got := a.resolveSearchQuery("zzzzzz"); got != "zzzzzz" {
		t.Fatalf("unknown pinyin changed: %q", got)
	}

	rec := httptest.NewRecorder()
	a.handleSearchSuggest(rec, httptest.NewRequest(http.MethodGet, "/api/search/suggest?q=santi", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("suggest status=%d body=%s", rec.Code, rec.Body.String())
	}
	var out struct {
		Query    string `json:"query"`
		Resolved string `json:"resolved"`
		Items    []struct {
			Title       string `json:"title"`
			Match       string `json:"match"`
			SourceCount int    `json:"sourceCount"`
		} `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Resolved != "三体" || len(out.Items) == 0 || out.Items[0].Title != "三体" || out.Items[0].Match != "pinyin" || out.Items[0].SourceCount != 1 {
		t.Fatalf("suggest result = %+v", out)
	}

	rec = httptest.NewRecorder()
	a.handleSearchSuggest(rec, httptest.NewRequest(http.MethodGet, "/api/search/suggest?q=%E4%B8%89", nil))
	if !strings.Contains(rec.Body.String(), `"title":"三体"`) {
		t.Fatalf("fuzzy Chinese suggest = %s", rec.Body.String())
	}
}

func TestSearchPinyinResolvesRemoteQuery(t *testing.T) {
	var queries []string
	a, _ := newSearchTestApp(t, func(w http.ResponseWriter, r *http.Request) {
		queries = append(queries, r.URL.Query().Get("wd"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"list":[{"vod_id":"1","vod_name":"三体","vod_year":"2023","type_name":"国产剧","vod_play_from":"线路","vod_play_url":"第01集$https://example.com/1.m3u8"}]}`))
	}, 1)
	a.db.ReplaceDynamicTitle(&Title{ID: "t-santi", Title: "三体", Year: 2023, SkillID: "test"}, []*Source{{
		ID: "s-santi", TitleID: "t-santi", SkillID: "test", Label: "主线", Kind: "mp4",
		URL: "https://example.com/1.mp4", Enabled: true, InSkill: true,
	}})

	rec := httptest.NewRecorder()
	a.handleSearch(rec, httptest.NewRequest(http.MethodGet, "/api/search?q=santi", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("search status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Query         string      `json:"query"`
		ResolvedQuery string      `json:"resolvedQuery"`
		Groups        []XptxGroup `json:"groups"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Query != "三体" || resp.ResolvedQuery != "三体" || len(resp.Groups) != 1 || resp.Groups[0].Title != "三体" {
		t.Fatalf("pinyin search response = %s", rec.Body.String())
	}
	if len(queries) == 0 || queries[0] != "三体" {
		t.Fatalf("upstream query = %v", queries)
	}

	// Cache hit must retain the resolvedQuery hint too.
	rec = httptest.NewRecorder()
	a.handleSearch(rec, httptest.NewRequest(http.MethodGet, "/api/search?q=st", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"resolvedQuery":"三体"`) {
		t.Fatalf("cached pinyin search = %d %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	a.handleSearchStream(rec, httptest.NewRequest(http.MethodGet, "/api/search/stream?q=santi", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"resolvedQuery":"三体"`) || !strings.Contains(rec.Body.String(), "event: done") {
		t.Fatalf("stream pinyin search = %d %s", rec.Code, rec.Body.String())
	}
}
