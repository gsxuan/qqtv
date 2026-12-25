package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func newVipTestApp(t *testing.T, srv *httptest.Server) *App {
	t.Helper()
	a := newSecurityTestApp(t)
	a.root = t.TempDir()
	a.gw = NewGateway(a)
	a.vipSvc = &vipService{app: a, client: srv.Client()}
	return a
}

func vipCall(t *testing.T, h http.HandlerFunc, method, path, body string) (int, map[string]any) {
	t.Helper()
	w := httptest.NewRecorder()
	h(w, httptest.NewRequest(method, path, strings.NewReader(body)))
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

func vipSaveConfig(t *testing.T, a *App, platforms []VipPlatform, lines []VipLine) {
	t.Helper()
	raw, _ := json.Marshal(map[string]any{"platforms": platforms, "lines": lines})
	code, out := vipCall(t, a.handleVipConfigSave, http.MethodPost, "/api/vip/config", string(raw))
	if code != 200 || out["ok"] != true {
		t.Fatalf("save vip config status=%d out=%v", code, out)
	}
}

func TestVipDefaultConfigFromVipVideo(t *testing.T) {
	a := newSecurityTestApp(t)
	a.gw = NewGateway(a)
	code, out := vipCall(t, a.handleVipConfigGet, http.MethodGet, "/api/vip/config", "")
	if code != 200 || out["ok"] != true {
		t.Fatalf("config status=%d out=%v", code, out)
	}
	cfg, _ := out["config"].(map[string]any)
	if cfg == nil || cfg["custom"] != false {
		t.Fatalf("expected default config, got %v", out["config"])
	}
	cats, _ := cfg["categories"].([]any)
	if len(cats) < 8 {
		t.Fatalf("expected VipVideo categories, got %d", len(cats))
	}
	platforms, _ := cfg["platforms"].([]any)
	if len(platforms) < 30 {
		t.Fatalf("expected VipVideo platform defaults, got %d", len(platforms))
	}
	lines, _ := cfg["lines"].([]any)
	if len(lines) != 3 {
		t.Fatalf("expected 3 curated default parse lines, got %d", len(lines))
	}
	foundVipPlatform := false
	for _, item := range platforms {
		p, _ := item.(map[string]any)
		if p["name"] == "腾讯视频" && p["canvip"] == float64(1) && strings.HasPrefix(p["url"].(string), "https://") {
			foundVipPlatform = true
		}
	}
	if !foundVipPlatform {
		t.Fatal("expected 腾讯视频 VIP platform in defaults")
	}
	// Default list must not contain the original-address entry or dead/duplicate lines.
	names := map[string]bool{}
	for _, item := range lines {
		l, _ := item.(map[string]any)
		name, _ := l["name"].(string)
		rawURL, _ := l["url"].(string)
		if strings.TrimSpace(rawURL) == "" {
			t.Fatalf("default line %q must not be an empty/original-address line", name)
		}
		if strings.HasPrefix(name, "原地址") || strings.Contains(name, "789解析") || name == "JX" || strings.Contains(name, "七哥") {
			t.Fatalf("default line %q should have been removed", name)
		}
		if names[name] {
			t.Fatalf("duplicate default line %q", name)
		}
		names[name] = true
	}
	for _, want := range []string{"纯净1", "臻享解析", "TXNP解析"} {
		if !names[want] {
			t.Fatalf("expected working default line %q, got %v", want, names)
		}
	}
	// Feature switch is registered and gates /api/vip.
	if _, ok := featureIndex["vip"]; !ok || !featureIndex["vip"].Default {
		t.Fatal("vip feature definition missing or disabled by default")
	}
	if _, err := a.db.UpdateFeatures(map[string]bool{"vip": false}); err != nil {
		t.Fatal(err)
	}
	gated := a.featureMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, map[string]any{"ok": true}) }))
	w := httptest.NewRecorder()
	gated.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/vip/config", nil))
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), `"featureDisabled":"vip"`) {
		t.Fatalf("expected feature gate 403, got %d %s", w.Code, w.Body.String())
	}
}

func TestVipConfigSaveValidatesAndResetRestoresDefaults(t *testing.T) {
	a := newSecurityTestApp(t)
	a.gw = NewGateway(a)
	validPlatform := []VipPlatform{{Name: "腾讯视频", URL: "https://v.qq.com/", Category: "video", CanVip: 1}}
	validLine := []VipLine{{Name: "测试线路", URL: "https://jx.example.com/?url="}}

	cases := []struct {
		name      string
		platforms []VipPlatform
		lines     []VipLine
	}{
		{"no platforms", nil, validLine},
		{"no lines", validPlatform, nil},
		{"bad platform url", []VipPlatform{{Name: "坏站", URL: "javascript:alert(1)", Category: "video"}}, validLine},
		{"bad platform category", []VipPlatform{{Name: "坏站", URL: "https://a.example.com/", Category: "unknown"}}, validLine},
		{"bad line url", validPlatform, []VipLine{{Name: "坏线路", URL: "ftp://example.com/?url="}}},
		{"whitespace line url", validPlatform, []VipLine{{Name: "坏线路", URL: "https://a.example.com/?url= x"}}},
		{"empty line name", validPlatform, []VipLine{{Name: " ", URL: "https://a.example.com/?url="}}},
	}
	for _, tc := range cases {
		raw, _ := json.Marshal(map[string]any{"platforms": tc.platforms, "lines": tc.lines})
		code, out := vipCall(t, a.handleVipConfigSave, http.MethodPost, "/api/vip/config", string(raw))
		if code != 400 || out["error"] == nil {
			t.Fatalf("%s: expected 400, got %d %v", tc.name, code, out)
		}
	}

	vipSaveConfig(t, a, []VipPlatform{{Name: "  自定义站  ", URL: " https://www.iqiyi.com/ ", Category: "video", CanVip: 1}},
		[]VipLine{{Name: " 线路A ", URL: " https://jx.example.com/?url= "}, {Name: "原地址", URL: ""}})
	code, out := vipCall(t, a.handleVipConfigGet, http.MethodGet, "/api/vip/config", "")
	cfg, _ := out["config"].(map[string]any)
	if code != 200 || cfg["custom"] != true {
		t.Fatalf("expected custom config, got %d %v", code, out)
	}
	platforms, _ := cfg["platforms"].([]any)
	if len(platforms) != 1 {
		t.Fatalf("expected 1 custom platform, got %d", len(platforms))
	}
	p0, _ := platforms[0].(map[string]any)
	if p0["name"] != "自定义站" || p0["url"] != "https://www.iqiyi.com/" {
		t.Fatalf("expected trimmed platform, got %v", p0)
	}
	lines, _ := cfg["lines"].([]any)
	if len(lines) != 2 {
		t.Fatalf("expected 2 custom lines, got %d", len(lines))
	}
	l0, _ := lines[0].(map[string]any)
	if l0["name"] != "线路A" || l0["url"] != "https://jx.example.com/?url=" {
		t.Fatalf("expected trimmed line, got %v", l0)
	}

	code, out = vipCall(t, a.handleVipConfigReset, http.MethodPost, "/api/vip/config/reset", "")
	cfg, _ = out["config"].(map[string]any)
	if code != 200 || cfg["custom"] != false {
		t.Fatalf("expected reset to defaults, got %d %v", code, out)
	}
	restored, _ := cfg["lines"].([]any)
	if len(restored) != len(vipDefaults.List) {
		t.Fatalf("expected %d default lines, got %d", len(vipDefaults.List), len(restored))
	}
	if code, _ := vipCall(t, a.handleVipConfigReset, http.MethodGet, "/api/vip/config/reset", ""); code != 405 {
		t.Fatalf("expected 405 for GET reset, got %d", code)
	}
}

func TestVipComposeParseURLMatchesVipVideoTemplates(t *testing.T) {
	cases := []struct {
		line, target, want string
	}{
		{"https://jx.example.com/index.php?url=", "https://v.qq.com/x/1.html", "https://jx.example.com/index.php?url=https://v.qq.com/x/1.html"},
		{"https://z1.m1907.top/?jx=", "https://v.qq.com/x/1.html", "https://z1.m1907.top/?jx=https://v.qq.com/x/1.html"},
		{"https://jx.example.com/player?token=1", "https://v.qq.com/x/1.html", "https://jx.example.com/player?token=1&url=https://v.qq.com/x/1.html"},
		{"https://jx.example.com/api", "https://v.qq.com/x/1.html", "https://jx.example.com/api?url=https://v.qq.com/x/1.html"},
		{"", "https://v.qq.com/x/1.html", "https://v.qq.com/x/1.html"},
	}
	for _, tc := range cases {
		if got := composeVipParseURL(tc.line, tc.target); got != tc.want {
			t.Fatalf("compose(%q, %q) = %q, want %q", tc.line, tc.target, got, tc.want)
		}
	}
}

func TestVipResolveExtractsMediaAndCreatesTransientSession(t *testing.T) {
	var parseHits atomic.Int32
	var gotTarget string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/parse":
			parseHits.Add(1)
			gotTarget = r.URL.Query().Get("url")
			if r.Header.Get("Referer") != "https://v.qq.com" {
				t.Errorf("expected target referer on parse fetch, got %q", r.Header.Get("Referer"))
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			// JSON 转义的斜杠 + 广告 mp4 干扰项，应优先取 m3u8。
			_, _ = w.Write([]byte(`<html><body><script>var ad = "https:\/\/cdn.example.com\/ad\/banner.mp4"; var main = "https:\/\/cdn.example.com\/live\/index.m3u8?sign=abc\u0026t=1";</script></body></html>`))
		case "/frame":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<html><body><iframe src="/player2?id=1"></iframe></body></html>`))
		case "/player2":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"code":200,"url":"https:\/\/cdn.example.com\/vod\/movie.mp4?token=1\u0026x=2"}`))
		case "/direct-media":
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			_, _ = w.Write([]byte(`#EXTM3U`))
		case "/no-media":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<html><body>没有播放地址</body></html>`))
		case "/broken":
			http.Error(w, "upstream error", http.StatusBadGateway)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	a := newVipTestApp(t, srv)
	vipSaveConfig(t, a,
		[]VipPlatform{{Name: "站", URL: "https://v.qq.com/", Category: "video", CanVip: 1}},
		[]VipLine{
			{Name: "测试解析", URL: srv.URL + "/parse?url="},
			{Name: "原地址", URL: ""},
			{Name: "内嵌框架", URL: srv.URL + "/frame?url="},
			{Name: "直链返回", URL: srv.URL + "/direct-media?url="},
			{Name: "无结果", URL: srv.URL + "/no-media?url="},
			{Name: "报错", URL: srv.URL + "/broken?url="},
		})

	target := "https://v.qq.com/x/cover/abc.html"
	body, _ := json.Marshal(map[string]any{"url": target, "lineIndex": 0})
	code, out := vipCall(t, a.handleVipResolve, http.MethodPost, "/api/vip/resolve", string(body))
	if code != 200 || out["ok"] != true || out["kind"] != "hls" {
		t.Fatalf("resolve status=%d out=%v", code, out)
	}
	if parseHits.Load() != 1 || gotTarget != target {
		t.Fatalf("expected parse line to receive raw target, hits=%d query=%q", parseHits.Load(), gotTarget)
	}
	wantParse := srv.URL + "/parse?url=" + target
	if out["parseUrl"] != wantParse {
		t.Fatalf("parseUrl=%v want %s", out["parseUrl"], wantParse)
	}
	line, _ := out["line"].(map[string]any)
	if line["name"] != "测试解析" || line["index"] != float64(0) {
		t.Fatalf("unexpected line info: %v", out["line"])
	}
	playURL, _ := out["playUrl"].(string)
	if !strings.HasPrefix(playURL, "/g/") || !strings.HasSuffix(playURL, "/start") {
		t.Fatalf("unexpected playUrl: %q", playURL)
	}
	token := strings.Split(strings.TrimPrefix(playURL, "/g/"), "/")[0]
	sess := a.gw.getSession(token)
	if sess == nil || sess.URL != "https://cdn.example.com/live/index.m3u8?sign=abc&t=1" {
		t.Fatalf("unexpected transient session: %+v", sess)
	}
	if sess.Kind != "hls" || !sess.Transient || sess.Headers["Referer"] != "https://v.qq.com" || sess.Headers["User-Agent"] != vipUserAgent {
		t.Fatalf("unexpected session fields: %+v", sess)
	}

	// iframe -> JSON mp4 extraction (and relative iframe resolution).
	body, _ = json.Marshal(map[string]any{"url": "https://www.iqiyi.com/v_abc.html", "lineIndex": 2})
	code, out = vipCall(t, a.handleVipResolve, http.MethodPost, "/api/vip/resolve", string(body))
	if code != 200 || out["ok"] != true || out["kind"] != "mp4" {
		t.Fatalf("iframe resolve status=%d out=%v", code, out)
	}
	if out["parseUrl"] != srv.URL+"/frame?url=https://www.iqiyi.com/v_abc.html" {
		t.Fatalf("unexpected iframe parseUrl %v", out["parseUrl"])
	}
	token2 := strings.Split(strings.TrimPrefix(out["playUrl"].(string), "/g/"), "/")[0]
	if sess := a.gw.getSession(token2); sess == nil || sess.URL != "https://cdn.example.com/vod/movie.mp4?token=1&x=2" || sess.Kind != "mp4" {
		t.Fatalf("unexpected mp4 session: %+v", sess)
	}

	// Parse endpoint responding directly with a media content-type/redirect target.
	body, _ = json.Marshal(map[string]any{"url": "https://www.mgtv.com/b/1.html", "lineIndex": 3})
	code, out = vipCall(t, a.handleVipResolve, http.MethodPost, "/api/vip/resolve", string(body))
	if code != 200 || out["ok"] != true || out["kind"] != "hls" {
		t.Fatalf("direct media resolve status=%d out=%v", code, out)
	}
	token3 := strings.Split(strings.TrimPrefix(out["playUrl"].(string), "/g/"), "/")[0]
	if sess := a.gw.getSession(token3); sess == nil || sess.URL != srv.URL+"/direct-media?url=https://www.mgtv.com/b/1.html" {
		t.Fatalf("unexpected direct media session: %+v", sess)
	}

	// Original-address line with a direct m3u8 target skips parsing.
	body, _ = json.Marshal(map[string]any{"url": "https://cdn.example.com/direct/index.m3u8", "lineIndex": 1})
	code, out = vipCall(t, a.handleVipResolve, http.MethodPost, "/api/vip/resolve", string(body))
	if code != 200 || out["ok"] != true || out["kind"] != "hls" || out["parseUrl"] != "https://cdn.example.com/direct/index.m3u8" {
		t.Fatalf("direct original resolve status=%d out=%v", code, out)
	}

	// No media found: 502 with parseUrl for opening the parser page manually.
	body, _ = json.Marshal(map[string]any{"url": target, "lineIndex": 4})
	code, out = vipCall(t, a.handleVipResolve, http.MethodPost, "/api/vip/resolve", string(body))
	if code != 502 || out["ok"] == true || !strings.Contains(out["error"].(string), "未在解析结果中找到") {
		t.Fatalf("expected no-media 502, got %d %v", code, out)
	}
	if out["parseUrl"] != srv.URL+"/no-media?url="+target {
		t.Fatalf("expected parseUrl on failure, got %v", out["parseUrl"])
	}

	// Parser HTTP failure: 502 with error detail.
	body, _ = json.Marshal(map[string]any{"url": target, "lineIndex": 5})
	code, out = vipCall(t, a.handleVipResolve, http.MethodPost, "/api/vip/resolve", string(body))
	if code != 502 || !strings.Contains(out["error"].(string), "HTTP 502") {
		t.Fatalf("expected parser failure 502, got %d %v", code, out)
	}

	// Request validation.
	for _, bad := range []string{
		`{"url":"ftp://v.qq.com/x","lineIndex":0}`,
		`{"url":"javascript:alert(1)","lineIndex":0}`,
		`{"url":"https://v.qq.com/x","lineIndex":99}`,
		`{"url":"https://v.qq.com/x","lineIndex":-1}`,
		`{"url":"https://v.qq.com/x y","lineIndex":0}`,
		`not-json`,
	} {
		code, out = vipCall(t, a.handleVipResolve, http.MethodPost, "/api/vip/resolve", bad)
		if code != 400 || out["error"] == nil {
			t.Fatalf("expected 400 for %s, got %d %v", bad, code, out)
		}
	}
	if code, _ := vipCall(t, a.handleVipResolve, http.MethodGet, "/api/vip/resolve", ""); code != 405 {
		t.Fatalf("expected 405 for GET resolve, got %d", code)
	}
}

func TestVipResolveRedirectAndParseURLFromConfigSwap(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/redirect":
			http.Redirect(w, r, "/final.m3u8?k=1", http.StatusFound)
		case "/final.m3u8":
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			_, _ = w.Write([]byte("#EXTM3U"))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	a := newVipTestApp(t, srv)
	vipSaveConfig(t, a,
		[]VipPlatform{{Name: "站", URL: "https://www.youku.com/", Category: "video", CanVip: 1}},
		[]VipLine{{Name: "重定向线路", URL: srv.URL + "/redirect?url="}})
	body, _ := json.Marshal(map[string]any{"url": "https://v.youku.com/v_show/id_1.html", "lineIndex": 0})
	code, out := vipCall(t, a.handleVipResolve, http.MethodPost, "/api/vip/resolve", string(body))
	if code != 200 || out["ok"] != true || out["kind"] != "hls" {
		t.Fatalf("redirect resolve status=%d out=%v", code, out)
	}
	token := strings.Split(strings.TrimPrefix(out["playUrl"].(string), "/g/"), "/")[0]
	if sess := a.gw.getSession(token); sess == nil || sess.URL != srv.URL+"/final.m3u8?k=1" {
		t.Fatalf("expected final redirect media url, got %+v", sess)
	}
}
