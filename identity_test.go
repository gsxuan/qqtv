package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
)

func TestMediaIdentityKeys(t *testing.T) {
	base := XptxSearchItem{SiteKey: "a", VodID: "1", Title: " 同·名 ", Year: "2020年", TypeName: "动作片"}
	key := searchItemIdentityKey(base)
	alias := base
	alias.SiteKey, alias.VodID, alias.Title, alias.Year, alias.TypeName = "b", "2", "同名", "2020-01-02", "电影"
	if searchItemIdentityKey(alias) != key {
		t.Fatal("normalized known identities must aggregate across sites")
	}
	for _, kind := range []string{"国产剧", "日本动漫", "大陆综艺", "纪录片"} {
		other := base
		other.TypeName = kind
		if searchItemIdentityKey(other) == key {
			t.Fatalf("different media class %q merged", kind)
		}
	}
	other := base
	other.Year = "2021"
	if searchItemIdentityKey(other) == key {
		t.Fatal("different years merged")
	}
	for _, unknown := range []XptxSearchItem{
		{Title: "同名", TypeName: "电影"},
		{Title: "同名", Year: "2020", TypeName: "剧情"},
		{Title: "同名"},
	} {
		unknown.SiteKey, unknown.VodID = "a", "1"
		isolated := searchItemIdentityKey(unknown)
		if isolated == key {
			t.Fatal("unknown identity merged into known work")
		}
		unknown.SiteKey = "b"
		if searchItemIdentityKey(unknown) == isolated {
			t.Fatal("unknown identities merged across sites")
		}
		unknown.SiteKey, unknown.VodID = "a", "2"
		if searchItemIdentityKey(unknown) == isolated {
			t.Fatal("unknown identities merged across vod IDs")
		}
	}
	unknown := XptxSearchItem{SiteKey: "js", Title: "同名", Ext: json.RawMessage(`{"a":1,"b":2}`)}
	isolated := searchItemIdentityKey(unknown)
	unknown.Ext = json.RawMessage(` { "b":2, "a":1 } `)
	if searchItemIdentityKey(unknown) != isolated {
		t.Fatal("ext formatting changed identity")
	}
	unknown.Ext = json.RawMessage(`{"a":2,"b":2}`)
	if searchItemIdentityKey(unknown) == isolated {
		t.Fatal("different ext identities merged")
	}
	unknown.Ext = json.RawMessage(`{"id":9007199254740992}`)
	largeID := searchItemIdentityKey(unknown)
	unknown.Ext = json.RawMessage(`{"id":9007199254740993}`)
	if searchItemIdentityKey(unknown) == largeID {
		t.Fatal("large numeric extension IDs were rounded together")
	}
	for _, ambiguous := range []string{"Drama", "TV show", "电影/电视剧", "动漫综艺", "剧情", "未知"} {
		if got := normalizeMediaKind(ambiguous); got != "" {
			t.Fatalf("ambiguous classification %q became %q", ambiguous, got)
		}
	}
	for label, want := range map[string]string{"动画电影": "动漫", "纪录电影": "纪录片", "国产剧": "剧集", "爱情片": "电影", "真人秀": "综艺"} {
		if got := normalizeMediaKind(label); got != want {
			t.Fatalf("classification %q = %q, want %q", label, got, want)
		}
	}
}

func TestSearchIdentityGroupingAndSnapshots(t *testing.T) {
	a, _ := newSearchTestApp(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"list":[
			{"vod_id":"m20","vod_name":"同名","vod_year":"2020年","type_name":"动作片"},
			{"vod_id":"s20","vod_name":"同名","vod_year":"2020","type_name":"国产剧"},
			{"vod_id":"m21","vod_name":"同名","vod_year":"2021","type_name":"电影"},
			{"vod_id":"a20","vod_name":"同名","vod_year":"2020","type_name":"动漫"},
			{"vod_id":"v20","vod_name":"同名","vod_year":"2020","type_name":"综艺"},
			{"vod_id":"uy","vod_name":"同名","type_name":"电影"},
			{"vod_id":"ut","vod_name":"同名","vod_year":"2020"},
			{"vod_id":"u","vod_name":"同名"}
		]}`))
	}, 2)
	var snapshots [][]*XptxGroup
	resp, err := a.runSearch(context.Background(), "同名", func(e searchEmit) {
		snapshots = append(snapshots, e.groups)
	})
	if err != nil {
		t.Fatal(err)
	}
	groups := resp["groups"].([]*XptxGroup)
	if len(groups) != 11 || resp["resultsTotal"] != 16 {
		t.Fatalf("groups = %d, results = %v; want 11 and 16", len(groups), resp["resultsTotal"])
	}
	if len(snapshots) < 2 {
		t.Fatal("expected progressive and final snapshots")
	}
	keysByCard := map[string]string{}
	for _, snapshot := range snapshots {
		for _, g := range snapshot {
			for _, card := range g.Sources {
				if searchItemIdentityKey(card) != g.Key {
					t.Fatal("source placed in an incompatible identity group")
				}
				cardKey := card.SiteKey + "/" + card.VodID
				if previous, ok := keysByCard[cardKey]; ok && previous != g.Key {
					t.Fatal("stream arrival moved a card to a different group")
				}
				keysByCard[cardKey] = g.Key
			}
		}
	}
	known, unknown := 0, 0
	for _, g := range groups {
		if newMediaIdentity(g.Title, g.Year, g.TypeName).complete() {
			known++
			if g.SourceCount != 2 {
				t.Fatal("known identity did not aggregate both sites")
			}
		} else {
			unknown++
			if g.SourceCount != 1 {
				t.Fatal("unknown identity must remain source-local")
			}
		}
	}
	if known != 5 || unknown != 6 {
		t.Fatalf("known = %d, isolated unknown = %d", known, unknown)
	}
}

func openTestRequest(t *testing.T, a *App, title, year, kind string, candidates []xptxOpenCandidate) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(map[string]any{"title": title, "year": year, "typeName": kind, "candidates": candidates})
	if err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	a.handleSearchOpen(response, httptest.NewRequest(http.MethodPost, "/api/search/open", bytes.NewReader(body)))
	return response
}

func knownOpenCandidate(id string) xptxOpenCandidate {
	return xptxOpenCandidate{SiteKey: "mock:0", VodID: id, Title: "同名", Year: "2020", TypeName: "电影"}
}

func writeIdentityDetail(w http.ResponseWriter, id, title, year, kind string) {
	_ = json.NewEncoder(w).Encode(map[string]any{"list": []any{map[string]any{
		"vod_id": id, "vod_name": title, "vod_year": year, "type_name": kind,
		"vod_play_from": "直链", "vod_play_url": "第01集$https://example.com/" + id + ".m3u8",
	}}})
}

func openedTitleID(t *testing.T, response *httptest.ResponseRecorder) string {
	t.Helper()
	if response.Code != http.StatusOK {
		t.Fatalf("open = %d: %s", response.Code, response.Body.String())
	}
	var result struct {
		TitleID string `json:"titleId"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil || result.TitleID == "" {
		t.Fatalf("missing title ID: %s, %v", response.Body.String(), err)
	}
	return result.TitleID
}

func TestOpenCandidateConflictsBeforeRemoteParsing(t *testing.T) {
	var mu sync.Mutex
	var calls []string
	a, _ := newSearchTestApp(t, func(w http.ResponseWriter, r *http.Request) {
		id := r.URL.Query().Get("ids")
		mu.Lock()
		calls = append(calls, id)
		mu.Unlock()
		writeIdentityDetail(w, id, "同名", "2020", "电影")
	}, 1)
	good := knownOpenCandidate("good")
	wrongTitle, wrongYear, wrongKind := knownOpenCandidate("title"), knownOpenCandidate("year"), knownOpenCandidate("kind")
	wrongTitle.Title, wrongYear.Year, wrongKind.TypeName = "另一部", "2021", "电视剧"
	unknownYear, unknownKind, unknownTitle := knownOpenCandidate("unknown-year"), knownOpenCandidate("unknown-kind"), knownOpenCandidate("unknown-title")
	unknownYear.Year, unknownKind.TypeName, unknownTitle.Title = "", "", ""
	response := openTestRequest(t, a, "同名", "2020年", "动作片", []xptxOpenCandidate{wrongTitle, unknownYear, good, wrongYear, wrongKind, unknownKind, unknownTitle})
	id := openedTitleID(t, response)
	mu.Lock()
	defer mu.Unlock()
	if !reflect.DeepEqual(calls, []string{"good"}) {
		t.Fatalf("conflicting/unknown candidates reached remote parsing: %v", calls)
	}
	var result struct {
		SourceCount int   `json:"sourceCount"`
		Skipped     []any `json:"skipped"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil || result.SourceCount != 1 || len(result.Skipped) != 6 {
		t.Fatalf("unexpected result: %s (%v)", response.Body.String(), err)
	}
	if title := a.db.GetTitle(id); title == nil || title.Year != 2020 || !reflect.DeepEqual(title.Genres, []string{"电影"}) {
		t.Fatalf("incorrect dynamic title metadata: %+v", title)
	}
}

func TestOpenDetailConflicts(t *testing.T) {
	for _, field := range []string{"title", "year", "typeName"} {
		t.Run(field, func(t *testing.T) {
			a, _ := newSearchTestApp(t, func(w http.ResponseWriter, r *http.Request) {
				title, year, kind := "同名", "2020", "动作片"
				switch field {
				case "title":
					title = "另一部"
				case "year":
					year = "2021"
				case "typeName":
					kind = "国产剧"
				}
				writeIdentityDetail(w, r.URL.Query().Get("ids"), title, year, kind)
			}, 1)
			response := openTestRequest(t, a, "同名", "2020", "电影", []xptxOpenCandidate{knownOpenCandidate("bad-detail")})
			if response.Code != http.StatusBadGateway || !strings.Contains(response.Body.String(), "CMS 详情") {
				t.Fatalf("conflicting detail accepted: %d %s", response.Code, response.Body.String())
			}
			if len(a.db.AllTitles()) != 0 || len(a.db.AllSources()) != 0 {
				t.Fatal("conflicting detail wrote a title or source")
			}
		})
	}
}

func TestOpenSkipsConflictingDetailAndUsesSelectedIdentity(t *testing.T) {
	a, _ := newSearchTestApp(t, func(w http.ResponseWriter, r *http.Request) {
		id := r.URL.Query().Get("ids")
		year := "2020"
		if id == "bad" {
			year = "2021"
		}
		writeIdentityDetail(w, id, "同名", year, "动作片")
	}, 1)
	first, second, bad := knownOpenCandidate("first"), knownOpenCandidate("second"), knownOpenCandidate("bad")
	second.TypeName = "爱情片"
	response := openTestRequest(t, a, "同名", "", "", []xptxOpenCandidate{first, second, bad})
	id := openedTitleID(t, response)
	sources := a.db.SourcesForTitle(id)
	if len(sources) != 2 || a.db.GetTitle(id).Year != 2020 {
		t.Fatalf("wrong identity or source count after skipping detail: %s", response.Body.String())
	}
	for _, source := range sources {
		if strings.Contains(source.URL, "bad") {
			t.Fatal("conflicting detail injected a source")
		}
	}
	knownID := openedTitleID(t, openTestRequest(t, a, "同·名", "2020年", "电影", []xptxOpenCandidate{first}))
	if knownID != id {
		t.Fatal("normalized or unanimously filled request identity changed the title ID")
	}
}

func TestOpenAmbiguousOrUnknownMultipleCandidates(t *testing.T) {
	for _, scenario := range []string{"year", "type", "unknown"} {
		t.Run(scenario, func(t *testing.T) {
			calls := 0
			a, _ := newSearchTestApp(t, func(w http.ResponseWriter, r *http.Request) {
				calls++
				t.Error("ambiguous selection must not fetch details")
			}, 1)
			first, second := knownOpenCandidate("1"), knownOpenCandidate("2")
			status := http.StatusBadRequest
			switch scenario {
			case "year":
				second.Year = "2021"
			case "type":
				second.TypeName = "电视剧"
			case "unknown":
				first.Year, second.Year = "", ""
				status = http.StatusBadGateway
			}
			response := openTestRequest(t, a, "同名", "", "", []xptxOpenCandidate{first, second})
			if response.Code != status || calls != 0 {
				t.Fatalf("response = %d (%s), calls = %d", response.Code, response.Body.String(), calls)
			}
		})
	}
}

func TestDynamicTitleIdentityAndUnknownIsolation(t *testing.T) {
	a, _ := newSearchTestApp(t, func(w http.ResponseWriter, r *http.Request) {
		id := r.URL.Query().Get("ids")
		kind, year := "电影", "2020"
		if id == "series" {
			kind = "国产剧"
		}
		if id == "new-year" {
			year = "2021"
		}
		writeIdentityDetail(w, id, "同名", year, kind)
	}, 2)
	ids := map[string]bool{}
	for _, name := range []string{"movie", "series", "new-year", "unknown-a", "unknown-b", "unknown-site"} {
		c := knownOpenCandidate(name)
		year, kind := "2020", "电影"
		switch name {
		case "series":
			c.TypeName, kind = "电视剧", "电视剧"
		case "new-year":
			c.Year, year = "2021", "2021"
		case "unknown-a", "unknown-b", "unknown-site":
			c.Year, year = "", ""
		}
		if name == "unknown-site" {
			c.SiteKey, c.VodID = "mock:1", "unknown-a"
		}
		response := openTestRequest(t, a, "同名", year, kind, []xptxOpenCandidate{c})
		id := openedTitleID(t, response)
		if ids[id] {
			t.Fatalf("identity %s overwrote another title", name)
		}
		ids[id] = true
		if ttitle := a.db.GetTitle(id); ttitle == nil || (year == "" && ttitle.Year != 0) {
			t.Fatal("detail metadata promoted an unknown identity")
		}
		again := openedTitleID(t, openTestRequest(t, a, "同名", year, kind, []xptxOpenCandidate{c}))
		if again != id {
			t.Fatal("same selection changed its dynamic ID")
		}
	}
	for id := range ids {
		if a.db.GetTitle(id) == nil {
			t.Fatal("a previously opened identity disappeared")
		}
	}
}

func TestSingleUnknownCandidateCannotInjectAnotherYear(t *testing.T) {
	a, _ := newSearchTestApp(t, func(w http.ResponseWriter, r *http.Request) {
		writeIdentityDetail(w, r.URL.Query().Get("ids"), "同名", "2021", "电影")
	}, 1)
	c := knownOpenCandidate("unknown")
	c.Year = ""
	response := openTestRequest(t, a, "同名", "2020", "电影", []xptxOpenCandidate{c})
	if response.Code != http.StatusBadGateway || !strings.Contains(response.Body.String(), "冲突") {
		t.Fatalf("unknown candidate injected another year: %d %s", response.Code, response.Body.String())
	}
}

func TestOpenIdentityDoesNotInferYearFromTitle(t *testing.T) {
	c := knownOpenCandidate("id")
	c.Title, c.Year = "1984", ""
	selected, isolation, errs, err := openIdentity(newMediaIdentity("1984", "", "电影"), []xptxOpenCandidate{c})
	if err != nil || errs[0] != nil || selected.Year != "" || isolation == "" {
		t.Fatalf("numeric title became a year: %+v, %q, %v, %v", selected, isolation, errs, err)
	}
}
