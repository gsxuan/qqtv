package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestQuarkCookieHelpersAndShareParsing(t *testing.T) {
	cookie := quarkFormatCookie(map[string]string{"__puus": "b", "__pus": "a", "__uid": "u", "foo": "bar"})
	if cookie != "__pus=a; __puus=b; __uid=u; foo=bar" {
		t.Fatalf("cookie format: %s", cookie)
	}
	resp := &http.Response{Header: http.Header{"Set-Cookie": []string{"__puus=new; Path=/", "extra=1; Path=/"}}}
	merged := quarkMergeCookie(cookie, resp)
	if !strings.Contains(merged, "__puus=new") || !strings.Contains(merged, "extra=1") || !strings.Contains(merged, "__pus=a") {
		t.Fatalf("cookie merge: %s", merged)
	}
	cases := map[string]struct {
		id, pass string
		ok       bool
	}{
		"https://pan.quark.cn/s/abc123XYZ":          {"abc123XYZ", "", true},
		"https://pan.quark.cn/s/abc123XYZ 密码：abcd":  {"abc123XYZ", "abcd", true},
		"quark://share/xyz789":                      {"xyz789", "", true},
		"https://example.com/s/xyz":                 {"", "", false},
		"https://pan.quark.cn/s/abc123?pwd=wxyz":    {"abc123", "wxyz", true},
		"【夸克】https://pan.quark.cn/s/AbC9 提取码: 1234": {"AbC9", "1234", true},
	}
	for raw, want := range cases {
		id, pass, ok := parseQuarkShareURL(raw)
		if ok != want.ok || id != want.id || pass != want.pass {
			t.Fatalf("parse %q => %q %q %v, want %q %q %v", raw, id, pass, ok, want.id, want.pass, want.ok)
		}
	}
	for _, name := range []string{"a.mp4", "b.MKV", "c.m3u8", "d.ts"} {
		if !quarkIsVideoName(name) {
			t.Fatalf("%s should be video", name)
		}
	}
	for _, name := range []string{"a.jpg", "b.txt", "readme"} {
		if quarkIsVideoName(name) {
			t.Fatalf("%s should not be video", name)
		}
	}
}

func TestQuarkAuthSearchShareAndPlay(t *testing.T) {
	a := newLifecycleTestApp(t)
	q := a.quarkService()

	var mu sync.Mutex
	var baseURL string
	var ticketStatus = 50004001
	var failTranscode bool
	var downloadLimit bool
	var lastSave map[string]any
	var mediaCookie string
	var downloadUA string

	mux := http.NewServeMux()
	writeJ := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		http.SetCookie(w, &http.Cookie{Name: "ctoken", Value: "csrf1", Path: "/"})
		_, _ = io.WriteString(w, "<html>quark</html>")
	})
	mux.HandleFunc("/account/info", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("st") == "ticket1" {
			if r.Header.Get("X-CSRF-Token") != "csrf1" {
				http.Error(w, "missing csrf", http.StatusForbidden)
				return
			}
			http.SetCookie(w, &http.Cookie{Name: "__pus", Value: "pus1", Path: "/"})
			http.SetCookie(w, &http.Cookie{Name: "__puus", Value: "puus1", Path: "/"})
			http.SetCookie(w, &http.Cookie{Name: "__uid", Value: "uid1", Path: "/"})
			writeJ(w, map[string]any{"success": true})
			return
		}
		writeJ(w, map[string]any{"success": true})
	})
	mux.HandleFunc("/cas/ajax/getTokenForQrcodeLogin", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("client_id") != "532" || r.URL.Query().Get("request_id") == "" {
			http.Error(w, "bad params", http.StatusBadRequest)
			return
		}
		writeJ(w, map[string]any{"status": 2000000, "data": map[string]any{"members": map[string]any{"token": "qrtoken"}}})
	})
	mux.HandleFunc("/cas/ajax/getServiceTicketByQrcodeToken", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("token") != "qrtoken" {
			http.Error(w, "bad token", http.StatusBadRequest)
			return
		}
		mu.Lock()
		st := ticketStatus
		mu.Unlock()
		if st == 2000000 {
			writeJ(w, map[string]any{"status": 2000000, "data": map[string]any{"members": map[string]any{"service_ticket": "ticket1"}}})
		} else {
			writeJ(w, map[string]any{"status": st})
		}
	})
	mux.HandleFunc("/1/clouddrive/file/sort", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") == "" {
			writeJ(w, map[string]any{"status": 401, "code": 31001, "message": "not login"})
			return
		}
		writeJ(w, map[string]any{
			"status": 200, "code": 0,
			"data": map[string]any{"list": []any{
				map[string]any{"fid": "folder1", "file_name": "文件夹", "file": false, "file_type": 0, "category": 0, "updated_at": 1700000000000},
				map[string]any{"fid": "f1", "file_name": "电影&amp;测试.mp4", "file": true, "file_type": 1, "category": 1, "size": 123456, "updated_at": 1700000000},
			}},
			"metadata": map[string]any{"_total": 2},
		})
	})
	mux.HandleFunc("/1/clouddrive/file/search", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("q") != "测试" {
			http.Error(w, "bad q", http.StatusBadRequest)
			return
		}
		writeJ(w, map[string]any{"status": 200, "code": 0, "data": map[string]any{"list": []any{
			map[string]any{"fid": "f1", "file_name": "电影.mp4", "file": true, "file_type": 1, "category": 1, "size": 123456},
		}}, "metadata": map[string]any{"_total": 1}})
	})
	mux.HandleFunc("/1/clouddrive/file", func(w http.ResponseWriter, r *http.Request) {
		writeJ(w, map[string]any{"status": 200, "code": 0, "data": map[string]any{"list": []any{
			map[string]any{"fid": "f1", "file_name": "电影.mp4", "file": true, "file_type": 1},
		}}})
	})
	mux.HandleFunc("/1/clouddrive/member", func(w http.ResponseWriter, r *http.Request) {
		writeJ(w, map[string]any{"status": 200, "code": 0, "data": map[string]any{
			"total_capacity": "1073741824", "use_capacity": "268435456", "member_type": "NORMAL", "nickname": "测试用户",
		}})
	})
	mux.HandleFunc("/1/clouddrive/share/sharepage/token", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["pwd_id"] != "abc123" || body["passcode"] != "abcd" {
			writeJ(w, map[string]any{"status": 200, "code": 41004, "message": "提取码错误"})
			return
		}
		writeJ(w, map[string]any{"status": 200, "code": 0, "data": map[string]any{"stoken": "stoken1"}})
	})
	mux.HandleFunc("/1/clouddrive/share/sharepage/detail", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("stoken") != "stoken1" {
			http.Error(w, "bad stoken", http.StatusBadRequest)
			return
		}
		writeJ(w, map[string]any{"status": 200, "code": 0, "data": map[string]any{
			"share": map[string]any{"title": "测试分享", "size": 2000},
			"list": []any{
				map[string]any{"fid": "sf1", "file_name": "合集", "file_type": 0, "share_fid_token": "tokdir"},
				map[string]any{"fid": "sf2", "file_name": "第1集.mp4", "file_type": 1, "share_fid_token": "tok1", "size": 1000, "category": 1},
			},
		}, "metadata": map[string]any{"_total": 2}})
	})
	mux.HandleFunc("/1/clouddrive/share/sharepage/save", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		lastSave = body
		mu.Unlock()
		writeJ(w, map[string]any{"status": 200, "code": 0, "data": map[string]any{"task_id": "task1"}})
	})
	mux.HandleFunc("/1/clouddrive/task", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("task_id") != "task1" {
			http.Error(w, "bad task", http.StatusBadRequest)
			return
		}
		writeJ(w, map[string]any{"status": 200, "code": 0, "data": map[string]any{"status": 2}})
	})
	mux.HandleFunc("/1/clouddrive/file/v2/play/project", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		fail := failTranscode
		mu.Unlock()
		if fail {
			writeJ(w, map[string]any{"status": 200, "code": 50011, "message": "plf_invalid"})
			return
		}
		writeJ(w, map[string]any{"status": 200, "code": 0, "data": map[string]any{
			"origin_default_resolution": "720p",
			"video_list":                []any{map[string]any{"resolution": "720p", "video_info": map[string]any{"url": baseURL + "/media/video.m3u8", "finish": true}}},
		}})
	})
	mux.HandleFunc("/1/clouddrive/file/v2/play", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		fail := failTranscode
		mu.Unlock()
		if fail {
			writeJ(w, map[string]any{"status": 200, "code": 21005, "message": "not video"})
			return
		}
		writeJ(w, map[string]any{"status": 200, "code": 0, "data": map[string]any{
			"origin_default_resolution": "high",
			"video_list": []any{
				map[string]any{"resolution": "high", "video_info": map[string]any{"url": baseURL + "/media/video.m3u8", "finish": true}},
				map[string]any{"resolution": "low", "video_info": map[string]any{"url": baseURL + "/media/video-low.m3u8", "finish": true}},
			},
		}})
	})
	mux.HandleFunc("/1/clouddrive/file/download", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		limit := downloadLimit
		downloadUA = r.Header.Get("User-Agent")
		mu.Unlock()
		if limit {
			writeJ(w, map[string]any{"status": 400, "code": 23018, "message": "download file size limit"})
			return
		}
		writeJ(w, map[string]any{"status": 200, "code": 0, "data": []any{
			map[string]any{"fid": "f1", "file_name": "电影.mp4", "download_url": baseURL + "/media/video.mp4"},
		}})
	})
	mux.HandleFunc("/media/video.m3u8", func(w http.ResponseWriter, r *http.Request) {
		mediaCookie = r.Header.Get("Cookie")
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		_, _ = io.WriteString(w, "#EXTM3U\n#EXT-X-TARGETDURATION:10\n#EXTINF:10,\nseg.ts\n#EXT-X-ENDLIST\n")
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	baseURL = srv.URL

	q.client = srv.Client()
	q.webBase = baseURL + "/1/clouddrive"
	q.shareBase = baseURL + "/1/clouddrive"
	q.playBase = baseURL + "/1/clouddrive"
	q.configBase = baseURL + "/1/clouddrive"
	q.accountBase = baseURL
	q.casBase = baseURL
	q.scanURL = baseURL + "/scan"
	a.gw.client = srv.Client()
	now := time.Now()
	q.now = func() time.Time { return now }

	pansou := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/search" {
			http.NotFound(w, r)
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["kw"] != "测试资源" || body["res"] != "merge" {
			http.Error(w, "bad search request", http.StatusBadRequest)
			return
		}
		writeJ(w, map[string]any{"code": 0, "message": "success", "data": map[string]any{
			"total": 3,
			"merged_by_type": map[string]any{"quark": []any{
				map[string]any{"url": "https://pan.quark.cn/s/abc123", "password": "abcd", "note": "测试资源", "source": "tg:test", "datetime": "2026-12-22T10:00:00Z"},
				map[string]any{"url": "https://pan.quark.cn/s/abc123", "password": "abcd", "note": "重复链接"},
				map[string]any{"url": "https://pan.baidu.com/s/other", "note": "非夸克"},
			}},
		}})
	}))
	defer pansou.Close()
	q.pansou = pansou.Client()
	q.pansouURL = pansou.URL

	call := func(method, target, body string, fn http.HandlerFunc) map[string]any {
		t.Helper()
		req := httptest.NewRequest(method, target, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		fn(w, req)
		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		out["_status"] = float64(w.Code)
		return out
	}

	// Initial status is logged out.
	res := call(http.MethodGet, "/api/quark/status", "", a.handleQuarkStatus)
	if res["loggedIn"] != false {
		t.Fatalf("expected logged out: %v", res)
	}

	// QR login: start, waiting, then authorized after fake clock advances.
	res = call(http.MethodPost, "/api/quark/qr/start", `{}`, a.handleQuarkQRStart)
	if res["sessionId"] == "" || !strings.HasPrefix(fmt.Sprint(res["qrImage"]), "data:image/png;base64,") {
		t.Fatalf("qr start failed: %v", res)
	}
	sid := fmt.Sprint(res["sessionId"])
	now = now.Add(3 * time.Second)
	res = call(http.MethodPost, "/api/quark/qr/poll", `{"sessionId":"`+sid+`"}`, a.handleQuarkQRPoll)
	if res["status"] != "waiting" {
		t.Fatalf("expected waiting: %v", res)
	}
	mu.Lock()
	ticketStatus = 2000000
	mu.Unlock()
	now = now.Add(3 * time.Second)
	res = call(http.MethodPost, "/api/quark/qr/poll", `{"sessionId":"`+sid+`"}`, a.handleQuarkQRPoll)
	if res["status"] != "authorized" || res["ok"] != true {
		t.Fatalf("expected authorized: %v", res)
	}
	st, err := os.Stat(q.sessionPath())
	if err != nil || (runtime.GOOS != "windows" && st.Mode().Perm() != 0600) {
		t.Fatalf("session file permissions: %v %v", st, err)
	}
	res = call(http.MethodGet, "/api/quark/status", "", a.handleQuarkStatus)
	if res["loggedIn"] != true {
		t.Fatalf("expected logged in after QR: %v", res)
	}
	if strings.Contains(fmt.Sprint(res), "pus1") {
		t.Fatalf("status leaked cookie: %v", res)
	}

	// Logout then manual cookie login.
	res = call(http.MethodPost, "/api/quark/logout", `{}`, a.handleQuarkLogout)
	if res["_status"].(float64) != 200 {
		t.Fatalf("logout failed: %v", res)
	}
	res = call(http.MethodPost, "/api/quark/cookie", `{"cookie":"__pus=manualpus; __puus=manualpuus"}`, a.handleQuarkCookie)
	if res["_status"].(float64) != 200 || res["ok"] != true {
		t.Fatalf("cookie login failed: %v", res)
	}
	if strings.Contains(fmt.Sprint(res), "manualpus") {
		t.Fatalf("cookie login leaked cookie: %v", res)
	}

	// Files and folders.
	res = call(http.MethodGet, "/api/quark/files?dir=0", "", a.handleQuarkFiles)
	if res["_status"].(float64) != 200 || res["total"].(float64) != 2 {
		t.Fatalf("files failed: %v", res)
	}
	items := res["items"].([]any)
	first := items[0].(map[string]any)
	if first["folder"] != true || first["fid"] != "folder1" {
		t.Fatalf("folder item wrong: %v", first)
	}
	second := items[1].(map[string]any)
	if second["name"] != "电影&测试.mp4" || second["playable"] != true {
		t.Fatalf("video item wrong: %v", second)
	}
	res = call(http.MethodGet, "/api/quark/files?q=%E6%B5%8B%E8%AF%95", "", a.handleQuarkFiles)
	if res["_status"].(float64) != 200 || len(res["items"].([]any)) != 1 {
		t.Fatalf("file search failed: %v", res)
	}
	res = call(http.MethodGet, "/api/quark/folders", "", a.handleQuarkFolders)
	if res["_status"].(float64) != 200 || len(res["folders"].([]any)) != 1 {
		t.Fatalf("folders failed: %v", res)
	}

	// PanSou resource search returns only unique Quark links.
	res = call(http.MethodGet, "/api/quark/resources?q="+url.QueryEscape("测试资源"), "", a.handleQuarkResources)
	if res["_status"].(float64) != 200 || res["total"].(float64) != 1 {
		t.Fatalf("resources failed: %v", res)
	}
	ritem := res["items"].([]any)[0].(map[string]any)
	if ritem["password"] != "abcd" || ritem["note"] != "测试资源" {
		t.Fatalf("resource item wrong: %v", ritem)
	}

	// Share resolve (wrong passcode fails, right passcode lists files) and save.
	res = call(http.MethodPost, "/api/quark/share/resolve", `{"url":"https://pan.quark.cn/s/abc123","password":"bad"}`, a.handleQuarkShareResolve)
	if res["_status"].(float64) != 400 {
		t.Fatalf("wrong passcode should fail: %v", res)
	}
	res = call(http.MethodPost, "/api/quark/share/resolve", `{"url":"https://pan.quark.cn/s/abc123 密码：abcd"}`, a.handleQuarkShareResolve)
	if res["_status"].(float64) != 200 || res["stoken"] != "stoken1" {
		t.Fatalf("share resolve failed: %v", res)
	}
	sfiles := res["files"].([]any)
	if len(sfiles) != 2 || sfiles[0].(map[string]any)["fidToken"] != "tokdir" {
		t.Fatalf("share files wrong: %v", sfiles)
	}
	res = call(http.MethodPost, "/api/quark/share/save", `{"pwdId":"abc123","stoken":"stoken1","toPdirFid":"folder1","files":[{"fid":"sf2","fidToken":"tok1"}]}`, a.handleQuarkShareSave)
	if res["_status"].(float64) != 200 || res["finished"] != true {
		t.Fatalf("share save failed: %v", res)
	}
	mu.Lock()
	saved := lastSave
	mu.Unlock()
	if saved["to_pdir_fid"] != "folder1" || saved["pwd_id"] != "abc123" || saved["stoken"] != "stoken1" {
		t.Fatalf("save payload wrong: %v", saved)
	}
	if fl, ok := saved["fid_list"].([]any); !ok || len(fl) != 1 || fl[0] != "sf2" {
		t.Fatalf("save fid_list wrong: %v", saved)
	}

	// Play: prefer desktop-UA download; when Quark rejects large files with 23018,
	// fall back to the official web v2/play HLS transcode endpoint.
	mu.Lock()
	downloadLimit = true
	mu.Unlock()
	res = call(http.MethodPost, "/api/quark/play", `{"fid":"f1","name":"电影.mp4"}`, a.handleQuarkPlay)
	if res["_status"].(float64) != 200 || res["kind"] != "hls" || res["stream"] != "transcode" || res["resolution"] != "high" {
		t.Fatalf("play hls fallback failed: %v", res)
	}
	mu.Lock()
	if !strings.Contains(downloadUA, "quark-cloud-drive") {
		mu.Unlock()
		t.Fatalf("download api did not use desktop UA: %q", downloadUA)
	}
	mu.Unlock()
	playURL := fmt.Sprint(res["playUrl"])
	if !strings.HasPrefix(playURL, "/g/") {
		t.Fatalf("play url: %s", playURL)
	}
	w := httptest.NewRecorder()
	a.gw.ServeHTTP(w, httptest.NewRequest(http.MethodGet, playURL, nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), "/g/") || !strings.Contains(w.Body.String(), "/r/") {
		t.Fatalf("gateway playback failed: %d %s", w.Code, w.Body.String())
	}
	if !strings.Contains(mediaCookie, "__pus=manualpus") {
		t.Fatalf("gateway did not forward quark cookie: %q", mediaCookie)
	}

	// Direct download succeeds with the desktop UA (large-file limit bypass).
	mu.Lock()
	failTranscode = true
	downloadLimit = false
	mu.Unlock()
	res = call(http.MethodPost, "/api/quark/play", `{"fid":"f1","name":"电影.mp4"}`, a.handleQuarkPlay)
	if res["_status"].(float64) != 200 || res["stream"] != "download" || res["kind"] != "mp4" {
		t.Fatalf("download playback failed: %v", res)
	}
	mu.Lock()
	ua := downloadUA
	mu.Unlock()
	if !strings.Contains(ua, "quark-cloud-drive") {
		t.Fatalf("download fallback UA wrong: %q", ua)
	}
}
