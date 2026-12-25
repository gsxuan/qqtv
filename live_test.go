package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLivePlaylistFormats(t *testing.T) {
	m3u := "\ufeff#EXTM3U\r\n#EXTINF:-1 tvg-id=\"news\" group-title=\"新闻\" catchup=\"append\" catchup-source=\"?start={utc}\" catchup-days=\"7\",新闻频道\r\nhttps://example.com/live.m3u8?token=x\r\n"
	headers := map[string]string{"Referer": "https://example.com/"}
	chans := parseLivePlaylist(m3u, "test-live", "测试", headers)
	if len(chans) != 1 {
		t.Fatalf("channels: %d", len(chans))
	}
	ch := chans[0]
	if ch.Name != "新闻频道" || ch.Group != "新闻" || ch.EpgID != "news" || ch.Kind != "hls" || ch.CatchupDays != 7 || ch.Headers["Referer"] != headers["Referer"] {
		t.Fatalf("channel: %+v", ch)
	}
	if again := parseLivePlaylist(m3u, "test-live", "测试", headers); again[0].ID != ch.ID {
		t.Fatal("unstable channel id")
	}
	txt := "地方,#genre#\n广州,https://example.com/a.m3u8$线路1#https://example.com/b.m3u8\n非法,javascript:alert(1)\n"
	got := parseLivePlaylist(txt, "txt-live", "TXT", nil)
	if len(got) != 1 || got[0].Group != "地方" || got[0].URL != "https://example.com/a.m3u8" || len(got[0].Lines) != 2 || got[0].Lines[0].Label != "线路1" || got[0].Lines[0].ID == got[0].Lines[1].ID {
		t.Fatalf("TXT: %+v", got)
	}
	labeled := "#EXTM3U\n#EXTINF:-1 group-title=\"央视\" line-label=\"官方 4K\" quality=\"4k\",测试台\nhttps://example.com/4k.m3u8\n#EXTINF:-1 group-title=\"央视\" line-label=\"备用 标清\" quality=\"SD\",测试台\nhttps://example.com/sd.m3u8\n"
	multi := parseLivePlaylist(labeled, "test-live", "测试", nil)
	if len(multi) != 1 || len(multi[0].Lines) != 2 || multi[0].Lines[0].Label != "官方 4K" || multi[0].Lines[0].Quality != "4k" || multi[0].Lines[1].Quality != "sd" {
		t.Fatalf("labeled M3U lines: %+v", multi)
	}
	if normalizeLiveQuality("", "", "https://example.com/1080p/index.m3u8") != "1080p" || liveQualityRank("4k") <= liveQualityRank("1080p") || liveQualityRank("1080p") <= liveQualityRank("hd") || liveQualityRank("hd") <= liveQualityRank("sd") {
		t.Fatal("quality normalization/ranking broken")
	}
}

func TestLiveInlineAndRemoteLoad(t *testing.T) {
	a := newLifecycleTestApp(t)
	playlist := "#EXTM3U\n#EXTINF:-1,公开新闻\nhttps://example.com/news.m3u8\n"
	inline := &SkillFile{ID: "live-inline", Name: "精选", Type: "live", PlaylistText: playlist}
	chans, _, _, err := a.loadLiveSkill(context.Background(), inline)
	if err != nil || len(chans) != 1 {
		t.Fatalf("inline: %v %+v", err, chans)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, _, err := a.loadLiveSkill(ctx, inline); err == nil {
		t.Fatal("canceled inline load succeeded")
	}
	if _, _, _, err := a.loadLiveSkill(context.Background(), &SkillFile{PlaylistText: strings.Repeat("x", (8<<20)+1)}); err == nil {
		t.Fatal("oversized inline load succeeded")
	}
	if _, _, _, err := a.loadLiveSkill(context.Background(), &SkillFile{URL: "local:../outside.m3u"}); err == nil {
		t.Fatal("local traversal succeeded")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Live-Test") != "yes" {
			http.Error(w, "missing header", 403)
			return
		}
		_, _ = io.WriteString(w, playlist)
	}))
	defer srv.Close()
	a.gw.client = localIdleClient(time.Second)
	defer a.gw.client.CloseIdleConnections()
	inline.URL = srv.URL
	inline.Headers = map[string]string{"X-Live-Test": "yes"}
	inline.PlaylistText = "invalid inline"
	chans, _, _, err = a.loadLiveSkill(context.Background(), inline)
	if err != nil || len(chans) != 1 {
		t.Fatalf("remote takes precedence: %v %+v", err, chans)
	}
}

func TestLiveReloadAndIssues(t *testing.T) {
	a := newLifecycleTestApp(t)
	path := filepath.Join(a.skillsDir, "live-test.json")
	writeSkill := func(text string) {
		t.Helper()
		raw, err := json.Marshal(SkillFile{ID: "live-test", Name: "测试频道", Type: "live", PlaylistText: text})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, raw, 0600); err != nil {
			t.Fatal(err)
		}
		if err := a.LoadSkills(); err != nil {
			t.Fatal(err)
		}
	}
	writeSkill("#EXTM3U\n#EXTINF:-1,首次\nhttps://example.com/one.m3u8\n")
	if len(a.live.channels) != 1 || a.live.channels[0].Name != "首次" {
		t.Fatal("initial load failed")
	}
	writeSkill("#EXTM3U\n#EXTINF:-1,刷新后\nhttps://example.com/two.m3u8\n")
	if len(a.live.channels) != 1 || a.live.channels[0].Name != "刷新后" {
		t.Fatal("reload did not replace live data")
	}
	writeSkill("invalid playlist")
	w := httptest.NewRecorder()
	a.handleLiveChannels(w, httptest.NewRequest(http.MethodGet, "/api/live/channels", nil))
	var got struct {
		Total  int                            `json:"total"`
		Issues []struct{ Name, Error string } `json:"issues"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Total != 0 || len(got.Issues) != 1 || got.Issues[0].Name != "测试频道" || got.Issues[0].Error == "" {
		t.Fatalf("issues: %s", w.Body.String())
	}
}

func TestLiveSessionAndGatewayChain(t *testing.T) {
	a := newLifecycleTestApp(t)
	segment := strings.Repeat("media-packet", 200)
	mediaPath := "/video/index.m3u8"
	if strings.Contains(t.Name(), "Extensionless") {
		mediaPath = "/video/channel"
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Live-Test") != "yes" {
			http.Error(w, "missing live headers", 403)
			return
		}
		switch r.URL.Path {
		case "/master.m3u8":
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			_, _ = io.WriteString(w, "#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=1000000\n"+strings.TrimPrefix(mediaPath, "/")+"\n")
		case mediaPath:
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			_, _ = io.WriteString(w, "#EXTM3U\n#EXT-X-TARGETDURATION:6\n#EXTINF:6,\nsegment.ts\n")
		case "/video/segment.ts":
			w.Header().Set("Content-Type", "video/mp2t")
			_, _ = io.WriteString(w, segment)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	a.gw.client = localIdleClient(time.Second)
	defer a.gw.client.CloseIdleConnections()
	a.setLiveData([]*LiveChannel{{ID: "live-test", Name: "公开直播", URL: srv.URL + "/master.m3u8", Kind: "hls", Headers: map[string]string{"X-Live-Test": "yes"}}}, nil, nil)
	w := httptest.NewRecorder()
	a.handleLiveSession(w, httptest.NewRequest(http.MethodPost, "/api/live/session", strings.NewReader(`{"channelId":"live-test"}`)))
	var result struct {
		PlayURL string `json:"playUrl"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != 200 || !strings.HasPrefix(result.PlayURL, "/g/") {
		t.Fatalf("session: %d %s %v", w.Code, w.Body.String(), err)
	}
	target := result.PlayURL
	for depth := 0; depth < 3; depth++ {
		w = httptest.NewRecorder()
		a.gw.ServeHTTP(w, httptest.NewRequest(http.MethodGet, target, nil))
		if w.Code != 200 {
			t.Fatalf("gateway depth %d: %d %s", depth, w.Code, w.Body.String())
		}
		if depth == 2 {
			if w.Body.String() != segment {
				t.Fatalf("segment bytes changed: %q", w.Body.String())
			}
			break
		}
		if strings.Contains(w.Body.String(), srv.URL) {
			t.Fatal("upstream URLs were not rewritten")
		}
		for _, line := range strings.Split(w.Body.String(), "\n") {
			if strings.HasPrefix(line, "/g/") {
				target = line
				break
			}
		}
	}
}

func TestLiveExtensionlessPlaylistGatewayChain(t *testing.T) {
	TestLiveSessionAndGatewayChain(t)
}

func TestLiveRejectsUnavailableAndUnsupported(t *testing.T) {
	a := newLifecycleTestApp(t)
	for _, target := range []string{"rtmp://example.com/live", "rtsp://example.com/live", "https://example.com/live.flv"} {
		a.setLiveData([]*LiveChannel{{ID: "live-test", URL: target, Kind: liveKind(target)}}, nil, nil)
		w := httptest.NewRecorder()
		a.handleLiveSession(w, httptest.NewRequest(http.MethodPost, "/api/live/session", strings.NewReader(`{"channelId":"live-test"}`)))
		if w.Code != 400 || !strings.Contains(w.Body.String(), "暂不支持") {
			t.Fatalf("unsupported %s: %d %s", target, w.Code, w.Body.String())
		}
	}
	w := httptest.NewRecorder()
	a.handleLiveSession(w, httptest.NewRequest(http.MethodPost, "/api/live/session", strings.NewReader(`{"channelId":"missing"}`)))
	if w.Code != 404 {
		t.Fatalf("missing channel: %d", w.Code)
	}
}

func TestDefaultPublicLiveSkill(t *testing.T) {
	raw, err := defaultSkillsFS.ReadFile("default_skills/live-public.json")
	if err != nil {
		t.Fatal(err)
	}
	var sf SkillFile
	if err := json.Unmarshal(raw, &sf); err != nil {
		t.Fatal(err)
	}
	if sf.Type != "live" || sf.ID != "live-public" || sf.PlaylistText == "" {
		t.Fatal("invalid public skill")
	}
	a := newLifecycleTestApp(t)
	chans, _, _, err := a.loadLiveSkill(context.Background(), &sf)
	if err != nil || len(chans) != 68 {
		t.Fatalf("public skill: %d %v", len(chans), err)
	}
	seen := map[string]bool{}
	lines := 0
	for _, ch := range chans {
		if ch.Kind != "hls" || seen[ch.ID] || len(ch.Lines) == 0 {
			t.Fatalf("invalid channel: %+v", ch)
		}
		for _, line := range ch.Lines {
			if line.Quality == "" || line.Label == "" || line.Quality != normalizeLiveQuality(line.Quality, "", "") {
				t.Fatalf("invalid line metadata: %+v", line)
			}
			lines++
		}
		seen[ch.ID] = true
	}
	if len(chans) < 60 || lines < 150 {
		t.Fatalf("public skill coverage: %d channels %d lines", len(chans), lines)
	}
}
