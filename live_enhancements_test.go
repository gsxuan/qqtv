package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestLiveLinesMergeAndStableIdentity(t *testing.T) {
	text := "新闻,#genre#\n频道,https://example.com/a.m3u8$主线#https://example.com/b.m3u8$备用\n频道,https://example.com/a.m3u8$重复\n地方,#genre#\n频道,https://example.com/c.m3u8\n"
	channels := parseLivePlaylist(text, "test", "测试", nil)
	if len(channels) != 2 || len(channels[0].Lines) != 2 || channels[0].Lines[0].Label != "主线" || channels[0].Lines[1].Label != "备用" {
		t.Fatalf("merge: %+v", channels)
	}
	changed := parseLivePlaylist(strings.ReplaceAll(text, "/a.m3u8", "/new.m3u8"), "test", "测试", nil)
	if changed[0].ID != channels[0].ID || changed[0].Lines[0].ID == channels[0].Lines[0].ID {
		t.Fatal("channel identity should survive a URL update; line identity should not")
	}
	m3u := "#EXTM3U\n#EXTINF:-1 tvg-id=\"a\" group-title=\"新闻\",同名\nhttps://example.com/a.m3u8\n#EXTINF:-1 tvg-id=\"a\" group-title=\"新闻\",同名\nhttps://example.com/b.m3u8\n#EXTINF:-1 tvg-id=\"b\" group-title=\"新闻\",同名\nhttps://example.com/c.m3u8\n"
	got := parseLivePlaylist(m3u, "test", "测试", nil)
	if len(got) != 2 || len(got[0].Lines) != 2 || got[0].TVGID == got[1].TVGID {
		t.Fatalf("M3U merge: %+v", got)
	}
	many := "频道,"
	for i := range 20 {
		if i > 0 {
			many += "#"
		}
		many += fmt.Sprintf("https://example.com/%d.m3u8", i)
	}
	if n := len(parseLivePlaylist(many, "test", "测试", nil)[0].Lines); n != 8 {
		t.Fatalf("unbounded lines: %d", n)
	}
}

func TestLiveSessionLineSelection(t *testing.T) {
	a := newLifecycleTestApp(t)
	ch := parseLivePlaylist("频道,https://example.com/a.m3u8$主线#https://example.com/b.m3u8$备用", "test", "测试", map[string]string{"X-Test": "yes"})[0]
	a.setLiveData([]*LiveChannel{ch}, nil, nil)
	key := ch.ID + "|" + ch.Lines[1].ID
	a.live.health[key] = LiveHealth{ChannelID: ch.ID, LineID: ch.Lines[1].ID, OK: true, TotalMs: 10, At: time.Now()}
	run := func(line string, start, stop int64, status int, expected int) {
		t.Helper()
		data, _ := json.Marshal(map[string]any{"channelId": ch.ID, "lineId": line, "start": start, "stop": stop})
		w := httptest.NewRecorder()
		a.handleLiveSession(w, httptest.NewRequest(http.MethodPost, "/api/live/session", strings.NewReader(string(data))))
		if w.Code != status {
			t.Fatalf("session status: %d %s", w.Code, w.Body.String())
		}
		if status != 200 {
			return
		}
		var result struct {
			PlayURL string     `json:"playUrl"`
			LineID  string     `json:"lineId"`
			Lines   []LiveLine `json:"lines"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if result.LineID != ch.Lines[expected].ID || len(result.Lines) != 2 {
			t.Fatalf("wrong selection: %s", w.Body.String())
		}
		token := strings.Split(result.PlayURL, "/")[2]
		session := a.gw.getSession(token)
		if session.URL != ch.Lines[expected].URL || session.Headers["X-Test"] != "yes" {
			t.Fatalf("lost line or headers: %+v", session)
		}
		if strings.Contains(w.Body.String(), "example.com") {
			t.Fatal("line response leaked upstream URL")
		}
	}
	run("", 0, 0, 200, 1)
	run(ch.Lines[0].ID, 0, 0, 200, 0)
	run("missing", 0, 0, 404, 0)
	run("", 100, 0, 400, 0)
	h := a.live.health[key]
	h.At = time.Now().Add(-6 * time.Minute)
	a.live.health[key] = h
	run("", 0, 0, 200, 0)
}

func TestLiveSessionPrefersQualityThenSpeed(t *testing.T) {
	a := newLifecycleTestApp(t)
	m3u := "#EXTM3U\n#EXTINF:-1 line-label=\"高清慢\" quality=\"1080p\",测试台\nhttps://example.com/slow1080.m3u8\n#EXTINF:-1 line-label=\"高清快\" quality=\"1080p\",测试台\nhttps://example.com/fast1080.m3u8\n#EXTINF:-1 line-label=\"标清快\" quality=\"sd\",测试台\nhttps://example.com/fastsd.m3u8\n"
	ch := parseLivePlaylist(m3u, "test", "测试", nil)[0]
	a.setLiveData([]*LiveChannel{ch}, nil, nil)
	now := time.Now()
	for i, line := range ch.Lines {
		ttfb := []int{500, 40, 10}[i]
		a.live.health[ch.ID+"|"+line.ID] = LiveHealth{ChannelID: ch.ID, LineID: line.ID, Quality: line.Quality, OK: true, TTFBMs: ttfb, TotalMs: ttfb + 20, Kbps: 5000, At: now}
	}
	selectLine := func() string {
		t.Helper()
		w := httptest.NewRecorder()
		data, _ := json.Marshal(map[string]any{"channelId": ch.ID})
		a.handleLiveSession(w, httptest.NewRequest(http.MethodPost, "/api/live/session", strings.NewReader(string(data))))
		if w.Code != 200 {
			t.Fatalf("session: %d %s", w.Code, w.Body.String())
		}
		var result struct {
			LineID string `json:"lineId"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result.LineID
	}
	if got := selectLine(); got != ch.Lines[1].ID {
		t.Fatalf("want fastest 1080p line, got %s", got)
	}
	// If the fast 1080p line is unhealthy, quality still beats the faster SD line.
	h := a.live.health[ch.ID+"|"+ch.Lines[1].ID]
	h.OK = false
	a.live.health[ch.ID+"|"+ch.Lines[1].ID] = h
	if got := selectLine(); got != ch.Lines[0].ID {
		t.Fatalf("want healthy 1080p over SD, got %s", got)
	}
	// With no healthy 1080p line, the healthy SD line is selected.
	h = a.live.health[ch.ID+"|"+ch.Lines[0].ID]
	h.OK = false
	a.live.health[ch.ID+"|"+ch.Lines[0].ID] = h
	if got := selectLine(); got != ch.Lines[2].ID {
		t.Fatalf("want healthy SD fallback, got %s", got)
	}
	// Stale measurements are ignored; default order is returned.
	h = a.live.health[ch.ID+"|"+ch.Lines[2].ID]
	h.At = now.Add(-6 * time.Minute)
	a.live.health[ch.ID+"|"+ch.Lines[2].ID] = h
	if got := selectLine(); got != ch.Lines[0].ID {
		t.Fatalf("want default first line after stale health, got %s", got)
	}
}

func TestLiveProbeMediaAndConcurrency(t *testing.T) {
	a := newLifecycleTestApp(t)
	var active, peak, started atomic.Int32
	gate := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := active.Add(1)
		defer active.Add(-1)
		for old := peak.Load(); n > old; old = peak.Load() {
			if peak.CompareAndSwap(old, n) {
				break
			}
		}
		if started.Add(1) == 4 {
			close(gate)
		}
		select {
		case <-gate:
		case <-r.Context().Done():
			return
		}
		if r.Header.Get("X-Live-Test") != "yes" {
			http.Error(w, "missing header", 403)
			return
		}
		if strings.HasSuffix(r.URL.Path, ".m3u8") {
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			io.WriteString(w, "#EXTM3U\n#EXT-X-TARGETDURATION:6\n#EXTINF:6,\nsegment.ts\n")
			return
		}
		w.Header().Set("Content-Type", "video/mp2t")
		io.WriteString(w, strings.Repeat("media-packet", 200))
	}))
	defer srv.Close()
	a.gw.client = localIdleClient(time.Second)
	defer a.gw.client.CloseIdleConnections()
	channels := []*LiveChannel{}
	ids := []string{}
	for i := range 12 {
		ch := parseLivePlaylist(fmt.Sprintf("频道%d,%s/%d.m3u8", i, srv.URL, i), "test", "测试", map[string]string{"X-Live-Test": "yes"})[0]
		channels = append(channels, ch)
		ids = append(ids, ch.ID)
	}
	a.setLiveData(channels, nil, nil)
	body, _ := json.Marshal(map[string]any{"channelIds": ids})
	w := httptest.NewRecorder()
	a.handleLiveProbe(w, httptest.NewRequest(http.MethodPost, "/api/live/probe", strings.NewReader(string(body))))
	if w.Code != 200 {
		t.Fatalf("probe: %d %s", w.Code, w.Body.String())
	}
	var result struct {
		Results []LiveHealth `json:"results"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Results) != 12 || peak.Load() > 8 || peak.Load() < 2 {
		t.Fatalf("count/concurrency: %d %d", len(result.Results), peak.Load())
	}
	for _, h := range result.Results {
		if !h.OK || h.Bytes == 0 || h.At.IsZero() {
			t.Fatalf("invalid media result: %+v", h)
		}
	}
	if len(a.live.health) != 12 {
		t.Fatal("probe cache missing results")
	}
}

func TestLiveProbeHistoryAccumulates(t *testing.T) {
	a := newLifecycleTestApp(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, ".m3u8") {
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			_, _ = io.WriteString(w, "#EXTM3U\n#EXT-X-TARGETDURATION:6\n#EXTINF:6,\nsegment.ts\n")
			return
		}
		w.Header().Set("Content-Type", "video/mp2t")
		_, _ = io.WriteString(w, strings.Repeat("media-packet", 300))
	}))
	defer srv.Close()
	a.gw.client = localIdleClient(time.Second)
	defer a.gw.client.CloseIdleConnections()
	ch := parseLivePlaylist("频道,"+srv.URL+"/index.m3u8", "test", "测试", nil)[0]
	a.setLiveData([]*LiveChannel{ch}, nil, nil)
	run := func() LiveHealth {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"channelIds": []string{ch.ID}})
		w := httptest.NewRecorder()
		a.handleLiveProbe(w, httptest.NewRequest(http.MethodPost, "/api/live/probe", strings.NewReader(string(body))))
		if w.Code != 200 {
			t.Fatalf("probe: %d %s", w.Code, w.Body.String())
		}
		var result struct {
			Results []LiveHealth `json:"results"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || len(result.Results) != 1 {
			t.Fatalf("probe result: %v %s", err, w.Body.String())
		}
		return result.Results[0]
	}
	first := run()
	if !first.OK || len(first.History) != 1 || first.History[0].TTFBMs != first.TTFBMs {
		t.Fatalf("first probe history: %+v", first)
	}
	time.Sleep(2 * time.Millisecond)
	second := run()
	if !second.OK || len(second.History) != 2 || second.History[0].TTFBMs != first.History[0].TTFBMs || second.History[1].TTFBMs != second.TTFBMs {
		t.Fatalf("second probe history: %+v", second)
	}
	// Even when the health entry is older than five minutes, history remains available to the channels API.
	h := a.live.health[ch.ID+"|"+ch.Lines[0].ID]
	h.At = time.Now().Add(-10 * time.Minute)
	a.live.health[ch.ID+"|"+ch.Lines[0].ID] = h
	w := httptest.NewRecorder()
	a.handleLiveChannels(w, httptest.NewRequest(http.MethodGet, "/api/live/channels", nil))
	var payload struct {
		Health []LiveHealth `json:"health"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil || len(payload.Health) != 1 || len(payload.Health[0].History) != 2 {
		t.Fatalf("channels history: %v %s", err, w.Body.String())
	}
}

func TestLiveProbeLimitsAndInvalidMedia(t *testing.T) {
	a := newLifecycleTestApp(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/index.m3u8" {
			io.WriteString(w, "#EXTM3U\n#EXTINF:6,\nerror.html\n")
			return
		}
		w.Header().Set("Content-Type", "text/html")
		io.WriteString(w, "<html>not a video</html>")
	}))
	defer srv.Close()
	a.gw.client = localIdleClient(time.Second)
	defer a.gw.client.CloseIdleConnections()
	ch := parseLivePlaylist("频道,"+srv.URL+"/index.m3u8", "test", "测试", nil)[0]
	a.setLiveData([]*LiveChannel{ch}, nil, nil)
	h := a.probeLiveLine(context.Background(), ch, ch.Lines[0])
	if h.OK || h.Error == "" {
		t.Fatal("HTTP 200 HTML was accepted as video")
	}
	w := httptest.NewRecorder()
	a.handleLiveProbe(w, httptest.NewRequest(http.MethodPost, "/api/live/probe", strings.NewReader(`{"channelIds":[]}`)))
	if w.Code != 400 {
		t.Fatal("empty selection accepted")
	}
	w = httptest.NewRecorder()
	a.handleLiveProbe(w, httptest.NewRequest(http.MethodPost, "/api/live/probe", strings.NewReader(`{"channelIds":["missing"]}`)))
	if w.Code != 404 {
		t.Fatal("missing channel accepted")
	}
	body := fmt.Sprintf(`{"channelIds":[%q]}`, ch.ID)
	a.live.probing <- struct{}{}
	w = httptest.NewRecorder()
	a.handleLiveProbe(w, httptest.NewRequest(http.MethodPost, "/api/live/probe", strings.NewReader(body)))
	<-a.live.probing
	if w.Code != 429 {
		t.Fatal("overlapping probe admitted")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	w = httptest.NewRecorder()
	a.handleLiveProbe(w, httptest.NewRequest(http.MethodPost, "/api/live/probe", strings.NewReader(body)).WithContext(ctx))
	if w.Code != 408 || len(a.live.health) != 0 {
		t.Fatal("canceled probe changed state")
	}
}

func TestLiveEpgRefreshAndGuide(t *testing.T) {
	a := newLifecycleTestApp(t)
	var phase atomic.Int32
	phase.Store(1)
	var requests atomic.Int32
	start := time.Now().Truncate(time.Hour)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.URL.Path != "/epg.xml" {
			http.Error(w, "unexpected playlist or VOD reload", 500)
			return
		}
		if phase.Load() == 3 {
			http.Error(w, "unavailable", 503)
			return
		}
		fmt.Fprintf(w, `<tv><programme channel="news" start="%s" stop="%s"><title>节目%d</title></programme></tv>`, start.Format("20060102150405 -0700"), start.Add(time.Hour).Format("20060102150405 -0700"), phase.Load())
	}))
	defer srv.Close()
	a.gw.client = localIdleClient(time.Second)
	defer a.gw.client.CloseIdleConnections()
	sf := SkillFile{ID: "live-test", Name: "节目单测试", Type: "live", Epg: srv.URL + "/epg.xml", PlaylistText: "#EXTM3U\n#EXTINF:-1 tvg-id=\"news\",新闻\nhttps://example.com/news.m3u8\n#EXTINF:-1,其他\nhttps://example.com/other.m3u8\n"}
	raw, _ := json.Marshal(sf)
	if err := os.WriteFile(filepath.Join(a.skillsDir, "live-test.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err := a.LoadSkills(); err != nil {
		t.Fatal(err)
	}
	ch := a.live.channels[0]
	if requests.Load() != 1 || a.liveProgramsFor(ch)[0].Title != "节目1" {
		t.Fatal("initial EPG missing")
	}
	phase.Store(2)
	n, issues := a.refreshLiveEpg(context.Background())
	if n != 1 || len(issues) != 0 || requests.Load() != 2 || a.liveProgramsFor(ch)[0].Title != "节目2" {
		t.Fatalf("refresh: %d %+v", n, issues)
	}
	at := a.live.epgAt[sf.ID]
	phase.Store(3)
	n, issues = a.refreshLiveEpg(context.Background())
	if n != 0 || len(issues) != 1 || a.liveProgramsFor(ch)[0].Title != "节目2" || !a.live.epgAt[sf.ID].Equal(at) {
		t.Fatal("failed refresh discarded successful EPG")
	}
	w := httptest.NewRecorder()
	a.handleLiveGuide(w, httptest.NewRequest(http.MethodGet, "/api/live/guide?date="+start.Format("2006-01-02")+"&limit=1", nil))
	var guide struct {
		Total    int `json:"total"`
		Channels []struct {
			ID       string
			Programs []EpgProgram
		} `json:"channels"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &guide); err != nil {
		t.Fatal(err)
	}
	if w.Code != 200 || guide.Total != 2 || len(guide.Channels) != 1 || len(guide.Channels[0].Programs) != 1 {
		t.Fatalf("guide: %s", w.Body.String())
	}
	for _, query := range []string{"date=invalid", "offset=-1", "limit=101", "limit=zero"} {
		w = httptest.NewRecorder()
		a.handleLiveGuide(w, httptest.NewRequest(http.MethodGet, "/api/live/guide?"+query, nil))
		if w.Code != 400 {
			t.Fatalf("invalid guide query accepted: %s", query)
		}
	}
	w = httptest.NewRecorder()
	a.handleLiveGuide(w, httptest.NewRequest(http.MethodGet, "/api/live/guide?offset=999", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"channels":[]`) {
		t.Fatal("out-of-range page not empty")
	}
	a.skillsMu.Lock()
	n, issues = a.refreshLiveEpg(context.Background())
	a.skillsMu.Unlock()
	if n != 0 || len(issues) != 1 {
		t.Fatal("refresh did not reject busy skill loader")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	before := requests.Load()
	n, issues = a.refreshLiveEpg(ctx)
	if n != 0 || len(issues) != 1 || requests.Load() != before {
		t.Fatal("canceled EPG refresh fetched or modified data")
	}
}

func TestLiveEpgEmptyAndInvalidGzip(t *testing.T) {
	a := newLifecycleTestApp(t)
	channels, _, at, err := a.loadLiveSkill(context.Background(), &SkillFile{ID: "no-epg", PlaylistText: "频道,https://example.com/live.m3u8"})
	if err != nil || len(channels) != 1 || !at.IsZero() {
		t.Fatal("unconfigured EPG reported as updated")
	}
	path := filepath.Join(a.mediaDir, "invalid.xml.gz")
	if err := os.WriteFile(path, []byte("not gzip"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := a.readLiveEpg(context.Background(), "local:invalid.xml.gz", nil, time.Second); err == nil {
		t.Fatal("invalid gzip accepted")
	}
	if got := parseXMLTV([]byte(`<tv><programme channel="x" start="20261218020000 +0800" stop="20261218010000 +0800"><title>invalid</title></programme></tv>`)); len(got) != 0 {
		t.Fatal("backwards program accepted")
	}
	w := httptest.NewRecorder()
	a.handleLiveEpgRefresh(w, httptest.NewRequest(http.MethodPost, "/api/live/epg/refresh", strings.NewReader("{}")))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"refreshed":0`) {
		t.Fatal("empty EPG refresh failed")
	}
}
