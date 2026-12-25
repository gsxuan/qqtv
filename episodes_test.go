package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func intIndex(i int) *int { return &i }

func TestStrictEpisodeSelection(t *testing.T) {
	for _, tc := range []struct {
		name      string
		eps       []Episode
		index     *int
		requested string
		strict    bool
		want      int
		wantError bool
	}{
		{"numeric alias", []Episode{{Name: "第02集"}, {Name: "EP01"}}, intIndex(0), "第01集", true, 1, false},
		{"bare number", []Episode{{Name: "第01集"}}, nil, "01", true, 0, false},
		{"full width", []Episode{{Name: "第０１集"}}, nil, "EP 01", true, 0, false},
		{"season alias", []Episode{{Name: "S01E01"}, {Name: "S02E01"}}, intIndex(0), "第02季第01集", true, 1, false},
		{"english season", []Episode{{Name: "Season 02 Episode 01"}}, nil, "S02E01", true, 0, false},
		{"different seasons", []Episode{{Name: "S01E01"}}, intIndex(0), "S02E01", true, -1, true},
		{"season not dropped", []Episode{{Name: "第01集"}}, intIndex(0), "S01E01", true, -1, true},
		{"candidate season not dropped", []Episode{{Name: "S01E01"}}, intIndex(0), "第01集", true, -1, true},
		{"trailer not episode", []Episode{{Name: "EP01预告"}}, intIndex(0), "01", true, -1, true},
		{"extra not episode", []Episode{{Name: "第01集花絮"}}, intIndex(0), "EP01", true, -1, true},
		{"trailer not feature", []Episode{{Name: "预告"}}, intIndex(0), "正片", true, -1, true},
		{"feature exact", []Episode{{Name: " 正片 "}}, nil, "正片", true, 0, false},
		{"part not dropped", []Episode{{Name: "第01集上"}}, nil, "第01集", true, -1, true},
		{"punctuation not collapsed", []Episode{{Name: "1-2"}}, nil, "12", true, -1, true},
		{"missing name ignores index", []Episode{{Name: "EP01"}}, intIndex(0), "EP02", true, -1, true},
		{"name strict without flag", []Episode{{Name: "EP01"}}, intIndex(0), "EP02", false, -1, true},
		{"duplicate exact", []Episode{{Name: "EP01"}, {Name: "EP01"}}, intIndex(1), "EP01", true, -1, true},
		{"duplicate alias without flag", []Episode{{Name: "EP01"}, {Name: "第01集"}}, intIndex(1), "01", false, -1, true},
		{"strict needs name", []Episode{{Name: "EP01"}}, intIndex(0), "", true, -1, true},
		{"strict empty episodes", nil, intIndex(0), "EP01", true, -1, true},
		{"name empty episodes without flag", nil, intIndex(0), "EP01", false, -1, true},
		{"blank name", []Episode{{Name: " "}}, intIndex(0), " ", false, -1, true},
		{"ordinary index", []Episode{{Name: "EP01"}, {Name: "EP02"}}, intIndex(0), "", false, 0, false},
		{"ordinary clamped index", []Episode{{Name: "EP01"}, {Name: "EP02"}}, intIndex(9), "", false, 1, false},
		{"ordinary negative index", []Episode{{Name: "EP01"}, {Name: "EP02"}}, intIndex(-1), "", false, 1, false},
		{"ordinary latest", []Episode{{Name: "EP01"}, {Name: "EP02"}}, nil, "", false, 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := selectEpisodeIndex(tc.eps, tc.index, tc.requested, tc.strict)
			if got != tc.want || (err != nil) != tc.wantError {
				t.Fatalf("index = %d, error = %v; want %d, error %t", got, err, tc.want, tc.wantError)
			}
		})
	}
}

func episodesTestApp(t *testing.T) *App {
	t.Helper()
	db, err := OpenDB(filepath.Join(t.TempDir(), "store.json"))
	if err != nil {
		t.Fatal(err)
	}
	a := &App{db: db, xptx: newXptxState()}
	a.gw = NewGateway(a)
	db.ReplaceDynamicTitle(&Title{ID: "episodes", Title: "test", Dynamic: true}, []*Source{
		{ID: "ordered", TitleID: "episodes", Enabled: true, Kind: "hls", URL: "https://example.com/one.m3u8", Episodes: []Episode{
			{Name: "EP01", URL: "https://example.com/one.m3u8"},
			{Name: "EP02", URL: "https://example.com/two.m3u8"},
		}},
		{ID: "reordered", TitleID: "episodes", Enabled: true, Kind: "hls", URL: "https://example.com/two.m3u8", Episodes: []Episode{
			{Name: "第02集", URL: "https://example.com/two.m3u8"},
			{Name: "第01集", URL: "https://example.com/one.m3u8"},
		}},
		{ID: "missing", TitleID: "episodes", Enabled: true, Kind: "hls", URL: "https://example.com/three.m3u8", Episodes: []Episode{
			{Name: "EP03", URL: "https://example.com/three.m3u8"},
		}},
		{ID: "duplicate", TitleID: "episodes", Enabled: true, Kind: "hls", URL: "https://example.com/one.m3u8", Episodes: []Episode{
			{Name: "EP01", URL: "https://example.com/one.m3u8"},
			{Name: "01", URL: "https://example.com/other.m3u8"},
		}},
		{ID: "empty", TitleID: "episodes", Enabled: true, Kind: "hls", URL: "https://example.com/default.m3u8"},
	})
	return a
}

func sessionsTestRequest(t *testing.T, a *App, items []sessionItemReq, strict bool) []sessionOut {
	t.Helper()
	body, err := json.Marshal(map[string]any{"items": items, "strictEpisode": strict})
	if err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	a.handleCreateSessions(response, httptest.NewRequest(http.MethodPost, "/api/sessions", bytes.NewReader(body)))
	var result struct {
		Sessions []sessionOut `json:"sessions"`
	}
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &result) != nil || len(result.Sessions) != len(items) {
		t.Fatalf("unexpected sessions response: %d %s", response.Code, response.Body.String())
	}
	return result.Sessions
}

func TestSessionsCrossSourceStrictNames(t *testing.T) {
	a := episodesTestApp(t)
	var items []sessionItemReq
	for _, id := range []string{"ordered", "reordered", "missing", "duplicate", "empty"} {
		items = append(items, sessionItemReq{SourceID: id, EpisodeIndex: intIndex(0), EpisodeName: "EP01"})
	}
	out := sessionsTestRequest(t, a, items, false)
	for i, want := range []int{0, 1} {
		if out[i].Error != "" || out[i].PlayURL == "" || out[i].EpisodeIndex != want {
			t.Fatalf("same episode not selected across orderings: %+v", out[i])
		}
		token := strings.TrimSuffix(strings.TrimPrefix(out[i].PlayURL, "/g/"), "/start")
		if session := a.gw.getSession(token); session == nil || session.URL != "https://example.com/one.m3u8" {
			t.Fatalf("session points at the wrong episode: %+v", session)
		}
	}
	for _, result := range out[2:] {
		if result.Error == "" || result.PlayURL != "" || result.ProbeURL != "" || result.EpisodeIndex != -1 {
			t.Fatalf("unsafe episode produced a session: %+v", result)
		}
	}
	if len(a.gw.sessions) != 2 {
		t.Fatal("failed selections must not create sessions")
	}
}

func TestSessionsSingleNameNeverFallsBack(t *testing.T) {
	for _, id := range []string{"missing", "duplicate", "empty"} {
		t.Run(id, func(t *testing.T) {
			a := episodesTestApp(t)
			out := sessionsTestRequest(t, a, []sessionItemReq{{SourceID: id, EpisodeIndex: intIndex(0), EpisodeName: "EP01"}}, false)
			if out[0].Error == "" || out[0].PlayURL != "" || len(a.gw.sessions) != 0 {
				t.Fatalf("name failure fell back to index/default: %+v", out[0])
			}
		})
	}
}

func TestSessionsStrictFlagAndOrdinaryIndex(t *testing.T) {
	a := episodesTestApp(t)
	for _, strictItem := range []bool{false, true} {
		out := sessionsTestRequest(t, a, []sessionItemReq{{SourceID: "ordered", EpisodeIndex: intIndex(0), StrictEpisode: strictItem}}, !strictItem)
		if out[0].Error == "" || out[0].PlayURL != "" {
			t.Fatalf("strict index-only request accepted: %+v", out[0])
		}
	}
	out := sessionsTestRequest(t, a, []sessionItemReq{{SourceID: "ordered", EpisodeIndex: intIndex(0)}, {SourceID: "reordered", EpisodeIndex: intIndex(0)}}, false)
	for _, result := range out {
		if result.Error == "" || result.PlayURL != "" {
			t.Fatalf("cross-source index-only request accepted: %+v", result)
		}
	}
	for _, index := range []int{0, 99} {
		out := sessionsTestRequest(t, a, []sessionItemReq{{SourceID: "ordered", EpisodeIndex: intIndex(index)}}, false)
		want := 0
		if index == 99 {
			want = 1
		}
		if out[0].Error != "" || out[0].PlayURL == "" || out[0].EpisodeIndex != want {
			t.Fatalf("ordinary single-source index changed: %+v", out[0])
		}
	}
	out = sessionsTestRequest(t, a, []sessionItemReq{{SourceID: "empty"}}, false)
	if out[0].Error != "" || out[0].PlayURL == "" {
		t.Fatalf("ordinary default source changed: %+v", out[0])
	}
}

func TestSessionsMoviesWithoutEpisodeLists(t *testing.T) {
	a := episodesTestApp(t)
	a.db.ReplaceDynamicTitle(&Title{ID: "movie", Title: "movie", Dynamic: true}, []*Source{
		{ID: "movie-4k", TitleID: "movie", Enabled: true, Kind: "mp4", URL: "https://example.com/4k.mp4"},
		{ID: "movie-1080", TitleID: "movie", Enabled: true, Kind: "mp4", URL: "https://example.com/1080.mp4"},
	})
	out := sessionsTestRequest(t, a, []sessionItemReq{{SourceID: "movie-4k"}, {SourceID: "movie-1080"}}, false)
	for _, result := range out {
		if result.Error != "" || result.PlayURL == "" || result.ProbeURL == "" {
			t.Fatalf("movie comparison rejected an ordinary resource: %+v", result)
		}
	}
	out = sessionsTestRequest(t, a, []sessionItemReq{{SourceID: "movie-4k", EpisodeName: "EP01", StrictEpisode: true}}, false)
	if out[0].Error == "" || out[0].PlayURL != "" {
		t.Fatalf("movie resource accepted an unconfirmed episode: %+v", out[0])
	}
}

func TestSessionsFirstEpisodeUsesResolvedSourceURL(t *testing.T) {
	a := episodesTestApp(t)
	a.db.ReplaceDynamicTitle(&Title{ID: "resolved", Title: "resolved", Dynamic: true}, []*Source{
		{ID: "resolved-first", TitleID: "resolved", Enabled: true, Kind: "hls", URL: "https://example.com/first.m3u8", Episodes: []Episode{{Name: "EP01"}, {Name: "EP02"}}},
	})
	out := sessionsTestRequest(t, a, []sessionItemReq{{SourceID: "resolved-first", EpisodeName: "EP01"}}, true)
	if out[0].Error != "" || out[0].PlayURL == "" {
		t.Fatalf("resolved first episode URL was lost: %+v", out[0])
	}
	token := strings.TrimSuffix(strings.TrimPrefix(out[0].PlayURL, "/g/"), "/start")
	if session := a.gw.getSession(token); session == nil || session.URL != "https://example.com/first.m3u8" {
		t.Fatalf("wrong resolved episode target: %+v", session)
	}
}

func TestDownloadNameFailureDoesNotFallBack(t *testing.T) {
	for _, id := range []string{"missing", "duplicate", "empty"} {
		t.Run(id, func(t *testing.T) {
			a := episodesTestApp(t)
			body, err := json.Marshal(map[string]any{"sourceId": id, "episodeName": "EP01", "episodeIndex": 0})
			if err != nil {
				t.Fatal(err)
			}
			response := httptest.NewRecorder()
			a.handleDownloads(response, httptest.NewRequest(http.MethodPost, "/api/downloads", bytes.NewReader(body)))
			if response.Code != http.StatusBadRequest {
				t.Fatalf("download accepted an unsafe episode: %d %s", response.Code, response.Body.String())
			}
		})
	}
}
