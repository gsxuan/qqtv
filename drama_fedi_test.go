package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

const (
	fediFilmID    = "11111111-1111-4111-8111-111111111111"
	fediShortID   = "22222222-2222-4222-8222-222222222222"
	fediTrailerID = "33333333-3333-4333-8333-333333333333"
	fediBadLicID  = "44444444-4444-4444-8444-444444444444"
	fediUnsafeID  = "55555555-5555-4555-8555-555555555555"
	fediAnimID    = "66666666-6666-4666-8666-666666666666"
	fediSeriesID  = "77777777-7777-4777-8777-777777777777"
	fediLiveID    = "88888888-8888-4888-8888-888888888888"
	fediLiveTwoID = "99999999-9999-4999-8999-999999999999"
)

func fediDoc(uuid, name, channel, label string, licenseID, duration, views int) map[string]any {
	display := "Films"
	switch channel {
	case "animation":
		display = "Animation"
	case "culturaviva":
		display = "Cultura Viva"
	}
	return map[string]any{
		"uuid": uuid, "name": name, "description": "A public classic film description.",
		"licence":  map[string]any{"id": licenseID, "label": label},
		"channel":  map[string]any{"name": channel, "displayName": display},
		"account":  map[string]any{"displayName": "Fedi.Video on PeerTube"},
		"duration": duration, "views": views, "privacy": 1, "nsfw": false,
		"thumbnailPath": "/thumb/" + uuid[:4] + ".jpg",
	}
}

func newMockFedi(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/video-channels/films/videos":
			film := fediDoc(fediFilmID, "Classic Comedy Film (1940)", "films", "Public Domain Dedication", 7, 4000, 5000)
			film["description"] = "A classic comedy drama."
			short := fediDoc(fediShortID, "Laurel & Hardy: Short Comedy", "films", "Free of known copyright restrictions", 8, 1200, 1000)
			short["description"] = "A funny short film."
			unsafe := fediDoc(fediUnsafeID, "Nude Exploitation", "films", "Public Domain Dedication", 7, 900, 4000)
			_ = json.NewEncoder(w).Encode(map[string]any{"total": 5, "data": []any{
				film, short,
				fediDoc(fediTrailerID, "Trailer for Classic", "films", "Attribution - Non Commercial", 4, 60, 3000),
				fediDoc(fediBadLicID, "Silent Mystery", "films", "Attribution - NoDerivs", 3, 3600, 2000),
				unsafe,
			}})
		case "/api/v1/video-channels/animation/videos":
			anim := fediDoc(fediAnimID, "Caminandes 1: Llama Drama (2013)", "animation", "Attribution", 1, 179, 2000)
			anim["description"] = "Short animated comedy."
			_ = json.NewEncoder(w).Encode(map[string]any{"total": 1, "data": []any{anim}})
		case "/api/v1/video-channels/culturaviva/videos":
			ep := fediDoc(fediSeriesID, "WEBSÉRIE EP#1 - Ponto de Cultura Teste", "culturaviva", "Attribution - Share Alike", 2, 900, 800)
			live := fediDoc(fediLiveID, "Ao vivo - EP1# Lançamento da Websérie", "culturaviva", "Attribution - Share Alike", 2, 2000, 500)
			talk := fediDoc(fediLiveTwoID, "Transmissão ao vivo - Políticas Culturais", "culturaviva", "Attribution - Share Alike", 2, 2000, 600)
			_ = json.NewEncoder(w).Encode(map[string]any{"total": 3, "data": []any{ep, live, talk}})
		case "/api/v1/videos/" + fediSeriesID:
			ep := fediDoc(fediSeriesID, "WEBSÉRIE EP#1 - Ponto de Cultura Teste", "culturaviva", "Attribution - Share Alike", 2, 900, 800)
			ep["streamingPlaylists"] = []any{map[string]any{
				"playlistUrl": srvURL(r) + "/hls/cultura/master.m3u8",
				"files": []any{
					map[string]any{"resolution": map[string]any{"id": 720, "label": "720p"}, "fileUrl": srvURL(r) + "/hls/cultura/720.mp4"},
					map[string]any{"resolution": map[string]any{"id": 1080, "label": "1080p"}, "fileUrl": srvURL(r) + "/hls/cultura/1080.mp4"},
				},
			}}
			_ = json.NewEncoder(w).Encode(ep)
		case "/api/v1/videos/" + fediFilmID:
			film := fediDoc(fediFilmID, "Classic Comedy Film (1940)", "films", "Public Domain Dedication", 7, 4000, 5000)
			film["description"] = "A classic comedy drama."
			film["streamingPlaylists"] = []any{map[string]any{
				"playlistUrl": srvURL(r) + "/hls/film/master.m3u8",
				"files": []any{
					map[string]any{"resolution": map[string]any{"id": 720, "label": "720p"}, "fileUrl": srvURL(r) + "/hls/film/720.mp4"},
					map[string]any{"resolution": map[string]any{"id": 1080, "label": "1080p"}, "fileUrl": srvURL(r) + "/hls/film/1080.mp4"},
					map[string]any{"resolution": map[string]any{"id": 480, "label": "480p"}, "fileUrl": srvURL(r) + "/hls/film/480.mp4"},
				},
			}}
			film["files"] = []any{map[string]any{"resolution": map[string]any{"id": 480, "label": "480p"}, "fileUrl": srvURL(r) + "/files/film-480.mp4"}}
			_ = json.NewEncoder(w).Encode(film)
		case "/api/v1/videos/" + fediShortID:
			short := fediDoc(fediShortID, "Laurel & Hardy: Short Comedy", "films", "Free of known copyright restrictions", 8, 1200, 1000)
			short["description"] = "A funny short film."
			short["files"] = []any{
				map[string]any{"resolution": map[string]any{"id": 480, "label": "480p"}, "fileUrl": srvURL(r) + "/files/short-480.mp4"},
				map[string]any{"resolution": map[string]any{"id": 1080, "label": "1080p"}, "fileUrl": srvURL(r) + "/files/short-1080.mp4"},
				map[string]any{"resolution": map[string]any{"id": 720, "label": "720p"}, "fileUrl": srvURL(r) + "/files/short-720.mp4"},
			}
			_ = json.NewEncoder(w).Encode(short)
		case "/api/v1/videos/" + fediBadLicID:
			bad := fediDoc(fediBadLicID, "Silent Mystery", "films", "Attribution - NoDerivs", 3, 3600, 2000)
			bad["files"] = []any{map[string]any{"resolution": map[string]any{"id": 720, "label": "720p"}, "fileUrl": srvURL(r) + "/files/bad.mp4"}}
			_ = json.NewEncoder(w).Encode(bad)
		case "/api/v1/videos/" + fediUnsafeID:
			unsafe := fediDoc(fediUnsafeID, "Nude Exploitation", "films", "Public Domain Dedication", 7, 900, 4000)
			unsafe["files"] = []any{map[string]any{"resolution": map[string]any{"id": 720, "label": "720p"}, "fileUrl": srvURL(r) + "/files/unsafe.mp4"}}
			_ = json.NewEncoder(w).Encode(unsafe)
		default:
			http.Error(w, "not found", http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func srvURL(r *http.Request) string {
	return "http://" + r.Host
}

func fediSearchRequest(t *testing.T, a *App, query string) map[string]any {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/drama/list?source=fedi&q="+query, nil)
	q := req.URL.Query()
	q.Set("q", query)
	req.URL.RawQuery = q.Encode()
	w := httptest.NewRecorder()
	a.handleDramaList(w, req)
	if w.Code != 200 {
		t.Fatalf("fedi search status=%d body=%s", w.Code, w.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestDramaFediCategoriesListAndSearch(t *testing.T) {
	srv := newMockFedi(t)
	a := newDramaTestApp(t, srv)
	code, out := dramaCall(t, a.handleDramaCategories, http.MethodGet, "/api/drama/categories?source=fedi", "")
	if code != 200 || out["ok"] != true || out["source"] != dramaSourceFedi || out["defaultCategory"] != "featured" {
		t.Fatalf("fedi categories status=%d out=%v", code, out)
	}
	cats, _ := out["categories"].([]any)
	if len(cats) != 10 || cats[0].(map[string]any)["id"] != "featured" {
		t.Fatalf("fedi categories = %v", cats)
	}
	sources, _ := out["sources"].([]any)
	if len(sources) != 2 || sources[0].(map[string]any)["id"] != dramaSourceFedi || sources[0].(map[string]any)["name"] != "开放剧库" {
		t.Fatalf("fedi sources = %v", sources)
	}

	code, out = dramaCall(t, a.handleDramaList, http.MethodGet, "/api/drama/list?source=fedi&category=featured&page=1", "")
	if code != 200 || out["ok"] != true || out["source"] != dramaSourceFedi {
		t.Fatalf("fedi list status=%d out=%v", code, out)
	}
	items, _ := out["items"].([]any)
	if len(items) != 3 || out["total"] != float64(3) || out["hasMore"] != false {
		t.Fatalf("fedi list items=%v total=%v hasMore=%v", len(items), out["total"], out["hasMore"])
	}
	first := items[0].(map[string]any)
	if first["id"] != "fedi:"+fediFilmID || first["title"] != "Classic Comedy Film (1940)" || first["sourceName"] != "开放剧库" {
		t.Fatalf("fedi first item = %v", first)
	}
	if first["license"] != "公共领域" || first["credit"] != "Fedi.Video on PeerTube" || first["category"] != "经典影片" || first["year"] != "1940" {
		t.Fatalf("fedi metadata = %v", first)
	}
	if first["statusLabel"] != "完整正片" || first["episodes"] != float64(1) || first["cover"] != srv.URL+"/thumb/1111.jpg" {
		t.Fatalf("fedi cover/status = %v", first)
	}
	if !strings.HasSuffix(first["sourceUrl"].(string), "/videos/watch/"+fediFilmID) {
		t.Fatalf("fedi sourceUrl = %v", first["sourceUrl"])
	}
	tags, _ := first["tags"].([]any)
	if len(tags) < 2 || tags[0] != "喜剧" {
		t.Fatalf("fedi tags = %v", first["tags"])
	}

	code, out = dramaCall(t, a.handleDramaList, http.MethodGet, "/api/drama/list?source=fedi&category=animation&page=1", "")
	if code != 200 || out["total"] != float64(1) {
		t.Fatalf("fedi animation list status=%d out=%v", code, out)
	}
	anim := out["items"].([]any)[0].(map[string]any)
	if anim["id"] != "fedi:"+fediAnimID || anim["category"] != "动画短片" {
		t.Fatalf("fedi animation item = %v", anim)
	}

	code, out = dramaCall(t, a.handleDramaList, http.MethodGet, "/api/drama/list?source=fedi&category=short&page=1", "")
	if code != 200 || out["total"] != float64(2) {
		t.Fatalf("fedi short list status=%d out=%v", code, out)
	}
	shortItems := out["items"].([]any)
	if shortItems[0].(map[string]any)["id"] != "fedi:"+fediAnimID || shortItems[1].(map[string]any)["id"] != "fedi:"+fediShortID {
		t.Fatalf("fedi short order = %v", shortItems)
	}

	code, out = dramaCall(t, a.handleDramaList, http.MethodGet, "/api/drama/list?source=fedi&category=comedy&page=1", "")
	if code != 200 || out["total"] != float64(3) {
		t.Fatalf("fedi comedy list status=%d out=%v", code, out)
	}

	out = fediSearchRequest(t, a, "Laurel")
	items, _ = out["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["id"] != "fedi:"+fediShortID {
		t.Fatalf("fedi search Laurel = %v", out)
	}
	out = fediSearchRequest(t, a, "喜剧")
	items, _ = out["items"].([]any)
	if len(items) != 3 {
		t.Fatalf("fedi chinese tag search = %v", out)
	}
	if code, _ := dramaCall(t, a.handleDramaList, http.MethodGet, "/api/drama/list?source=fedi&category=adult", ""); code != 400 {
		t.Fatalf("unknown fedi category status = %d", code)
	}
	if code, _ := dramaCall(t, a.handleDramaList, http.MethodGet, "/api/drama/list?source=unknown", ""); code != 400 {
		t.Fatalf("unknown fedi source status = %d", code)
	}
}

func TestDramaFediDetailAndPlayback(t *testing.T) {
	srv := newMockFedi(t)
	a := newDramaTestApp(t, srv)
	code, out := dramaCall(t, a.handleDramaDetail, http.MethodGet, "/api/drama/detail?id=fedi:"+fediFilmID, "")
	if code != 200 || out["ok"] != true || out["source"] != dramaSourceFedi {
		t.Fatalf("fedi detail status=%d out=%v", code, out)
	}
	if out["totalEpisodes"] != float64(1) || out["playableEpisodes"] != float64(1) {
		t.Fatalf("fedi detail counts = %v", out)
	}
	eps, _ := out["episodes"].([]any)
	ep := eps[0].(map[string]any)
	if ep["id"] != "full" || ep["title"] != "完整正片" || ep["playable"] != true || ep["quality"] != "1080p" || ep["kind"] != "hls" || ep["durationSec"] != float64(4000) {
		t.Fatalf("fedi film episode = %v", ep)
	}
	if _, exposed := ep["mediaUrl"]; exposed {
		t.Fatalf("fedi media URL must stay server-side: %v", ep)
	}

	code, out = dramaCall(t, a.handleDramaDetail, http.MethodGet, "/api/drama/detail?id=fedi:"+fediShortID, "")
	if code != 200 {
		t.Fatalf("fedi short detail status=%d out=%v", code, out)
	}
	ep = out["episodes"].([]any)[0].(map[string]any)
	if ep["quality"] != "1080p" || ep["kind"] != "mp4" {
		t.Fatalf("fedi direct best variant = %v", ep)
	}

	if code, _ := dramaCall(t, a.handleDramaDetail, http.MethodGet, "/api/drama/detail?id=fedi:"+fediBadLicID, ""); code != 403 {
		t.Fatalf("fedi non-open license detail status = %d", code)
	}
	if code, _ := dramaCall(t, a.handleDramaDetail, http.MethodGet, "/api/drama/detail?id=fedi:"+fediUnsafeID, ""); code != 403 {
		t.Fatalf("fedi unsafe detail status = %d", code)
	}
	if code, _ := dramaCall(t, a.handleDramaDetail, http.MethodGet, "/api/drama/detail?id=fedi:00000000-0000-4000-8000-000000000000", ""); code != 404 {
		t.Fatalf("fedi unknown detail status = %d", code)
	}
	if code, _ := dramaCall(t, a.handleDramaDetail, http.MethodGet, "/api/drama/detail?id=fedi:not-a-uuid", ""); code != 400 {
		t.Fatalf("fedi invalid id status = %d", code)
	}

	code, out = dramaCall(t, a.handleDramaPlay, http.MethodPost, "/api/drama/play", `{"dramaId":"fedi:`+fediFilmID+`","episodeId":"full"}`)
	if code != 200 || out["ok"] != true || out["kind"] != "hls" || out["quality"] != "1080p" {
		t.Fatalf("fedi hls play status=%d out=%v", code, out)
	}
	playURL, _ := out["playUrl"].(string)
	token := strings.TrimSuffix(strings.TrimPrefix(playURL, "/g/"), "/start")
	sess := a.gw.getSession(token)
	if sess == nil || sess.URL != srv.URL+"/hls/film/master.m3u8" || sess.Kind != "hls" {
		t.Fatalf("fedi hls gateway session = %+v", sess)
	}
	if sess.Headers["Referer"] != srv.URL+"/" || sess.Headers["User-Agent"] != dramaFediUA {
		t.Fatalf("fedi hls gateway headers = %+v", sess.Headers)
	}

	code, out = dramaCall(t, a.handleDramaPlay, http.MethodPost, "/api/drama/play", `{"dramaId":"fedi:`+fediShortID+`","episodeId":"full"}`)
	if code != 200 || out["kind"] != "mp4" {
		t.Fatalf("fedi direct play status=%d out=%v", code, out)
	}
	playURL, _ = out["playUrl"].(string)
	token = strings.TrimSuffix(strings.TrimPrefix(playURL, "/g/"), "/start")
	sess = a.gw.getSession(token)
	if sess == nil || sess.URL != srv.URL+"/files/short-1080.mp4" || sess.Kind != "mp4" {
		t.Fatalf("fedi direct gateway session = %+v", sess)
	}

	if code, _ := dramaCall(t, a.handleDramaPlay, http.MethodPost, "/api/drama/play", `{"dramaId":"fedi:`+fediFilmID+`","episodeId":"missing"}`); code != 404 {
		t.Fatalf("fedi unknown episode status = %d", code)
	}
	if code, _ := dramaCall(t, a.handleDramaPlay, http.MethodPost, "/api/drama/play", `{"dramaId":"fedi:`+fediFilmID+`","episodeId":""}`); code != 400 {
		t.Fatalf("fedi empty episode status = %d", code)
	}
}

func TestDramaFediMultiHostWebSeries(t *testing.T) {
	srv := newMockFedi(t)
	a := newDramaTestApp(t, srv)
	svc := newDramaServiceForTest(a, srv.Client(), "http://fedi.invalid")
	svc.fediChannels = []fediChannelDef{{
		Base: srv.URL, Channel: "culturaviva", Label: "网络剧集",
		RequireTitle: fediWebSeriesRe, ExcludeTitle: fediLiveTitleRe,
	}}
	a.dramaSvc = svc
	baseHost, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	sourceID := baseHost.Host + "|" + fediSeriesID
	if !fediIDValid(sourceID) || fediIDValid("bad host|"+fediSeriesID) || fediIDValid("../x|"+fediSeriesID) {
		t.Fatal("multi-host source ID validation mismatch")
	}
	if !svc.fediURLTrustedAny(srv.URL+"/hls/cultura/master.m3u8") || svc.fediURLTrustedAny("https://evil.example/x.m3u8") {
		t.Fatal("multi-host media URL trust mismatch")
	}

	code, out := dramaCall(t, a.handleDramaList, http.MethodGet, "/api/drama/list?source=fedi&category=series&page=1", "")
	if code != 200 || out["total"] != float64(1) {
		t.Fatalf("web series list status=%d out=%v", code, out)
	}
	items, _ := out["items"].([]any)
	item := items[0].(map[string]any)
	if item["id"] != "fedi:"+sourceID || item["title"] != "WEBSÉRIE EP#1 - Ponto de Cultura Teste" || item["category"] != "网络剧集" {
		t.Fatalf("web series item = %v", item)
	}
	if item["license"] != "CC BY-SA" || !strings.HasSuffix(item["sourceUrl"].(string), "/videos/watch/"+fediSeriesID) {
		t.Fatalf("web series metadata = %v", item)
	}

	code, out = dramaCall(t, a.handleDramaDetail, http.MethodGet, "/api/drama/detail?id="+url.QueryEscape("fedi:"+sourceID), "")
	if code != 200 || out["source"] != dramaSourceFedi {
		t.Fatalf("web series detail status=%d out=%v", code, out)
	}
	ep := out["episodes"].([]any)[0].(map[string]any)
	if ep["quality"] != "1080p" || ep["kind"] != "hls" || ep["durationSec"] != float64(900) {
		t.Fatalf("web series episode = %v", ep)
	}

	code, out = dramaCall(t, a.handleDramaPlay, http.MethodPost, "/api/drama/play", `{"dramaId":"fedi:`+sourceID+`","episodeId":"full"}`)
	if code != 200 || out["kind"] != "hls" || out["quality"] != "1080p" {
		t.Fatalf("web series play status=%d out=%v", code, out)
	}
	playURL, _ := out["playUrl"].(string)
	token := strings.TrimSuffix(strings.TrimPrefix(playURL, "/g/"), "/start")
	sess := a.gw.getSession(token)
	if sess == nil || sess.URL != srv.URL+"/hls/cultura/master.m3u8" || sess.Kind != "hls" {
		t.Fatalf("web series session = %+v", sess)
	}
	if sess.Headers["Referer"] != srv.URL+"/" || sess.Headers["User-Agent"] != dramaFediUA {
		t.Fatalf("web series headers = %+v", sess.Headers)
	}

	if code, _ := dramaCall(t, a.handleDramaDetail, http.MethodGet, "/api/drama/detail?id="+url.QueryEscape("fedi:evil.example|"+fediSeriesID), ""); code != 404 {
		t.Fatalf("untrusted host detail status = %d", code)
	}
}
