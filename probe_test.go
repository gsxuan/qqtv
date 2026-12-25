package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func newProbeTestDB(t *testing.T, qualities map[string]string) *DB {
	t.Helper()
	db := newTestDB(t)
	sources := make([]*Source, 0, len(qualities))
	for id, quality := range qualities {
		sources = append(sources, &Source{
			ID: id, TitleID: "probe-title", Label: id, Kind: "mp4", Quality: quality,
			Enabled: true, InSkill: true,
		})
	}
	db.ReplaceDynamicTitle(&Title{ID: "probe-title", Title: "Probe test"}, sources)
	return db
}

func probeSample(id string, kbps int) ProbeResult {
	return ProbeResult{SourceID: id, OK: true, Kbps: kbps, TTFBMs: 50, TotalMs: 200, Bytes: 131072}
}

func TestSourceQualityHeight(t *testing.T) {
	for _, tc := range []struct {
		quality string
		height  int
	}{
		{"2160p", 2160}, {"4K", 2160}, {"蓝光 4k HDR", 2160}, {"4K原画", 2160},
		{"1440P", 1440}, {"1080p HDR", 1080}, {"720 p", 720}, {"480p", 480},
		{"360p", 360}, {"240p", 240}, {"720p/2160p", 2160},
		{"", 0}, {"蓝光原画", 0}, {"高清", 0}, {"HD", 0}, {"UHD", 0}, {"2K", 0},
		{"2160", 0}, {"1720p", 0}, {"14k", 0}, {"1080pixels", 0}, {"x1080p", 0},
	} {
		t.Run(tc.quality, func(t *testing.T) {
			if got := sourceQualityHeight(tc.quality); got != tc.height {
				t.Fatalf("height(%q) = %d, want %d", tc.quality, got, tc.height)
			}
		})
	}
}

func TestRequiredKbpsFromExplicitQuality(t *testing.T) {
	for _, tc := range []struct {
		source Source
		want   int
	}{
		{Source{Quality: "4K", Kind: "mp4"}, 16000},
		{Source{Quality: "1440p", Kind: "hls"}, 10000},
		{Source{Quality: "1080p", Kind: "local"}, 6000},
		{Source{Quality: "720p", Kind: "hls"}, 3000},
		{Source{Quality: "480p"}, 1500},
		{Source{Quality: "4K", BitrateKbps: 24000}, 24000},
		{Source{Quality: "蓝光原画", Kind: "hls"}, 6000},
		{Source{Quality: "蓝光原画", Kind: "local"}, 3000},
		{Source{Quality: "蓝光原画", Kind: "mp4"}, 3000},
		{Source{BitrateKbps: -1}, 3000},
	} {
		if got := requiredKbps(&tc.source); got != tc.want {
			t.Errorf("requiredKbps(%+v) = %d, want %d", tc.source, got, tc.want)
		}
	}
}

func TestRankAndRecordQualityStrategies(t *testing.T) {
	lowScore4K := probeSample("4k", 24000)
	lowScore4K.TTFBMs, lowScore4K.TotalMs = 900, 1000
	unstable4K := probeSample("4k", 19200)
	unstable4K.TTFBMs, unstable4K.TotalMs = 1200, 1300
	failed4K := ProbeResult{SourceID: "4k", Error: "timeout"}
	for _, tc := range []struct {
		name        string
		results     []ProbeResult
		options     []RankOptions
		order       []string
		best        string
		sustainable bool
		summary     string
	}{
		{
			name:    "legacy-default-4k-over-higher-network-score",
			results: []ProbeResult{probeSample("720", 9000), probeSample("4k", 20000)},
			order:   []string{"4k", "720"}, best: "4k", sustainable: true,
		},
		{
			name:    "viable-low-score-4k-still-wins",
			results: []ProbeResult{probeSample("720", 9000), lowScore4K},
			order:   []string{"4k", "720"}, best: "4k", sustainable: true,
		},
		{
			name:    "insufficient-4k-falls-back-to-720",
			results: []ProbeResult{probeSample("4k", 8000), probeSample("720", 4000)},
			order:   []string{"720", "4k"}, best: "720", sustainable: true,
		},
		{
			name:    "headroom-exactly-1-point-2",
			results: []ProbeResult{probeSample("720", 9000), probeSample("4k", 19200)},
			order:   []string{"4k", "720"}, best: "4k", sustainable: true,
		},
		{
			name:    "rounded-headroom-must-not-pass-threshold",
			results: []ProbeResult{probeSample("4k", 19199), probeSample("720", 9000)},
			order:   []string{"720", "4k"}, best: "720", sustainable: true,
		},
		{
			name:    "enough-bandwidth-but-score-below-40",
			results: []ProbeResult{unstable4K, probeSample("720", 4000)},
			order:   []string{"720", "4k"}, best: "720", sustainable: true,
		},
		{
			name:    "target-prefers-highest-at-or-below-1080",
			results: []ProbeResult{probeSample("4k", 64000), probeSample("1440", 15000), probeSample("720", 9000), probeSample("1080", 7200), probeSample("unknown", 200000)},
			options: []RankOptions{{QualityPreference: "1080"}},
			order:   []string{"1080", "720", "1440", "4k", "unknown"}, best: "1080", sustainable: true,
		},
		{
			name:    "target-without-exact-match-uses-lower-known",
			results: []ProbeResult{probeSample("4k", 64000), probeSample("720", 4000), probeSample("unknown", 200000)},
			options: []RankOptions{{QualityPreference: "1080"}},
			order:   []string{"720", "4k", "unknown"}, best: "720", sustainable: true,
		},
		{
			name:    "target-over-height-fallback-nearest-first",
			results: []ProbeResult{probeSample("4k", 64000), probeSample("1440", 15000), probeSample("1080", 7200), probeSample("unknown", 200000)},
			options: []RankOptions{{QualityPreference: "720"}},
			order:   []string{"1080", "1440", "4k", "unknown"}, best: "1080", sustainable: true, summary: "过高画质",
		},
		{
			name:    "unknown-high-throughput-does-not-become-4k",
			results: []ProbeResult{probeSample("unknown", 200000), probeSample("720", 4000)},
			order:   []string{"720", "unknown"}, best: "720", sustainable: true,
		},
		{
			name:    "unknown-viable-before-known-unsustainable-and-failed",
			results: []ProbeResult{failed4K, probeSample("720", 1000), probeSample("unknown", 6000)},
			order:   []string{"unknown", "720", "4k"}, best: "unknown", sustainable: true,
		},
		{
			name:    "unknown-only-uses-network-score",
			results: []ProbeResult{probeSample("unknown", 4000), probeSample("empty", 9000)},
			order:   []string{"empty", "unknown"}, best: "empty", sustainable: true,
		},
		{
			name:    "failed-high-quality-is-not-recommended",
			results: []ProbeResult{failed4K, probeSample("720", 4000)},
			order:   []string{"720", "4k"}, best: "720", sustainable: true,
		},
		{
			name:    "all-failed-no-recommendation",
			results: []ProbeResult{failed4K, {SourceID: "720"}},
			order:   []string{"4k", "720"}, summary: "不推荐任何源",
		},
		{
			name:    "smooth-preserves-network-ranking",
			results: []ProbeResult{probeSample("4k", 20000), probeSample("720", 9000)},
			options: []RankOptions{{Strategy: "smooth", QualityPreference: "2160"}},
			order:   []string{"720", "4k"}, best: "720", sustainable: true,
		},
		{
			name:    "auto-preserves-network-ranking",
			results: []ProbeResult{probeSample("4k", 20000), probeSample("720", 9000)},
			options: []RankOptions{{QualityPreference: "auto"}},
			order:   []string{"720", "4k"}, best: "720", sustainable: true,
		},
		{
			name:    "no-sustainable-candidate-explicit-network-fallback",
			results: []ProbeResult{probeSample("4k", 8000), probeSample("720", 2500)},
			order:   []string{"720", "4k"}, best: "720", summary: "无满足稳定阈值",
		},
		{
			name:    "equal-quality-tiebreak-network-score",
			results: []ProbeResult{probeSample("1080", 7200), probeSample("1080-fast", 9000)},
			order:   []string{"1080-fast", "1080"}, best: "1080-fast", sustainable: true,
		},
		{name: "empty", order: []string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := newProbeTestDB(t, map[string]string{
				"4k": "4K", "1440": "1440p", "1080": "1080p", "1080-fast": "1080p",
				"720": "720p", "unknown": "蓝光原画", "empty": "",
			})
			items, best, summary := db.RankAndRecord(tc.results, tc.options...)
			order := make([]string, 0, len(items))
			for _, item := range items {
				order = append(order, item.SourceID)
				if !strings.Contains(item.Reason, "源标注") || !strings.Contains(item.Reason, "测速采样仅供参考") {
					t.Errorf("missing metadata/sample caveats: %q", item.Reason)
				}
				if item.SourceID == "unknown" || item.SourceID == "empty" {
					if item.QualityHeight != 0 || item.Quality != "未知" {
						t.Errorf("unknown quality fabricated: %+v", item)
					}
				}
				if item.SourceID == "4k" && (item.QualityHeight != 2160 || item.Quality != "4K") {
					t.Errorf("4K metadata: %+v", item)
				}
				if src := db.GetSource(item.SourceID); src.Stats.Attempts != 1 {
					t.Errorf("probe not recorded exactly once: %+v", src.Stats)
				}
			}
			if !reflect.DeepEqual(order, tc.order) || best != tc.best {
				t.Fatalf("order=%v best=%q, want %v %q; items=%+v", order, best, tc.order, tc.best, items)
			}
			if best != "" && items[0].Sustainable != tc.sustainable {
				t.Errorf("sustainable=%v, want %v", items[0].Sustainable, tc.sustainable)
			}
			if !strings.Contains(summary, "画质来自源标注而非实测") || !strings.Contains(summary, tc.summary) {
				t.Errorf("summary: %q", summary)
			}
		})
	}
}

func TestRankAndRecordFiltersAndPersists(t *testing.T) {
	db := newProbeTestDB(t, map[string]string{"720": "720p"})
	db.ReplaceDynamicTitle(&Title{ID: "other-title"}, []*Source{{ID: "foreign", TitleID: "other-title", Quality: "4K"}})
	items, best, _ := db.RankAndRecord([]ProbeResult{
		probeSample("foreign", 100000), probeSample("720", 4000),
		{SourceID: "720", Error: "duplicate must not record"}, probeSample("missing", 100000),
		{SourceID: "foreign", Kbps: -1},
	}, RankOptions{TitleID: "probe-title"})
	if len(items) != 1 || best != "720" {
		t.Fatalf("filtered ranking: %+v, best=%q", items, best)
	}
	if err := db.FlushPersistence(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenDB(db.path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := reopened.Close(); err != nil {
			t.Error(err)
		}
	})
	local, foreign := reopened.GetSource("720"), reopened.GetSource("foreign")
	if local.Stats.Attempts != 1 || local.Stats.OK != 1 || local.Stats.SumKbps != 4000 || foreign.Stats.Attempts != 0 {
		t.Fatalf("persisted statistics polluted: local=%+v foreign=%+v", local.Stats, foreign.Stats)
	}
}

type probeCompareResponse struct {
	Ranking      []RankItem `json:"ranking"`
	BestSourceID string     `json:"bestSourceId"`
	Summary      string     `json:"summary"`
}

func callProbeCompare(t *testing.T, db *DB, body string) (*httptest.ResponseRecorder, probeCompareResponse) {
	t.Helper()
	a := &App{db: db}
	mux := http.NewServeMux()
	a.registerAPI(mux)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/probe/compare", strings.NewReader(body)))
	var response probeCompareResponse
	if w.Code == http.StatusOK {
		if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
	}
	return w, response
}

func TestProbeCompareHandlerStrategies(t *testing.T) {
	for _, tc := range []struct {
		name    string
		options map[string]any
		results []ProbeResult
		best    string
	}{
		{"default-quality-max", nil, []ProbeResult{probeSample("720", 9000), probeSample("4k", 20000)}, "4k"},
		{"quality-explicit", map[string]any{"strategy": "quality", "qualityPreference": "max"}, []ProbeResult{probeSample("720", 9000), probeSample("4k", 20000)}, "4k"},
		{"4k-insufficient", nil, []ProbeResult{probeSample("4k", 8000), probeSample("720", 4000)}, "720"},
		{"target-720", map[string]any{"qualityPreference": "720"}, []ProbeResult{probeSample("4k", 64000), probeSample("720", 4000)}, "720"},
		{"target-1080", map[string]any{"qualityPreference": "1080"}, []ProbeResult{probeSample("4k", 64000), probeSample("1080", 7200), probeSample("720", 9000)}, "1080"},
		{"target-1440", map[string]any{"qualityPreference": "1440"}, []ProbeResult{probeSample("4k", 64000), probeSample("1440", 12000)}, "1440"},
		{"target-2160", map[string]any{"qualityPreference": "2160"}, []ProbeResult{probeSample("720", 9000), probeSample("4k", 20000)}, "4k"},
		{"smooth", map[string]any{"strategy": "smooth"}, []ProbeResult{probeSample("4k", 20000), probeSample("720", 9000)}, "720"},
		{"auto", map[string]any{"qualityPreference": "auto"}, []ProbeResult{probeSample("4k", 20000), probeSample("720", 9000)}, "720"},
		{"unknown", nil, []ProbeResult{probeSample("unknown", 100000), probeSample("720", 4000)}, "720"},
		{"failed", nil, []ProbeResult{{SourceID: "4k"}, probeSample("720", 4000)}, "720"},
		{"all-failed", nil, []ProbeResult{{SourceID: "4k"}, {SourceID: "720"}}, ""},
		{"empty", nil, []ProbeResult{}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := newProbeTestDB(t, map[string]string{"4k": "2160p", "1440": "1440p", "1080": "1080p", "720": "720p", "unknown": "蓝光原画"})
			body := map[string]any{"results": tc.results, "titleId": "probe-title"}
			for key, value := range tc.options {
				body[key] = value
			}
			raw, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			w, response := callProbeCompare(t, db, string(raw))
			if w.Code != http.StatusOK || response.BestSourceID != tc.best || len(response.Ranking) != len(tc.results) {
				t.Fatalf("status=%d response=%s, want best %q", w.Code, w.Body.String(), tc.best)
			}
			if !strings.Contains(response.Summary, "源标注而非实测") || !strings.Contains(response.Summary, "测速采样仅供参考") {
				t.Errorf("summary caveats missing: %q", response.Summary)
			}
			for _, item := range response.Ranking {
				if !strings.Contains(w.Body.String(), `"qualityHeight":`) || !strings.Contains(w.Body.String(), `"sustainable":`) || item.Quality == "" {
					t.Errorf("missing rank contract fields: %s", w.Body.String())
				}
				if item.SourceID == "unknown" && (item.QualityHeight != 0 || item.Quality != "未知") {
					t.Errorf("unknown metadata: %+v", item)
				}
			}
		})
	}
}

func TestProbeCompareHandlerRejectsInvalidInputWithoutRecording(t *testing.T) {
	valid := `{"sourceId":"720","ok":true,"ttfbMs":50,"totalMs":200,"kbps":4000,"bytes":131072}`
	cases := []string{
		`null`, `[]`, `{`, `{"results":{}}`,
		`{"strategy":"fast","results":[` + valid + `]}`,
		`{"strategy":"Quality","results":[` + valid + `]}`,
		`{"strategy":true,"results":[` + valid + `]}`,
		`{"qualityPreference":"999","results":[` + valid + `]}`,
		`{"qualityPreference":"1080p","results":[` + valid + `]}`,
		`{"qualityPreference":"0","results":[` + valid + `]}`,
		`{"qualityPreference":1080,"results":[` + valid + `]}`,
		`{"results":[` + valid + `,{"sourceId":"720","kbps":NaN}]}`,
		`{"results":[` + valid + `,{"sourceId":"720","kbps":1e309}]}`,
		`{"results":[` + valid + `,{"sourceId":"720","kbps":9223372036854775808}]}`,
		`{"results":[` + valid + `,{"sourceId":"720","kbps":1.5}]}`,
	}
	for field, upper := range map[string]string{"ttfbMs": "600001", "totalMs": "600001", "kbps": "1000000001", "bytes": "1073741825"} {
		for _, value := range []string{"-1", upper} {
			cases = append(cases, fmt.Sprintf(`{"results":[%s,{"sourceId":"720","%s":%s}]}`, valid, field, value))
		}
	}
	cases = append(cases,
		`{"results":[`+valid+`,{"sourceId":"720","ttfbMs":600001}]}`,
		`{"results":[`+valid+`,{"sourceId":"720","totalMs":600001}]}`,
		`{"results":[`+valid+`,{"sourceId":"720","bytes":1073741825}]}`,
		`{"results":[`+strings.TrimSuffix(strings.Repeat(valid+",", 33), ",")+`]}`,
	)
	for i, raw := range cases {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			db := newProbeTestDB(t, map[string]string{"720": "720p"})
			w, _ := callProbeCompare(t, db, raw)
			if w.Code != http.StatusBadRequest {
				t.Fatalf("status=%d for %s: %s", w.Code, raw, w.Body.String())
			}
			if stats := db.GetSource("720").Stats; stats.Attempts != 0 {
				t.Fatalf("invalid request partially recorded: %+v", stats)
			}
		})
	}
}

func TestProbeCompareHandlerDuplicateAndCrossTitleIsolation(t *testing.T) {
	db := newProbeTestDB(t, map[string]string{"720": "720p", "4k": "4K"})
	db.ReplaceDynamicTitle(&Title{ID: "other-title"}, []*Source{{ID: "foreign", TitleID: "other-title", Quality: "4K"}})
	w, response := callProbeCompare(t, db, `{"titleId":"probe-title","results":[
		{"sourceId":"foreign","ok":true,"kbps":100000},
		{"sourceId":"4k","ok":true,"kbps":20000},
		{"sourceId":"4k","ok":false,"error":"duplicate"},
		{"sourceId":"missing","ok":true,"kbps":100000},
		{"sourceId":"720","ok":true,"kbps":9000}
	]}`)
	if w.Code != http.StatusOK || response.BestSourceID != "4k" || len(response.Ranking) != 2 {
		t.Fatalf("status=%d response=%s", w.Code, w.Body.String())
	}
	if db.GetSource("foreign").Stats.Attempts != 0 || db.GetSource("4k").Stats.Attempts != 1 || db.GetSource("720").Stats.Attempts != 1 {
		t.Fatal("duplicate or cross-title statistics pollution")
	}
	w, response = callProbeCompare(t, db, `{"titleId":"missing-title","results":[{"sourceId":"720","ok":true,"kbps":9000}]}`)
	if w.Code != http.StatusOK || response.BestSourceID != "" || len(response.Ranking) != 0 || db.GetSource("720").Stats.Attempts != 1 {
		t.Fatalf("mismatched title changed ranking/statistics: %s", w.Body.String())
	}
}

func TestProbeCompareHandlerAccepts32AndNumericBoundaries(t *testing.T) {
	qualities := make(map[string]string)
	results := make([]ProbeResult, 32)
	for i := range results {
		id := fmt.Sprintf("source-%02d", i)
		qualities[id] = "720p"
		results[i] = probeSample(id, 4000)
	}
	db := newProbeTestDB(t, qualities)
	raw, err := json.Marshal(map[string]any{"results": results})
	if err != nil {
		t.Fatal(err)
	}
	w, response := callProbeCompare(t, db, string(raw))
	if w.Code != http.StatusOK || len(response.Ranking) != 32 || response.BestSourceID != "source-00" {
		t.Fatalf("32 results rejected: %d %s", w.Code, w.Body.String())
	}
	for _, result := range results {
		if db.GetSource(result.SourceID).Stats.Attempts != 1 {
			t.Fatal("valid unique result not recorded")
		}
	}
	w, _ = callProbeCompare(t, db, `{"results":[{"sourceId":"source-00","ok":true,"ttfbMs":600000,"totalMs":600000,"kbps":1000000000,"bytes":1073741824}]}`)
	if w.Code != http.StatusOK {
		t.Fatalf("upper numeric boundaries rejected: %s", w.Body.String())
	}
	w, response = callProbeCompare(t, db, `{"results":[{"sourceId":"source-00","ok":true,"ttfbMs":0,"totalMs":0,"kbps":0,"bytes":0}]}`)
	if w.Code != http.StatusOK || len(response.Ranking) != 1 || response.Ranking[0].Sustainable {
		t.Fatalf("zero numeric boundaries: %s", w.Body.String())
	}
}
