package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const (
	testSeriesID   = "7716027118269778969"
	testSeriesID2  = "7716027118269778970"
	testVid        = "v1_AAAAAAAAAAAA"
	testVidEvil    = "v1_BBBBBBBBBBBB"
	testMediaURL   = "https://v3-hgweb.qznovelvod.com/video/full.mp4"
	testPlayerURL  = "/player/" + testSeriesID + "/" + testVid
	testPlayerMark = "https://hongguoduanju.com" + testPlayerURL
)

func testDramaRow(id, slugTitle string) map[string]any {
	return map[string]any{
		"series_id": id, "series_name": slugTitle,
		"series_cover": "https://p6-novel.byteimg.com/novel-pic/a.jpg",
		"series_intro": "一个关于成长与选择的故事。", "tags": []string{"爱情", "都市"},
		"episode_cnt": 84, "accessible_episode_cnt": 2, "episode_right_text": "全84集",
		"rating": 9.4, "vid_list": []string{testVid, testVidEvil},
		"hot_score_data": map[string]any{"text": "5893万热度"},
	}
}

func dramaHTML(m map[string]any) string {
	raw, _ := json.Marshal(m)
	return "<!doctype html><html><head></head><body><script>window._ROUTER_DATA = " + string(raw) + "</script></body></html>"
}

func newMockHongguo(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		switch {
		case strings.HasPrefix(r.URL.Path, "/category/"):
			page := r.URL.Query().Get("page")
			if page == "" {
				page = "1"
			}
			items := []any{
				testDramaRow(testSeriesID, "闪婚老公动了心"),
				testDramaRow(testSeriesID2, "总裁的替身新娘"),
				func() map[string]any {
					row := testDramaRow("7716027118269778971", "色情测试短剧")
					return row
				}(),
			}
			if page == "2" {
				items = []any{testDramaRow(testSeriesID2, "总裁的替身新娘")}
			}
			pag := map[string]any{"total": 48, "pageNum": 1, "pageSize": 24, "totalPages": 2}
			if page == "2" {
				pag["pageNum"] = 2
			}
			_, _ = w.Write([]byte(dramaHTML(map[string]any{"recommendList": items, "pagination": pag})))
		case r.URL.Path == "/detail":
			id := r.URL.Query().Get("series_id")
			if id != testSeriesID {
				http.Error(w, "not found", http.StatusNotFound)
				return
			}
			row := testDramaRow(id, "闪婚老公动了心")
			social := map[string]any{"rating": 9.4, "hot_score_data": map[string]any{"text": "5893万热度"}}
			_, _ = w.Write([]byte(dramaHTML(map[string]any{"seriesDetail": row, "seriesSocialInfo": social})))
		case r.URL.Path == "/api/video/protected/fallback-play-info" && r.Method == http.MethodPost:
			var body struct {
				ItemID string `json:"item_id"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			media := testMediaURL
			if body.ItemID == testVidEvil {
				media = "https://evil.example.com/video/full.mp4"
			} else if body.ItemID != testVid {
				http.Error(w, "not found", http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"main_url": media, "url_expire": time.Now().Add(time.Hour).Unix(),
				"base_resp": map[string]any{"StatusCode": 0},
			})
		default:
			http.Error(w, "not found", http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func newDramaTestApp(t *testing.T, srv *httptest.Server) *App {
	t.Helper()
	a := newSecurityTestApp(t)
	a.root = t.TempDir()
	a.gw = NewGateway(a)
	a.dramaSvc = newDramaServiceForTest(a, srv.Client(), srv.URL)
	return a
}

func dramaCall(t *testing.T, h http.HandlerFunc, method, path, body string) (int, map[string]any) {
	t.Helper()
	w := httptest.NewRecorder()
	h(w, httptest.NewRequest(method, path, strings.NewReader(body)))
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

func TestDramaCategoriesAndHongguoList(t *testing.T) {
	srv := newMockHongguo(t)
	a := newDramaTestApp(t, srv)
	code, out := dramaCall(t, a.handleDramaCategories, http.MethodGet, "/api/drama/categories", "")
	if code != 200 || out["ok"] != true || out["source"] != dramaSourceHongguo {
		t.Fatalf("categories status=%d out=%v", code, out)
	}
	cats, _ := out["categories"].([]any)
	if len(cats) < 10 {
		t.Fatalf("categories = %v", cats)
	}
	if cats[0].(map[string]any)["id"] != "real-drama" || out["defaultCategory"] != "real-drama" {
		t.Fatalf("default category = %v / %v", cats[0], out["defaultCategory"])
	}
	sources, _ := out["sources"].([]any)
	if len(sources) != 2 || sources[0].(map[string]any)["name"] != "开放剧库" || sources[1].(map[string]any)["name"] != "红果短剧" {
		t.Fatalf("sources = %v", sources)
	}

	code, out = dramaCall(t, a.handleDramaList, http.MethodGet, "/api/drama/list?source=hongguo&category=real-drama&page=1", "")
	if code != 200 || out["ok"] != true {
		t.Fatalf("list status=%d out=%v", code, out)
	}
	items, _ := out["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("unsafe titles should be filtered, items = %v", items)
	}
	item := items[0].(map[string]any)
	if item["id"] != "hongguo:"+testSeriesID || item["title"] != "闪婚老公动了心" || item["sourceName"] != "红果短剧" {
		t.Fatalf("normalized item = %v", item)
	}
	if item["score"] != "9.4" || item["statusLabel"] != "全84集" || item["heat"] != "5893万热度" {
		t.Fatalf("item metadata = %v", item)
	}
	if item["cover"] != "https://p6-novel.byteimg.com/novel-pic/a.jpg" || item["freeEpisodes"] != float64(2) {
		t.Fatalf("item cover/free = %v", item)
	}
	if out["hasMore"] != true || out["total"] != float64(48) || out["pageSize"] != float64(24) {
		t.Fatalf("pagination = %v", out)
	}
	if code, _ := dramaCall(t, a.handleDramaList, http.MethodGet, "/api/drama/list?category=adult", ""); code != 400 {
		t.Fatalf("unknown category status = %d", code)
	}
	if code, _ := dramaCall(t, a.handleDramaList, http.MethodGet, "/api/drama/list?page=0", ""); code != 400 {
		t.Fatalf("bad page status = %d", code)
	}
}

func TestDramaSearchDetailAndPlayback(t *testing.T) {
	srv := newMockHongguo(t)
	a := newDramaTestApp(t, srv)
	var out map[string]any
	var code int
	req := httptest.NewRequest(http.MethodGet, "/api/drama/list", nil)
	q := req.URL.Query()
	q.Set("q", "总裁")
	req.URL.RawQuery = q.Encode()
	w := httptest.NewRecorder()
	a.handleDramaList(w, req)
	if w.Code != 200 {
		t.Fatalf("search status=%d body=%s", w.Code, w.Body.String())
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	items, _ := out["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["title"] != "总裁的替身新娘" {
		t.Fatalf("search items = %v", out)
	}

	code, out = dramaCall(t, a.handleDramaDetail, http.MethodGet, "/api/drama/detail?id=hongguo:"+testSeriesID, "")
	if code != 200 || out["ok"] != true {
		t.Fatalf("detail status=%d out=%v", code, out)
	}
	eps, _ := out["episodes"].([]any)
	if len(eps) != 84 || out["playableEpisodes"] != float64(2) || out["totalEpisodes"] != float64(84) {
		t.Fatalf("detail episodes=%v total=%v", len(eps), out["totalEpisodes"])
	}
	if eps[0].(map[string]any)["id"] != testVid || eps[1].(map[string]any)["id"] != testVidEvil || eps[0].(map[string]any)["playable"] != true {
		t.Fatalf("episode ids = %v", eps[:2])
	}
	if eps[2].(map[string]any)["playable"] != false || eps[2].(map[string]any)["id"] != "" || eps[2].(map[string]any)["no"] != float64(3) {
		t.Fatalf("locked episode = %v", eps[2])
	}
	if code, _ := dramaCall(t, a.handleDramaDetail, http.MethodGet, "/api/drama/detail?id=hongguo:7716027118269770000", ""); code != 404 {
		t.Fatalf("unknown detail status = %d", code)
	}
	if code, _ := dramaCall(t, a.handleDramaDetail, http.MethodGet, "/api/drama/detail?id=bad", ""); code != 400 {
		t.Fatalf("bad detail status = %d", code)
	}

	code, out = dramaCall(t, a.handleDramaPlay, http.MethodPost, "/api/drama/play", fmt.Sprintf(`{"dramaId":"hongguo:%s","episodeId":"%s"}`, testSeriesID, testVid))
	if code != 200 || out["ok"] != true || out["kind"] != "mp4" {
		t.Fatalf("play status=%d out=%v", code, out)
	}
	playURL, _ := out["playUrl"].(string)
	if !strings.HasPrefix(playURL, "/g/") || !strings.HasSuffix(playURL, "/start") {
		t.Fatalf("play url = %v", out)
	}
	token := strings.TrimSuffix(strings.TrimPrefix(playURL, "/g/"), "/start")
	sess := a.gw.getSession(token)
	if sess == nil || sess.URL != testMediaURL || sess.Kind != "mp4" {
		t.Fatalf("gateway session = %+v", sess)
	}
	if sess.Headers["Referer"] != srv.URL+testPlayerURL || sess.Headers["User-Agent"] != dramaHongguoUA {
		t.Fatalf("gateway headers = %+v", sess.Headers)
	}
	if code, _ := dramaCall(t, a.handleDramaPlay, http.MethodPost, "/api/drama/play", fmt.Sprintf(`{"dramaId":"hongguo:%s","episodeId":"v1_ZZZZZZZZZZZZ"}`, testSeriesID)); code != 404 {
		t.Fatalf("unknown episode status = %d", code)
	}
	if code, _ := dramaCall(t, a.handleDramaPlay, http.MethodPost, "/api/drama/play", fmt.Sprintf(`{"dramaId":"hongguo:%s","episodeId":"%s"}`, testSeriesID, testVidEvil)); code != 502 {
		t.Fatalf("untrusted media url status = %d", code)
	}
}

func TestDramaFeatureGateAndSafetyFilter(t *testing.T) {
	srv := newMockHongguo(t)
	a := newDramaTestApp(t, srv)
	a.db.UpdateFeatures(map[string]bool{"drama": false})
	probe := a.featureMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	w := httptest.NewRecorder()
	probe.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/drama/list", nil))
	if w.Code != 403 || !strings.Contains(w.Body.String(), "featureDisabled") {
		t.Fatalf("disabled drama feature status=%d body=%s", w.Code, w.Body.String())
	}
	a.db.UpdateFeatures(map[string]bool{"drama": true})
	w = httptest.NewRecorder()
	probe.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/drama/list", nil))
	if w.Code != 204 {
		t.Fatalf("enabled drama feature status = %d", w.Code)
	}
	if !dramaTitleAllowed("爱情故事") || dramaTitleAllowed("色情短剧") || dramaTitleAllowed("") {
		t.Fatal("title safety filter mismatch")
	}
	// Verify the index is cached and search works across repeated calls.
	svc := a.dramaService()
	if _, err := svc.buildSearchIndex(context.Background()); err != nil {
		t.Fatal(err)
	}
	svc.mu.Lock()
	n := len(svc.index)
	svc.mu.Unlock()
	if n != 2 {
		t.Fatalf("search index size = %d, want deduped 2", n)
	}
}
