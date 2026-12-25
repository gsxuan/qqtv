package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func newVipSearchTestApp(t *testing.T, srv *httptest.Server) *App {
	t.Helper()
	a := newSecurityTestApp(t)
	a.root = t.TempDir()
	a.gw = NewGateway(a)
	a.vipSvc = &vipService{
		app: a, client: srv.Client(),
		searchEndpoints: map[string]string{
			"tencent": srv.URL + "/tencent",
			"iqiyi":   srv.URL + "/iqiyi",
			"youku":   srv.URL + "/youku",
		},
	}
	return a
}

func vipSearchServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		switch r.URL.Path {
		case "/tencent":
			if r.URL.Query().Get("query") != "三体" {
				t.Errorf("unexpected tencent query %q", r.URL.RawQuery)
			}
			_, _ = w.Write([]byte(`{"data":{"normalList":{"itemList":[
				{"videoInfo":{"typeName":"电视剧","title":"<em>三体</em>","year":"2023","imgUrl":"http://puui.qpic.cn/a.jpg","videoDoc":{"cid":"mzc001abc","dataKey":"","url":""},"playSites":[]}},
				{"videoInfo":{"typeName":"电视剧","title":"三体外链","year":"0","imgUrl":"https://x.test/b.jpg","videoDoc":{},"playSites":[{"episodeInfoList":[{"url":"https://v.qq.com/search_redirect.html?cid=abc&url=https%3A%2F%2Fwww.iqiyi.com%2Fa_1.html"}]}]}},
				{"videoInfo":{"typeName":"游戏","title":"三体游戏","videoDoc":{"cid":"mzc999"}}},
				{"videoInfo":{"typeName":"电影","title":"三体单集","year":"0","imgUrl":"https://x.test/c.jpg","videoDoc":{"cid":"","dataKey":"query=x&vid=abcdefgh"}}}
			]}}}`))
		case "/iqiyi":
			if r.URL.Query().Get("key") != "三体" {
				t.Errorf("unexpected iqiyi key %q", r.URL.RawQuery)
			}
			_, _ = w.Write([]byte(`{"data":{"docinfos":[
				{"albumDocInfo":{"albumTitle":"狂飙","siteId":"iqiyi","albumLink":"http://www.iqiyi.com/a_1fkgtbddd2x.html","albumImg":"http://pic.test/a.jpg","channel":"电视剧,2","releaseDate":"20230115","itemTotalNumber":39,"douban_score":8.5}},
				{"albumDocInfo":{"albumTitle":"外站剧","siteId":"qq","albumLink":"http://so.iqiyi.com/links/abc","channel":"电视剧,2"}},
				{"albumDocInfo":{"albumTitle":"教育片","siteId":"iqiyi","albumLink":"https://www.iqiyi.com/a_edu.html","channel":"教育,12"}},
				{"albumDocInfo":{"albumTitle":"爱奇艺自有剧","siteId":"iqiyi","albumLink":"https://www.iqiyi.com/a_own.html","albumImg":"http://pic.test/own.jpg","channel":"电视剧,2","releaseDate":"2024-01-02","itemTotalNumber":24}}
			]}}`))
		case "/youku":
			if r.URL.Query().Get("keyword") != "三体" {
				t.Errorf("unexpected youku keyword %q", r.URL.RawQuery)
			}
			_, _ = w.Write([]byte(`{"pageComponentList":[
				{"commonData":{"titleDTO":{"displayName":"甄嬛传"},"feature":"2011 · 电视剧 · 中国 · 共76集","posterDTO":{"vThumbUrl":"http://r1.ykimg.com/p.jpg"},"leftButtonDTO":{"action":{"value":"https://v.youku.com/v_show/id_XNTk.html"}}}},
				{"commonData":{"titleDTO":{"displayName":"外站剧"},"feature":"2020 · 电影 · 中国","leftButtonDTO":{"action":{"value":"https://www.iqiyi.com/v_1.html"}}}},
				{"commonData":{"titleDTO":{"displayName":"无关文化"},"feature":"2023 · 文化 · 中国 · 8集全","leftButtonDTO":{"action":{"value":"https://v.youku.com/v_show/id_Y.html"}}}}
			]}`))
		case "/fail":
			http.Error(w, "upstream down", http.StatusInternalServerError)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestVipSearchAggregatesPlatformsAndFiltersNoise(t *testing.T) {
	srv := vipSearchServer(t)
	a := newVipSearchTestApp(t, srv)
	code, out := vipCall(t, a.handleVipSearch, http.MethodGet, "/api/vip/search?q="+url.QueryEscape("三体")+"&platform=all", "")
	if code != 200 || out["ok"] != true {
		t.Fatalf("search status=%d out=%v", code, out)
	}
	results, _ := out["results"].([]any)
	if len(results) != 6 {
		t.Fatalf("expected 6 aggregated results (3 tencent + 2 iqiyi + 1 youku filtered), got %d: %v", len(results), results)
	}
	first, _ := results[0].(map[string]any)
	if first["title"] != "三体" || first["url"] != "https://v.qq.com/x/cover/mzc001abc.html" || first["platform"] != "tencent" || first["year"] != "2023" {
		t.Fatalf("unexpected tencent cover result: %v", first)
	}
	if first["poster"] != "https://puui.qpic.cn/a.jpg" {
		t.Fatalf("expected https poster upgrade, got %v", first["poster"])
	}
	second, _ := results[1].(map[string]any)
	if second["url"] != "https://www.iqiyi.com/a_1.html" || second["platform"] != "iqiyi" || second["platformName"] != "爱奇艺" {
		t.Fatalf("expected unwrapped redirect platform, got %v", second)
	}
	third, _ := results[2].(map[string]any)
	if third["url"] != "https://v.qq.com/x/page/abcdefgh.html" || third["title"] != "三体单集" {
		t.Fatalf("unexpected vid fallback result: %v", third)
	}
	foundIQiyi := false
	for _, rv := range results {
		r, _ := rv.(map[string]any)
		if r["title"] == "狂飙" {
			foundIQiyi = true
			if r["url"] != "https://www.iqiyi.com/a_1fkgtbddd2x.html" || r["year"] != "2023" || r["episodes"] != float64(39) || r["type"] != "电视剧" {
				t.Fatalf("unexpected iqiyi result: %v", r)
			}
		}
		if r["title"] == "教育片" || r["title"] == "外站剧" || r["title"] == "无关文化" || r["title"] == "三体游戏" {
			t.Fatalf("filtered item leaked into results: %v", r)
		}
	}
	if !foundIQiyi {
		t.Fatal("expected iqiyi 狂飙 result")
	}
	foundYouku := false
	for _, rv := range results {
		r, _ := rv.(map[string]any)
		if r["title"] == "甄嬛传" {
			foundYouku = true
			if r["url"] != "https://v.youku.com/v_show/id_XNTk.html" || r["year"] != "2011" || r["episodes"] != float64(76) || r["platform"] != "youku" {
				t.Fatalf("unexpected youku result: %v", r)
			}
		}
	}
	if !foundYouku {
		t.Fatal("expected youku 甄嬛传 result")
	}

	// Platform filter only queries that platform.
	code, out = vipCall(t, a.handleVipSearch, http.MethodGet, "/api/vip/search?q="+url.QueryEscape("三体")+"&platform=youku", "")
	if code != 200 {
		t.Fatalf("youku search status=%d out=%v", code, out)
	}
	onlyYouku, _ := out["results"].([]any)
	if len(onlyYouku) != 1 {
		t.Fatalf("expected 1 youku result, got %d", len(onlyYouku))
	}

	// Partial platform failure returns remaining results plus per-platform errors.
	a.vipSvc.searchEndpoints["iqiyi"] = srv.URL + "/fail"
	code, out = vipCall(t, a.handleVipSearch, http.MethodGet, "/api/vip/search?q="+url.QueryEscape("三体")+"&platform=all", "")
	if code != 200 {
		t.Fatalf("partial search status=%d out=%v", code, out)
	}
	errs, _ := out["errors"].(map[string]any)
	if errs == nil || !strings.Contains(errs["iqiyi"].(string), "HTTP 500") {
		t.Fatalf("expected iqiyi error reported, got %v", out["errors"])
	}
	partial, _ := out["results"].([]any)
	if len(partial) != 4 {
		t.Fatalf("expected tencent+youku results during partial failure, got %d", len(partial))
	}

	// Request validation.
	for _, path := range []string{
		"/api/vip/search?q=&platform=all",
		"/api/vip/search?q=" + url.QueryEscape(strings.Repeat("长", 41)) + "&platform=all",
		"/api/vip/search?q=" + url.QueryEscape("三体") + "&platform=mango",
	} {
		if code, _ := vipCall(t, a.handleVipSearch, http.MethodGet, path, ""); code != 400 {
			t.Fatalf("expected 400 for %s, got %d", path, code)
		}
	}
	if code, _ := vipCall(t, a.handleVipSearch, http.MethodPost, "/api/vip/search?q=x", ""); code != 405 {
		t.Fatalf("expected 405 for POST search, got %d", code)
	}
}

func newVipCompareTestApp(t *testing.T) (*App, *httptest.Server, string) {
	t.Helper()
	var base string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/fast":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<html><body><script>var main = "` + base + `/media/fast.m3u8?sign=1";</script></body></html>`))
		case "/embed":
			time.Sleep(80 * time.Millisecond)
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<!doctype html><html><head><title>内嵌播放器</title></head><body><div id="player"></div><script src="/player.js"></script>` + strings.Repeat(" ", 300) + `</body></html>`))
		case "/dead":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<!doctype html><html><head><title>江湖路远</title></head><body>江湖路远，后会无期</body></html>`))
		case "/error":
			http.Error(w, "upstream error", http.StatusInternalServerError)
		case "/media/fast.m3u8":
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			_, _ = w.Write([]byte("#EXTM3U\n#EXT-X-VERSION:3\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	base = srv.URL
	t.Cleanup(srv.Close)
	a := newVipTestApp(t, srv)
	return a, srv, base
}

func TestVipCompareRanksSpeedAndCreatesStreamOrEmbed(t *testing.T) {
	a, _, base := newVipCompareTestApp(t)
	vipSaveConfig(t, a,
		[]VipPlatform{{Name: "腾讯视频", URL: "https://v.qq.com/", Category: "video", CanVip: 1}},
		[]VipLine{
			{Name: "直连线路", URL: base + "/fast?url="},
			{Name: "内嵌线路", URL: base + "/embed?url="},
			{Name: "失效线路", URL: base + "/dead?url="},
			{Name: "报错线路", URL: base + "/error?url="},
			{Name: "原地址", URL: ""},
		})
	target := "https://v.qq.com/x/page/abc123.html"
	body, _ := json.Marshal(map[string]any{"url": target, "title": "测试剧"})
	code, out := vipCall(t, a.handleVipCompare, http.MethodPost, "/api/vip/compare", string(body))
	if code != 200 || out["ok"] != true {
		t.Fatalf("compare status=%d out=%v", code, out)
	}
	if out["bestLineIndex"] != float64(0) {
		t.Fatalf("expected bestLineIndex 0 (stream line), got %v", out["bestLineIndex"])
	}
	if out["title"] != "测试剧" || out["targetUrl"] != target {
		t.Fatalf("unexpected compare meta: %v", out)
	}
	results, _ := out["results"].([]any)
	if len(results) != 5 {
		t.Fatalf("expected 5 line results, got %d", len(results))
	}
	byLine := map[int]map[string]any{}
	for i, rv := range results {
		r, _ := rv.(map[string]any)
		byLine[int(r["lineIndex"].(float64))] = r
		if i == 0 && r["ok"] != true {
			t.Fatalf("expected working result first, got %v", r)
		}
	}
	fast := byLine[0]
	if fast["ok"] != true || fast["mode"] != "stream" || fast["kind"] != "hls" {
		t.Fatalf("unexpected fast line result: %v", fast)
	}
	playURL, _ := fast["playUrl"].(string)
	if !strings.HasPrefix(playURL, "/g/") || !strings.HasSuffix(playURL, "/start") {
		t.Fatalf("unexpected stream playUrl: %v", fast["playUrl"])
	}
	token := strings.Split(strings.TrimPrefix(playURL, "/g/"), "/")[0]
	sess := a.gw.getSession(token)
	if sess == nil || sess.URL != base+"/media/fast.m3u8?sign=1" || sess.Kind != "hls" || sess.Headers["Referer"] != "https://v.qq.com" {
		t.Fatalf("unexpected transient session: %+v", sess)
	}
	if fast["score"].(float64) < 1000 {
		t.Fatalf("expected stream line score >= 1000, got %v", fast["score"])
	}
	if fast["ttfbMs"].(float64) <= 0 || fast["ms"].(float64) <= 0 {
		t.Fatalf("expected measured latency on stream line: %v", fast)
	}
	embed := byLine[1]
	if embed["ok"] != true || embed["mode"] != "embed" || embed["playUrl"] != nil {
		t.Fatalf("unexpected embed line result: %v", embed)
	}
	if embed["parseUrl"] != base+"/embed?url="+target {
		t.Fatalf("unexpected embed parseUrl: %v", embed["parseUrl"])
	}
	if embed["score"].(float64) >= 1000 || embed["score"].(float64) <= 0 {
		t.Fatalf("expected embed score in (0,1000), got %v", embed["score"])
	}
	if byLine[2]["ok"] != false || !strings.Contains(byLine[2]["error"].(string), "不可用") {
		t.Fatalf("expected dead line failure, got %v", byLine[2])
	}
	if byLine[3]["ok"] != false || !strings.Contains(byLine[3]["error"].(string), "HTTP 500") {
		t.Fatalf("expected error line failure, got %v", byLine[3])
	}
	if byLine[4]["ok"] != false || !strings.Contains(byLine[4]["error"].(string), "原地址") {
		t.Fatalf("expected original-address line skipped, got %v", byLine[4])
	}

	// Only embed lines configured: best line is the fastest usable embed page.
	vipSaveConfig(t, a,
		[]VipPlatform{{Name: "腾讯视频", URL: "https://v.qq.com/", Category: "video", CanVip: 1}},
		[]VipLine{{Name: "失效线路", URL: base + "/dead?url="}, {Name: "内嵌线路", URL: base + "/embed?url="}})
	code, out = vipCall(t, a.handleVipCompare, http.MethodPost, "/api/vip/compare", string(body))
	if code != 200 || out["bestLineIndex"] != float64(1) {
		t.Fatalf("expected embed fallback bestLineIndex 1, got %d %v", code, out)
	}
	mixed, _ := out["results"].([]any)
	firstMixed, _ := mixed[0].(map[string]any)
	if firstMixed["mode"] != "embed" || firstMixed["lineIndex"] != float64(1) {
		t.Fatalf("expected embed result first, got %v", firstMixed)
	}

	// Request validation.
	for _, bad := range []string{
		`{"url":"ftp://v.qq.com/x"}`,
		`{"url":"https://v.qq.com/x y"}`,
		`{"url":"javascript:alert(1)"}`,
		`not-json`,
	} {
		if code, _ := vipCall(t, a.handleVipCompare, http.MethodPost, "/api/vip/compare", bad); code != 400 {
			t.Fatalf("expected 400 for %s, got %d", bad, code)
		}
	}
	if code, _ := vipCall(t, a.handleVipCompare, http.MethodGet, "/api/vip/compare", ""); code != 405 {
		t.Fatalf("expected 405 for GET compare, got %d", code)
	}
}

func TestVipCSPAllowsExternalPlayerFrames(t *testing.T) {
	if !strings.Contains(contentSecurityPolicy, "frame-src http: https:") {
		t.Fatalf("CSP must allow third-party VIP player frames: %s", contentSecurityPolicy)
	}
}
