package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newMultiUserTestApp(t *testing.T) *App {
	t.Helper()
	a := newSecurityTestApp(t)
	a.root = t.TempDir()
	a.live = newLiveState()
	a.live.channels = []*LiveChannel{{ID: "news"}, {ID: "sports"}}
	return a
}

func multiCall(t *testing.T, h http.HandlerFunc, method, path, body, token string) (int, map[string]any) {
	t.Helper()
	req := securityTestRequest(method, path, body, token)
	if rest, ok := strings.CutPrefix(path, "/api/users/"); ok && rest != "" && !strings.Contains(rest, "?") {
		req.SetPathValue("username", rest)
	}
	w := httptest.NewRecorder()
	h(w, req)
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

func createTestUser(t *testing.T, a *App, adminTok, username, password, role string) {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"username": username, "password": password, "role": role})
	if code, out := multiCall(t, a.handleUsers, http.MethodPost, "/api/users", string(body), adminTok); code != 200 {
		t.Fatalf("create user %s status=%d body=%v", username, code, out)
	}
}

func loginTestUser(t *testing.T, a *App, username, password string) string {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"username": username, "password": password})
	code, out := multiCall(t, a.handleAuthLogin, http.MethodPost, "/api/auth/login", string(body), "")
	if code != 200 {
		t.Fatalf("login %s status=%d body=%v", username, code, out)
	}
	tok, _ := out["token"].(string)
	if tok == "" {
		t.Fatalf("login %s returned no token", username)
	}
	return tok
}

func TestMultiUserLegacyMigrationPreservesAdminSessionAndQuark(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "store.json")
	salt := randomHex(16)
	hash := hashPassword("legacy-pass", salt, 40000)
	secret := randomHex(32)
	legacy := SecurityConfig{Enabled: true, Username: "root", Salt: salt, PasswordHash: hash, SessionSecret: secret}

	db, err := OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	db.mu.Lock()
	db.data.Settings.Security = legacy
	db.saveCoreLocked()
	db.mu.Unlock()
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	legacyTok := newAuthTokenWithSecurity(legacy, "root", 30)

	reopened, err := OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	sec := reopened.GetSecurity()
	acc := sec.Users["root"]
	if acc == nil || acc.Role != UserRoleAdmin || acc.PasswordHash != hash || acc.Salt != salt {
		t.Fatalf("legacy admin not migrated correctly: %+v", acc)
	}
	a := &App{db: reopened, root: dir}
	user, ok := a.parseAuthToken(legacyTok)
	if !ok || user != "root" {
		t.Fatalf("legacy session missing after migration: user=%q ok=%v", user, ok)
	}
	code, out := multiCall(t, a.handleAuthLogin, http.MethodPost, "/api/auth/login", `{"username":"root","password":"legacy-pass"}`, "")
	if code != 200 {
		t.Fatalf("legacy admin login failed: %d %v", code, out)
	}
	if out["isAdmin"] != true || out["role"] != UserRoleAdmin {
		t.Fatalf("legacy admin role wrong: %v", out)
	}

	legacySession := quarkSessionFileFor(a.root, "local")
	if err := os.MkdirAll(filepath.Dir(legacySession), 0700); err != nil {
		t.Fatal(err)
	}
	raw := `{"cookie":"__pus=legacy-cookie","user":{"nickname":"LegacyAdmin"},"verifiedAt":"2026-12-22T10:00:00Z"}`
	if err := os.WriteFile(legacySession, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	sec = reopened.GetSecurity()
	admin := primaryAdminUsername(sec)
	if admin != "root" {
		t.Fatalf("primary admin = %q", admin)
	}
	a.migrateLegacyQuarkSession()
	if _, err := os.Stat(legacySession); !os.IsNotExist(err) {
		t.Fatalf("legacy quark session should be moved, stat err=%v", err)
	}
	view := a.quarkServiceFor("root").statusView()
	if view["loggedIn"] != true {
		t.Fatalf("migrated admin quark session not loaded: %v", view)
	}
	if u, _ := view["user"].(QuarkUser); u.Nickname != "LegacyAdmin" {
		t.Fatalf("migrated quark user = %+v", view["user"])
	}
	if viewOther := a.quarkServiceFor("alice").statusView(); viewOther["loggedIn"] == true {
		t.Fatalf("other account received legacy quark session: %v", viewOther)
	}
}

func TestMultiUserDataIsolationAndAdminGate(t *testing.T) {
	a := newMultiUserTestApp(t)
	adminTok := securityTestSetup(t, a)
	createTestUser(t, a, adminTok, "alice", "alice-pass", UserRoleUser)
	aliceTok := loginTestUser(t, a, "alice", "alice-pass")

	adminDev := userSyncDeviceID("admin")
	aliceDev := userSyncDeviceID("alice")
	if adminDev == aliceDev {
		t.Fatal("accounts must map to different sync device IDs")
	}

	// Login response and status expose role and isolated sync device.
	code, st := multiCall(t, a.handleAuthStatus, http.MethodGet, "/api/auth/status", "", aliceTok)
	if code != 200 || st["authenticated"] != true || st["username"] != "alice" || st["isAdmin"] != false || st["syncDeviceId"] != aliceDev {
		t.Fatalf("alice status wrong: %d %v", code, st)
	}
	code, st = multiCall(t, a.handleAuthStatus, http.MethodGet, "/api/auth/status", "", adminTok)
	if code != 200 || st["isAdmin"] != true || st["username"] != "admin" || st["syncDeviceId"] != adminDev {
		t.Fatalf("admin status wrong: %d %v", code, st)
	}

	// Spoofed client device IDs are ignored; live favorites/history stay isolated.
	if code, out := multiCall(t, a.handleLiveFavorites, http.MethodPost, "/api/live/favorites", `{"deviceId":"evil","channelId":"news"}`, aliceTok); code != 200 {
		t.Fatalf("alice favorite failed: %d %v", code, out)
	}
	if code, out := multiCall(t, a.handleLiveFavorites, http.MethodPost, "/api/live/favorites", `{"deviceId":"evil","channelId":"sports"}`, adminTok); code != 200 {
		t.Fatalf("admin favorite failed: %d %v", code, out)
	}
	if len(a.db.LiveFavoritesFor("evil")) != 0 {
		t.Fatal("spoofed shared device key received favorites")
	}
	aliceFavs := a.db.LiveFavoritesFor(aliceDev)
	adminFavs := a.db.LiveFavoritesFor(adminDev)
	if len(aliceFavs) != 1 || aliceFavs[0].ChannelID != "news" {
		t.Fatalf("alice live favorites = %+v", aliceFavs)
	}
	if len(adminFavs) != 1 || adminFavs[0].ChannelID != "sports" {
		t.Fatalf("admin live favorites = %+v", adminFavs)
	}
	code, prefs := multiCall(t, a.handleLivePreferences, http.MethodGet, "/api/live/preferences?deviceId="+adminDev, "", aliceTok)
	if code != 200 {
		t.Fatalf("alice prefs status = %d", code)
	}
	if favs, _ := prefs["favorites"].([]any); len(favs) != 1 {
		t.Fatalf("alice prefs leaked admin data: %v", prefs)
	}

	// Playlists are isolated and ignore spoofed device IDs.
	code, out := multiCall(t, a.handlePlaylists, http.MethodPost, "/api/playlists", `{"deviceId":"evil","name":"Alice 列表"}`, aliceTok)
	if code != 200 {
		t.Fatalf("alice playlist create failed: %d %v", code, out)
	}
	code, out = multiCall(t, a.handlePlaylists, http.MethodGet, "/api/playlists?deviceId="+adminDev, "", aliceTok)
	if code != 200 {
		t.Fatalf("alice playlist list status=%d", code)
	}
	items, _ := out["items"].([]any)
	if len(items) != 1 || len(a.db.PlaylistsFor(adminDev)) != 0 || len(a.db.PlaylistsFor("evil")) != 0 {
		t.Fatalf("playlist isolation failed: %v admin=%d evil=%d", out, len(a.db.PlaylistsFor(adminDev)), len(a.db.PlaylistsFor("evil")))
	}

	// Quark sessions are stored per authenticated account and survive restart.
	for _, tc := range []struct{ user, nick, cookie string }{{"admin", "RootQuark", "__pus=admin-cookie"}, {"alice", "AliceQuark", "__pus=alice-cookie"}} {
		q := a.quarkServiceFor(tc.user)
		q.mu.Lock()
		q.cookie = tc.cookie
		q.user = QuarkUser{Nickname: tc.nick}
		q.verifiedAt = time.Now()
		if err := q.saveLocked(); err != nil {
			q.mu.Unlock()
			t.Fatal(err)
		}
		q.mu.Unlock()
	}
	if quarkSessionFileFor(a.root, "alice") == quarkSessionFileFor(a.root, "admin") {
		t.Fatal("quark session paths must differ per account")
	}
	restarted := &App{db: a.db, root: a.root}
	restarted.quarks = map[string]*quarkState{}
	code, qst := multiCall(t, restarted.handleQuarkStatus, http.MethodGet, "/api/quark/status", "", aliceTok)
	if code != 200 || qst["loggedIn"] != true {
		t.Fatalf("alice quark status after restart: %d %v", code, qst)
	}
	if u, _ := qst["user"].(map[string]any); u["nickname"] != "AliceQuark" {
		t.Fatalf("alice saw wrong quark account: %v", qst)
	}
	code, qst = multiCall(t, restarted.handleQuarkStatus, http.MethodGet, "/api/quark/status", "", adminTok)
	if code != 200 {
		t.Fatalf("admin quark status: %d", code)
	}
	if u, _ := qst["user"].(map[string]any); u["nickname"] != "RootQuark" {
		t.Fatalf("admin saw wrong quark account: %v", qst)
	}

	// Middleware enforces login and admin-only APIs.
	probe := a.securityMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, ok := a.requestPrincipal(r)
		if !ok {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("X-Principal", p.Username)
		w.WriteHeader(http.StatusNoContent)
	}))
	request := func(path, method, tok string) int {
		w := httptest.NewRecorder()
		probe.ServeHTTP(w, securityTestRequest(method, path, "", tok))
		return w.Code
	}
	if code := request("/api/catalog", http.MethodGet, ""); code != 401 {
		t.Fatalf("anonymous catalog status = %d", code)
	}
	if code := request("/api/catalog", http.MethodGet, aliceTok); code != 204 {
		t.Fatalf("alice catalog status = %d", code)
	}
	for _, path := range []string{
		"/api/users", "/api/security", "/api/sites", "/api/skills", "/api/xptx/status",
		"/api/tasks", "/api/logs", "/api/backup", "/api/downloads", "/api/cache",
		"/api/dns/config", "/api/notify/config", "/api/monitor", "/api/metrics", "/metrics",
		"/api/auth/token", "/api/meta/config", "/api/ai/config", "/api/ai/usage",
	} {
		if code := request(path, http.MethodGet, aliceTok); code != 403 {
			t.Errorf("alice GET %s status = %d, want 403", path, code)
		}
		if code := request(path, http.MethodGet, adminTok); code != 204 && path != "/api/downloads" && path != "/api/cache" {
			// Admin requests reached the probe after passing role checks.
			if code == 403 || code == 401 {
				t.Errorf("admin GET %s rejected with %d", path, code)
			}
		}
	}
	for _, tc := range []struct{ path, method string }{
		{"/api/features", http.MethodPost}, {"/api/playback/config", http.MethodPost}, {"/api/home/config", http.MethodPost},
		{"/api/import/tvbox", http.MethodPost}, {"/api/export/tvbox", http.MethodGet}, {"/api/live/epg/refresh", http.MethodPost},
		{"/api/meta/enrich", http.MethodPost}, {"/api/ai/test", http.MethodPost}, {"/api/restore", http.MethodPost},
	} {
		if code := request(tc.path, tc.method, aliceTok); code != 403 {
			t.Errorf("alice %s %s status = %d, want 403", tc.method, tc.path, code)
		}
	}
	if code := request("/api/features", http.MethodGet, aliceTok); code != 204 {
		t.Fatalf("alice GET features status = %d", code)
	}
	if code := request("/api/features", http.MethodPost, adminTok); code == 401 || code == 403 {
		t.Fatalf("admin POST features rejected: %d", code)
	}
	if code, _ := multiCall(t, a.handleUsers, http.MethodGet, "/api/users", "", aliceTok); code != 403 {
		t.Fatalf("alice direct user list status = %d", code)
	}
}

func TestMultiUserAccountLifecycleAndPurge(t *testing.T) {
	a := newMultiUserTestApp(t)
	adminTok := securityTestSetup(t, a)
	createTestUser(t, a, adminTok, "alice", "alice-pass", UserRoleUser)
	createTestUser(t, a, adminTok, "bob", "bob-pass", UserRoleAdmin)
	aliceTok := loginTestUser(t, a, "alice", "alice-pass")
	bobTok := loginTestUser(t, a, "bob", "bob-pass")

	if code, _ := multiCall(t, a.handleUsers, http.MethodPost, "/api/users", `{"username":"alice","password":"xxxx","role":"user"}`, adminTok); code != 409 {
		t.Fatalf("duplicate user status = %d", code)
	}
	if code, _ := multiCall(t, a.handleUsers, http.MethodPost, "/api/users", `{"username":"bad name","password":"xxxx","role":"user"}`, adminTok); code != 400 {
		t.Fatalf("invalid username status = %d", code)
	}
	if code, _ := multiCall(t, a.handleUsers, http.MethodPost, "/api/users", `{"username":"carol","password":"xxxx","role":"root"}`, adminTok); code != 400 {
		t.Fatalf("invalid role status = %d", code)
	}
	if code, _ := multiCall(t, a.handleUsers, http.MethodPost, "/api/users", `{"username":"carol","password":"x","role":"user"}`, adminTok); code != 400 {
		t.Fatalf("short password status = %d", code)
	}
	if code, _ := multiCall(t, a.handleUsers, http.MethodPost, "/api/users", `{"username":"carol","password":"xxxx","role":"user"}`, aliceTok); code != 403 {
		t.Fatalf("normal user create account status = %d", code)
	}

	// Normal user cannot manage roles, disable/reset/delete self or others.
	if code, _ := multiCall(t, a.handleUserAccount, http.MethodPost, "/api/users/alice", `{"role":"admin"}`, aliceTok); code != 403 {
		t.Fatalf("normal user self promote status = %d", code)
	}
	if code, _ := multiCall(t, a.handleUserAccount, http.MethodPost, "/api/users/admin", `{"role":"user"}`, adminTok); code != 400 {
		t.Fatalf("admin self demote status = %d", code)
	}
	if code, _ := multiCall(t, a.handleUserAccount, http.MethodPost, "/api/users/admin", `{"disabled":true}`, adminTok); code != 400 {
		t.Fatalf("admin self disable status = %d", code)
	}
	if code, _ := multiCall(t, a.handleUserAccount, http.MethodDelete, "/api/users/admin", "", adminTok); code != 400 {
		t.Fatalf("admin self delete status = %d", code)
	}

	// Password reset invalidates the target user's token but not other accounts.
	bobBefore := bobTok
	if code, _ := multiCall(t, a.handleUserAccount, http.MethodPost, "/api/users/alice", `{"password":"new-alice"}`, adminTok); code != 200 {
		t.Fatalf("reset password status = %d", code)
	}
	if _, ok := a.parseAuthToken(aliceTok); ok {
		t.Fatal("old user token survived password reset")
	}
	if _, ok := a.parseAuthToken(bobBefore); !ok {
		t.Fatal("password reset of another user revoked unrelated sessions")
	}
	if code, _ := multiCall(t, a.handleAuthLogin, http.MethodPost, "/api/auth/login", `{"username":"alice","password":"alice-pass"}`, ""); code != 401 {
		t.Fatalf("old password login status = %d", code)
	}
	aliceTok = loginTestUser(t, a, "alice", "new-alice")

	// Disable revokes active sessions; enable allows login again.
	if code, _ := multiCall(t, a.handleUserAccount, http.MethodPost, "/api/users/alice", `{"disabled":true}`, adminTok); code != 200 {
		t.Fatalf("disable status = %d", code)
	}
	if _, ok := a.parseAuthToken(aliceTok); ok {
		t.Fatal("disabled user token still valid")
	}
	if code, _ := multiCall(t, a.handleAuthLogin, http.MethodPost, "/api/auth/login", `{"username":"alice","password":"new-alice"}`, ""); code != 401 {
		t.Fatalf("disabled login status = %d", code)
	}
	if code, _ := multiCall(t, a.handleUserAccount, http.MethodPost, "/api/users/alice", `{"disabled":false}`, adminTok); code != 200 {
		t.Fatalf("enable status = %d", code)
	}
	aliceTok = loginTestUser(t, a, "alice", "new-alice")

	// Role changes apply immediately to existing tokens.
	if code, _ := multiCall(t, a.handleUserAccount, http.MethodPost, "/api/users/alice", `{"role":"admin"}`, adminTok); code != 200 {
		t.Fatalf("promote status = %d", code)
	}
	if p, ok := a.requestPrincipal(securityTestRequest(http.MethodGet, "/api/users", "", aliceTok)); !ok || !p.IsAdmin {
		t.Fatalf("promoted user role not effective: %+v ok=%v", p, ok)
	}
	if code, _ := multiCall(t, a.handleUserAccount, http.MethodPost, "/api/users/alice", `{"role":"user"}`, adminTok); code != 200 {
		t.Fatalf("demote status = %d", code)
	}
	if p, ok := a.requestPrincipal(securityTestRequest(http.MethodGet, "/api/users", "", aliceTok)); !ok || p.IsAdmin {
		t.Fatalf("demoted user role still admin: %+v ok=%v", p, ok)
	}

	// Personal data is purged on delete and a recreated account starts clean.
	aliceDev := userSyncDeviceID("alice")
	if err := a.db.AddLiveFavorite(aliceDev, "news"); err != nil {
		t.Fatal(err)
	}
	if code, out := multiCall(t, a.handlePlaylists, http.MethodPost, "/api/playlists", `{"name":"私人列表"}`, aliceTok); code != 200 {
		t.Fatalf("playlist create before delete: %d %v", code, out)
	}
	q := a.quarkServiceFor("alice")
	q.mu.Lock()
	q.cookie = "__pus=alice-cookie"
	q.user = QuarkUser{Nickname: "Alice"}
	q.verifiedAt = time.Now()
	_ = q.saveLocked()
	q.mu.Unlock()
	aliceSession := quarkSessionFileFor(a.root, "alice")
	if _, err := os.Stat(aliceSession); err != nil {
		t.Fatal(err)
	}
	if code, out := multiCall(t, a.handleUserAccount, http.MethodDelete, "/api/users/alice", "", adminTok); code != 200 {
		t.Fatalf("delete alice status=%d out=%v", code, out)
	}
	if len(a.db.LiveFavoritesFor(aliceDev)) != 0 || len(a.db.PlaylistsFor(aliceDev)) != 0 {
		t.Fatal("deleted account personal data was not purged")
	}
	if _, err := os.Stat(aliceSession); !os.IsNotExist(err) {
		t.Fatalf("deleted account quark session remains: %v", err)
	}
	if code, _ := multiCall(t, a.handleAuthLogin, http.MethodPost, "/api/auth/login", `{"username":"alice","password":"new-alice"}`, ""); code != 401 {
		t.Fatalf("deleted account login status = %d", code)
	}
	createTestUser(t, a, adminTok, "alice", "fresh-pass", UserRoleUser)
	aliceTok = loginTestUser(t, a, "alice", "fresh-pass")
	code, prefs := multiCall(t, a.handleLivePreferences, http.MethodGet, "/api/live/preferences", "", aliceTok)
	if code != 200 {
		t.Fatalf("new alice prefs status = %d", code)
	}
	if favs, _ := prefs["favorites"].([]any); len(favs) != 0 {
		t.Fatalf("recreated account inherited old favorites: %v", prefs)
	}
	code, qst := multiCall(t, a.handleQuarkStatus, http.MethodGet, "/api/quark/status", "", aliceTok)
	if code != 200 || qst["loggedIn"] == true {
		t.Fatalf("recreated account inherited quark login: %d %v", code, qst)
	}

	// Users and token versions survive restart.
	reloaded, err := OpenDB(a.db.path)
	if err != nil {
		t.Fatal(err)
	}
	defer reloaded.Close()
	a2 := &App{db: reloaded}
	if p, ok := a2.requestPrincipal(securityTestRequest(http.MethodGet, "/api/users", "", bobTok)); !ok || !p.IsAdmin || p.Username != "bob" {
		t.Fatalf("bob admin session lost after restart: %+v ok=%v", p, ok)
	}
	if _, ok := a2.parseAuthToken(aliceTok); !ok {
		t.Fatal("alice session lost after restart")
	}
}

func TestMultiUserFollowAutoCacheAdminOnly(t *testing.T) {
	a := newMultiUserTestApp(t)
	adminTok := securityTestSetup(t, a)
	createTestUser(t, a, adminTok, "alice", "alice-pass", UserRoleUser)
	aliceTok := loginTestUser(t, a, "alice", "alice-pass")
	a.db.mu.Lock()
	a.db.data.Titles["t1"] = &Title{ID: "t1", Title: "测试影片"}
	a.db.mu.Unlock()

	if code, out := multiCall(t, a.handleFollows, http.MethodPost, "/api/follows", `{"deviceId":"evil","titleId":"t1","autoCache":true}`, aliceTok); code != 403 {
		t.Fatalf("normal user autoCache=true status=%d out=%v", code, out)
	}
	if code, out := multiCall(t, a.handleFollows, http.MethodPost, "/api/follows", `{"deviceId":"evil","titleId":"t1"}`, aliceTok); code != 200 {
		t.Fatalf("alice follow status=%d out=%v", code, out)
	}
	aliceFollow := a.db.GetFollow(userSyncDeviceID("alice"), "t1")
	if aliceFollow == nil || aliceFollow.AutoCache {
		t.Fatalf("normal user follow autoCache should default off: %+v", aliceFollow)
	}
	if a.db.GetFollow(userSyncDeviceID("admin"), "t1") != nil || a.db.GetFollow("evil", "t1") != nil {
		t.Fatal("normal user follow leaked to another device key")
	}
	if code, out := multiCall(t, a.handleFollows, http.MethodPost, "/api/follows", `{"deviceId":"evil","titleId":"t1"}`, adminTok); code != 200 {
		t.Fatalf("admin follow status=%d out=%v", code, out)
	}
	adminFollow := a.db.GetFollow(userSyncDeviceID("admin"), "t1")
	if adminFollow == nil || !adminFollow.AutoCache {
		t.Fatalf("admin follow autoCache should default on: %+v", adminFollow)
	}
	if code, _ := multiCall(t, a.handleFollows, http.MethodPost, "/api/follows", `{"deviceId":"x","titleId":"missing"}`, aliceTok); code != 404 && code != 400 {
		// Missing titles are rejected without creating data; accept either validation path.
		t.Fatalf("invalid follow status=%d", code)
	}
	if strings.Contains(string(mustJSON(aliceFollow)), "evil") {
		t.Fatal("follow stored spoofed device id")
	}
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}
