package main

import (
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestVipStreamQualityParsing(t *testing.T) {
	if got, bw := vipParseHLSVariants([]byte("#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=2500000,RESOLUTION=1280x720\nlow.m3u8\n#EXT-X-STREAM-INF:BANDWIDTH=6000000,RESOLUTION=1920x1080\nhigh.m3u8\n")); got != 1080 || bw != 6000 {
		t.Fatalf("expected 1080p/6000kbps top variant, got %d/%d", got, bw)
	}
	if got, _ := vipParseHLSVariants([]byte("#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=12000000,NAME=\"4K\"\na.m3u8\n#EXT-X-STREAM-INF:BANDWIDTH=3000000,RESOLUTION=1280x720\nb.m3u8\n")); got != 2160 {
		t.Fatalf("expected NAME 4K variant height 2160, got %d", got)
	}
	if got, _ := vipParseHLSVariants([]byte("#EXTM3U\n#EXT-X-VERSION:3\n#EXTINF:10,\nseg1.ts\n")); got != 0 {
		t.Fatalf("expected no variant height on media playlist, got %d", got)
	}
	if label := vipQualityLabel(2160); label != "4K" {
		t.Fatalf("2160 label=%q", label)
	}
	if label := vipQualityLabel(1080); label != "1080P" {
		t.Fatalf("1080 label=%q", label)
	}
	if label := vipQualityLabel(720); label != "720P" {
		t.Fatalf("720 label=%q", label)
	}
	if vipQualityBonus(2160) <= vipQualityBonus(1080) || vipQualityBonus(1080) <= vipQualityBonus(720) || vipQualityBonus(0) != 0 {
		t.Fatal("quality bonus must increase with height and be zero when unknown")
	}

	// MP4 tkhd v0: width/height at typeIndex+80/+84 as 16.16 fixed point.
	v0 := make([]byte, 96)
	copy(v0[4:8], "tkhd")
	v0[8] = 0
	binary.BigEndian.PutUint32(v0[84:88], 1920<<16)
	binary.BigEndian.PutUint32(v0[88:92], 1080<<16)
	if got := vipParseMP4Height(v0); got != 1080 {
		t.Fatalf("expected mp4 v0 height 1080, got %d", got)
	}
	// MP4 tkhd v1: width/height at typeIndex+92/+96.
	v1 := make([]byte, 112)
	copy(v1[4:8], "tkhd")
	v1[8] = 1
	binary.BigEndian.PutUint32(v1[96:100], 3840<<16)
	binary.BigEndian.PutUint32(v1[100:104], 2160<<16)
	if got := vipParseMP4Height(v1); got != 2160 {
		t.Fatalf("expected mp4 v1 height 2160, got %d", got)
	}
	if got := vipParseMP4Height([]byte("not a media header at all")); got != 0 {
		t.Fatalf("expected 0 for unknown data, got %d", got)
	}
	h, label, bw := vipStreamQuality("https://cdn.example.com/master.m3u8", []byte("#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=4800000,RESOLUTION=1920x1080\na.m3u8\n"))
	if h != 1080 || label != "1080P" || bw != 4800 {
		t.Fatalf("unexpected stream quality %d/%s/%d", h, label, bw)
	}
}

func TestVipComparePrefersHigherQualityThenSpeed(t *testing.T) {
	var base string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/line720":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<html><body><script>var main = "` + base + `/media/720.m3u8";</script></body></html>`))
		case "/line1080slow":
			time.Sleep(150 * time.Millisecond)
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<html><body><script>var main = "` + base + `/media/1080.m3u8";</script></body></html>`))
		case "/line1080fast":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<html><body><script>var main = "` + base + `/media/1080fast.m3u8";</script></body></html>`))
		case "/media/720.m3u8":
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			_, _ = w.Write([]byte("#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=2500000,RESOLUTION=1280x720\nlow.m3u8\n"))
		case "/media/1080.m3u8":
			time.Sleep(80 * time.Millisecond)
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			_, _ = w.Write([]byte("#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=6000000,RESOLUTION=1920x1080\nhigh.m3u8\n"))
		case "/media/1080fast.m3u8":
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			_, _ = w.Write([]byte("#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=5000000,RESOLUTION=1920x1080\nhigh.m3u8\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	base = srv.URL
	t.Cleanup(srv.Close)
	a := newVipTestApp(t, srv)
	platforms := []VipPlatform{{Name: "腾讯视频", URL: "https://v.qq.com/", Category: "video", CanVip: 1}}
	target := "https://v.qq.com/x/page/abc123.html"
	body, _ := json.Marshal(map[string]any{"url": target, "title": "测试剧"})

	// 720p fast vs 1080p slow: quality wins over pure speed.
	vipSaveConfig(t, a, platforms, []VipLine{
		{Name: "720P快速", URL: base + "/line720?url="},
		{Name: "1080P较慢", URL: base + "/line1080slow?url="},
	})
	code, out := vipCall(t, a.handleVipCompare, http.MethodPost, "/api/vip/compare", string(body))
	if code != 200 || out["ok"] != true {
		t.Fatalf("compare status=%d out=%v", code, out)
	}
	if out["bestLineIndex"] != float64(1) {
		t.Fatalf("expected 1080p line to win over faster 720p line, best=%v results=%v", out["bestLineIndex"], out["results"])
	}
	results, _ := out["results"].([]any)
	first, _ := results[0].(map[string]any)
	if first["lineIndex"] != float64(1) || first["qualityHeight"] != float64(1080) || first["qualityLabel"] != "1080P" || first["bandwidthKbps"] != float64(6000) {
		t.Fatalf("unexpected quality result for 1080p line: %v", first)
	}
	second, _ := results[1].(map[string]any)
	if second["lineIndex"] != float64(0) || second["qualityHeight"] != float64(720) || second["qualityLabel"] != "720P" || second["bandwidthKbps"] != float64(2500) {
		t.Fatalf("unexpected quality result for 720p line: %v", second)
	}
	if first["score"].(float64) <= second["score"].(float64) {
		t.Fatalf("expected higher score for 1080p line: %v vs %v", first["score"], second["score"])
	}
	playURL, _ := first["playUrl"].(string)
	if playURL == "" {
		t.Fatalf("expected playable gateway URL for winning stream: %v", first)
	}

	// Same quality: fastest wins.
	vipSaveConfig(t, a, platforms, []VipLine{
		{Name: "1080P慢", URL: base + "/line1080slow?url="},
		{Name: "1080P快", URL: base + "/line1080fast?url="},
	})
	code, out = vipCall(t, a.handleVipCompare, http.MethodPost, "/api/vip/compare", string(body))
	if code != 200 || out["bestLineIndex"] != float64(1) {
		t.Fatalf("expected faster 1080p line to win, best=%v results=%v", out["bestLineIndex"], out["results"])
	}
	results, _ = out["results"].([]any)
	first, _ = results[0].(map[string]any)
	second, _ = results[1].(map[string]any)
	if first["lineIndex"] != float64(1) || second["lineIndex"] != float64(0) {
		t.Fatalf("expected fast line first, got %v", results)
	}
	if first["qualityHeight"] != float64(1080) || second["qualityHeight"] != float64(1080) {
		t.Fatalf("expected both lines quality 1080, got %v / %v", first["qualityHeight"], second["qualityHeight"])
	}
	if first["ms"].(float64) >= second["ms"].(float64) {
		t.Fatalf("expected fast line to have lower ms: %v vs %v", first["ms"], second["ms"])
	}
}
