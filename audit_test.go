package main

import (
	"crypto/tls"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func responseAuthCookie(t *testing.T, w *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	for _, c := range w.Result().Cookies() {
		if c.Name == "qqtv_auth" {
			return c
		}
	}
	return nil
}

func TestSecurityPasswordChangeKeepsCurrentSession(t *testing.T) {
	a := newSecurityTestApp(t)
	tok := securityTestSetup(t, a)
	w := httptest.NewRecorder()
	a.handleAuthPassword(w, securityTestRequest(http.MethodPost, "/api/auth/password", `{"oldPassword":"test-password","newPassword":"new-password"}`, tok))
	if w.Code != 200 {
		t.Fatalf("password change status = %d body=%s", w.Code, w.Body.String())
	}
	cookie := responseAuthCookie(t, w)
	if cookie == nil || cookie.Value == "" {
		t.Fatal("password change must reissue the current browser cookie")
	}
	if !cookie.HttpOnly || cookie.SameSite != http.SameSiteLaxMode {
		t.Fatalf("cookie flags not hardened: %+v", cookie)
	}
	if _, ok := a.parseAuthToken(tok); ok {
		t.Fatal("old token must be invalidated after password change")
	}
	if _, ok := a.parseAuthToken(cookie.Value); !ok {
		t.Fatal("reissued cookie must authenticate")
	}
	if !a.isAuthed(securityTestRequest(http.MethodGet, "/api/titles", "", cookie.Value)) {
		t.Fatal("reissued cookie must authorize API requests")
	}
	w = httptest.NewRecorder()
	a.handleAuthLogin(w, securityTestRequest(http.MethodPost, "/api/auth/login", `{"username":"admin","password":"test-password"}`, ""))
	if w.Code != 401 {
		t.Fatalf("old password login status = %d", w.Code)
	}
	w = httptest.NewRecorder()
	a.handleAuthLogin(w, securityTestRequest(http.MethodPost, "/api/auth/login", `{"username":"admin","password":"new-password"}`, ""))
	if w.Code != 200 {
		t.Fatalf("new password login status = %d", w.Code)
	}
}

func TestSecurityConfigCredentialChangeReissuesCookie(t *testing.T) {
	a := newSecurityTestApp(t)
	tok := securityTestSetup(t, a)
	w := httptest.NewRecorder()
	a.handleSecurityConfig(w, securityTestRequest(http.MethodPost, "/api/security/config", `{"username":"alice"}`, tok))
	if w.Code != 400 {
		t.Fatalf("username change status = %d body=%s", w.Code, w.Body.String())
	}
	if cookie := responseAuthCookie(t, w); cookie != nil {
		t.Fatal("rejected username change must not reissue a cookie")
	}

	w = httptest.NewRecorder()
	a.handleSecurityConfig(w, securityTestRequest(http.MethodPost, "/api/security/config", `{"password":"changed-password"}`, tok))
	if w.Code != 200 {
		t.Fatalf("config password change status = %d body=%s", w.Code, w.Body.String())
	}
	cookie2 := responseAuthCookie(t, w)
	if cookie2 == nil || cookie2.Value == "" {
		t.Fatal("config password change must reissue the current browser cookie")
	}
	if _, ok := a.parseAuthToken(tok); ok {
		t.Fatal("previous token must be invalid after config password change")
	}
	user, ok := a.parseAuthToken(cookie2.Value)
	if !ok || user != "admin" {
		t.Fatalf("new cookie user=%q ok=%v", user, ok)
	}
}

func TestSecurityConfigTrustProxyAndNonCredentialNoRotation(t *testing.T) {
	a := newSecurityTestApp(t)
	tok := securityTestSetup(t, a)
	w := httptest.NewRecorder()
	a.handleSecurityConfig(w, securityTestRequest(http.MethodPost, "/api/security/config", `{"trustProxy":true}`, tok))
	if w.Code != 200 {
		t.Fatalf("config status = %d body=%s", w.Code, w.Body.String())
	}
	if len(w.Result().Cookies()) != 0 {
		t.Fatal("non-credential config change must not rotate the session")
	}
	if _, ok := a.parseAuthToken(tok); !ok {
		t.Fatal("existing token must stay valid after trustProxy change")
	}
	var view map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if view["trustProxy"] != true || !a.db.GetSecurity().TrustProxy {
		t.Fatal("trustProxy was not saved or reported")
	}
}

func TestSecurityCORSRejectsWildcardAndVariesPreflight(t *testing.T) {
	a := newSecurityTestApp(t)
	tok := securityTestSetup(t, a)
	w := httptest.NewRecorder()
	a.handleSecurityConfig(w, securityTestRequest(http.MethodPost, "/api/security/config", `{"allowedOrigins":["*"]}`, tok))
	if w.Code != 400 {
		t.Fatalf("wildcard CORS status = %d body=%s", w.Code, w.Body.String())
	}
	if got := a.db.GetSecurity().AllowedOrigins; len(got) != 0 {
		t.Fatalf("wildcard config must not be persisted: %v", got)
	}
	a.db.UpdateSecurity(func(c *SecurityConfig) { c.AllowedOrigins = []string{"*"} })
	if a.allowedOrigin("https://evil.example", "qqtv.local") {
		t.Fatal("wildcard stored in old data must not allow arbitrary origins")
	}
	if !a.allowedOrigin("https://qqtv.local", "qqtv.local") {
		t.Fatal("same-origin requests must stay allowed")
	}
	a.db.UpdateSecurity(func(c *SecurityConfig) { c.AllowedOrigins = []string{"https://good.example/"} })
	if !a.allowedOrigin("https://good.example", "qqtv.local") {
		t.Fatal("explicit allowed origin must work")
	}
	h := a.securityMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	req := securityTestRequest(http.MethodOptions, "/api/titles", "", "")
	req.Header.Set("Origin", "https://good.example")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 204 || w.Header().Get("Access-Control-Allow-Origin") != "https://good.example" {
		t.Fatalf("allowed preflight failed: %d %q", w.Code, w.Header().Get("Access-Control-Allow-Origin"))
	}
	if w.Header().Get("Access-Control-Allow-Credentials") != "true" {
		t.Fatal("allowed preflight must allow credentials for explicit origin")
	}
	if !strings.Contains(strings.Join(w.Header().Values("Vary"), ","), "Origin") {
		t.Fatalf("preflight Vary missing Origin: %v", w.Header().Values("Vary"))
	}
	req = securityTestRequest(http.MethodGet, "/api/titles", "", tok)
	req.Header.Set("Origin", "https://evil.example")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 403 {
		t.Fatalf("disallowed origin status = %d", w.Code)
	}
}

func TestSecurityHeadersCSPAndHSTS(t *testing.T) {
	a := newSecurityTestApp(t)
	securityTestSetup(t, a)
	h := a.securityMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	req := securityTestRequest(http.MethodGet, "/", "", "")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	csp := w.Header().Get("Content-Security-Policy")
	for _, want := range []string{"default-src 'self'", "script-src 'self'", "object-src 'none'", "frame-ancestors 'self'", "worker-src 'self' blob:"} {
		if !strings.Contains(csp, want) {
			t.Errorf("CSP missing %q: %s", want, csp)
		}
	}
	if strings.Contains(csp, "unsafe-eval") || strings.Contains(csp, "script-src 'self' 'unsafe-inline'") {
		t.Errorf("CSP is too permissive: %s", csp)
	}
	if pp := w.Header().Get("Permissions-Policy"); !strings.Contains(pp, "camera=()") || !strings.Contains(pp, "microphone=()") {
		t.Errorf("Permissions-Policy not set: %q", pp)
	}
	if w.Header().Get("Strict-Transport-Security") != "" {
		t.Fatal("plain HTTP without trusted proxy must not emit HSTS")
	}

	req = securityTestRequest(http.MethodGet, "/", "", "")
	req.TLS = &tls.ConnectionState{}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Header().Get("Strict-Transport-Security") == "" {
		t.Fatal("TLS request must emit HSTS")
	}

	a.db.UpdateSecurity(func(c *SecurityConfig) { c.TrustProxy = true })
	req = securityTestRequest(http.MethodGet, "/", "", "")
	req.Header.Set("X-Forwarded-Proto", "https")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Header().Get("Strict-Transport-Security") == "" {
		t.Fatal("trusted proxy HTTPS request must emit HSTS")
	}
	req = securityTestRequest(http.MethodGet, "/", "", "")
	req.Header.Set("X-Forwarded-Proto", "http")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Header().Get("Strict-Transport-Security") != "" {
		t.Fatal("trusted proxy HTTP request must not emit HSTS")
	}
}

func TestAuthCookieSecureFlagBehindProxy(t *testing.T) {
	a := newSecurityTestApp(t)
	securityTestSetup(t, a)
	login := func(proto string, useTLS bool) *http.Cookie {
		req := securityTestRequest(http.MethodPost, "/api/auth/login", `{"username":"admin","password":"test-password"}`, "")
		if proto != "" {
			req.Header.Set("X-Forwarded-Proto", proto)
		}
		if useTLS {
			req.TLS = &tls.ConnectionState{}
		}
		w := httptest.NewRecorder()
		a.handleAuthLogin(w, req)
		if w.Code != 200 {
			t.Fatalf("login status = %d body=%s", w.Code, w.Body.String())
		}
		c := responseAuthCookie(t, w)
		if c == nil {
			t.Fatal("login did not set auth cookie")
		}
		return c
	}
	if c := login("https", false); c.Secure {
		t.Fatal("untrusted X-Forwarded-Proto must not set Secure cookie")
	}
	a.db.UpdateSecurity(func(c *SecurityConfig) { c.TrustProxy = true })
	if c := login("https", false); !c.Secure {
		t.Fatal("trusted proxy HTTPS must set Secure cookie")
	}
	if c := login("http", false); c.Secure {
		t.Fatal("trusted proxy HTTP must not set Secure cookie")
	}
	if c := login("", true); !c.Secure {
		t.Fatal("direct TLS must set Secure cookie")
	}
}

func TestTrustedProxyLoginLimiter(t *testing.T) {
	a := newSecurityTestApp(t)
	securityTestSetup(t, a)
	sec := a.db.GetSecurity()
	if sec.TrustProxy {
		t.Fatal("trust proxy must be off by default")
	}
	a.db.UpdateSecurity(func(c *SecurityConfig) { c.TrustProxy = true })
	attempt := func(xff, xri string) int {
		req := securityTestRequest(http.MethodPost, "/api/auth/login", `{"username":"admin","password":"wrong"}`, "")
		req.RemoteAddr = "192.0.2.50:1234"
		if xff != "" {
			req.Header.Set("X-Forwarded-For", xff)
		}
		if xri != "" {
			req.Header.Set("X-Real-IP", xri)
		}
		w := httptest.NewRecorder()
		a.handleAuthLogin(w, req)
		return w.Code
	}
	for i := 0; i < 6; i++ {
		ip := "203.0.113." + string(rune('1'+i))
		if code := attempt(ip, ""); code != 401 {
			t.Fatalf("distinct client %s blocked on attempt %d: %d", ip, i+1, code)
		}
	}
	for i := 0; i < 6; i++ {
		want := 401
		if i >= 2 {
			want = 429
		}
		if code := attempt("198.51.100.9, 10.0.0.1", ""); code != want {
			t.Fatalf("same forwarded client attempt %d status = %d, want %d", i+1, code, want)
		}
	}
	req := httptest.NewRequest(http.MethodPost, "/api/auth/login", nil)
	req.RemoteAddr = "192.0.2.77:9000"
	req.Header.Set("X-Forwarded-For", "not-an-ip, 203.0.113.44")
	req.Header.Set("X-Real-IP", "203.0.113.55")
	if got := a.loginClientIP(req); got != "203.0.113.44" {
		t.Fatalf("loginClientIP XFF parse = %q", got)
	}
	req.Header.Set("X-Forwarded-For", "garbage")
	if got := a.loginClientIP(req); got != "203.0.113.55" {
		t.Fatalf("loginClientIP X-Real-IP fallback = %q", got)
	}
	req.Header.Set("X-Real-IP", "also-garbage")
	if got := a.loginClientIP(req); got != "192.0.2.77" {
		t.Fatalf("loginClientIP RemoteAddr fallback = %q", got)
	}
}

func TestDecodeJSONBodyRejectsOversize(t *testing.T) {
	payload := `{"value":"` + strings.Repeat("x", 40) + `"}`
	var v struct {
		Value string `json:"value"`
	}
	if err := decodeJSONBody(httptest.NewRequest(http.MethodPost, "/", strings.NewReader(payload)), &v, int64(len(payload))); err != nil {
		t.Fatalf("exact-limit body rejected: %v", err)
	}
	v.Value = ""
	if err := decodeJSONBody(httptest.NewRequest(http.MethodPost, "/", strings.NewReader(payload)), &v, int64(len(payload)-1)); err == nil {
		t.Fatal("oversize body was accepted")
	}
	if v.Value != "" {
		t.Fatal("oversize body must not be decoded")
	}
}

func TestSiteHealthResetRejectsMalformedJSON(t *testing.T) {
	a := newLifecycleTestApp(t)
	a.xptx.health["k1"] = &xptxSiteHealth{Blocked: true}
	a.xptx.health["k2"] = &xptxSiteHealth{Blocked: true}
	a.xptx.searchCache["q"] = &xptxSearchCacheEntry{At: time.Now()}
	w := httptest.NewRecorder()
	a.handleSiteHealthReset(w, securityTestRequest(http.MethodPost, "/api/sites/reset-health", "{", ""))
	if w.Code != 400 {
		t.Fatalf("malformed reset status = %d", w.Code)
	}
	if len(a.xptx.health) != 2 || len(a.xptx.searchCache) != 1 {
		t.Fatal("malformed reset must preserve state")
	}
	w = httptest.NewRecorder()
	a.handleSiteHealthReset(w, securityTestRequest(http.MethodPost, "/api/sites/reset-health", `{"key":"k1"}`, ""))
	if w.Code != 200 {
		t.Fatalf("single reset status = %d", w.Code)
	}
	if _, ok := a.xptx.health["k1"]; ok {
		t.Fatal("k1 should be removed")
	}
	if _, ok := a.xptx.health["k2"]; !ok {
		t.Fatal("k2 should remain")
	}
	if len(a.xptx.searchCache) != 0 {
		t.Fatal("search cache should be cleared")
	}
	w = httptest.NewRecorder()
	a.handleSiteHealthReset(w, securityTestRequest(http.MethodPost, "/api/sites/reset-health", `{}`, ""))
	if w.Code != 200 || len(a.xptx.health) != 0 {
		t.Fatalf("full reset failed: %d health=%d", w.Code, len(a.xptx.health))
	}
}

func TestFollowsRequireDeviceAndAreScoped(t *testing.T) {
	a := newLifecycleTestApp(t)
	a.db.SaveFollow(&Follow{TitleID: "title-a", DeviceID: "dev-a", Title: "A"})
	a.db.SaveFollow(&Follow{TitleID: "title-b", DeviceID: "dev-b", Title: "B"})

	w := httptest.NewRecorder()
	a.handleFollows(w, httptest.NewRequest(http.MethodGet, "/api/follows", nil))
	if w.Code != 400 {
		t.Fatalf("missing deviceId status = %d body=%s", w.Code, w.Body.String())
	}

	type followsResp struct {
		Items []struct {
			TitleID  string `json:"titleId"`
			DeviceID string `json:"deviceId"`
			Missing  bool   `json:"missing"`
		} `json:"items"`
	}
	w = httptest.NewRecorder()
	a.handleFollows(w, httptest.NewRequest(http.MethodGet, "/api/follows?deviceId=dev-b", nil))
	if w.Code != 200 {
		t.Fatalf("dev-b status = %d body=%s", w.Code, w.Body.String())
	}
	var resp followsResp
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Items) != 1 || resp.Items[0].TitleID != "title-b" || resp.Items[0].DeviceID != "dev-b" || !resp.Items[0].Missing {
		t.Fatalf("dev-b follows not scoped: %+v", resp.Items)
	}

	w = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/follows", nil)
	req.Header.Set("X-Device-Id", "dev-a")
	a.handleFollows(w, req)
	if w.Code != 200 {
		t.Fatalf("header device status = %d", w.Code)
	}
	resp.Items = nil
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Items) != 1 || resp.Items[0].TitleID != "title-a" {
		t.Fatalf("header-scoped follows wrong: %+v", resp.Items)
	}
}

func TestGatewayPlaylistLookingSegmentFetchesOnce(t *testing.T) {
	a := newLifecycleTestApp(t)
	a.gw.client = localIdleClient(time.Second)
	defer a.gw.client.CloseIdleConnections()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		_, _ = w.Write([]byte("#EXTM3U\n#EXTINF:1,\nseg-1.ts\n"))
	}))
	defer srv.Close()
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "http://qqtv.local/g/tok/r/x", nil)
	if !a.gw.serveCachedSegmentToken(w, req, srv.URL+"/playlist-no-extension", "tok", nil) {
		t.Fatal("playlist-looking segment was not handled")
	}
	if hits.Load() != 1 {
		t.Fatalf("upstream requests = %d, want 1", hits.Load())
	}
	if w.Code != 200 || !strings.Contains(w.Header().Get("Content-Type"), "mpegurl") {
		t.Fatalf("playlist response status=%d ct=%q", w.Code, w.Header().Get("Content-Type"))
	}
	body := w.Body.String()
	if !strings.Contains(body, "#EXTM3U") || !strings.Contains(body, "/g/tok/r/") {
		t.Fatalf("playlist was not rewritten: %s", body)
	}
}

func TestGatewayCorruptCachedPlaylistRecovers(t *testing.T) {
	a := newLifecycleTestApp(t)
	a.gw.client = localIdleClient(time.Second)
	defer a.gw.client.CloseIdleConnections()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "video/mp2t")
		w.Header().Set("Content-Length", "3")
		_, _ = w.Write([]byte("TS!"))
	}))
	defer srv.Close()
	target := srv.URL + "/segment.ts"
	key := upstreamCacheKey(target, nil)
	dir := filepath.Join(a.root, "cache", "segments")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	binPath := filepath.Join(dir, key+".bin")
	ctPath := filepath.Join(dir, key+".ct")
	if err := os.WriteFile(binPath, []byte("#EXTM3U\nold\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ctPath, []byte("application/vnd.apple.mpegurl"), 0644); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "http://qqtv.local/g/tok/r/x", nil)
	if !a.gw.serveCachedSegmentToken(w, req, target, "tok", nil) {
		t.Fatal("segment was not handled")
	}
	if hits.Load() != 1 {
		t.Fatalf("upstream requests = %d, want 1", hits.Load())
	}
	if w.Code != 200 || w.Body.String() != "TS!" {
		t.Fatalf("segment response status=%d body=%q", w.Code, w.Body.String())
	}
	if b, err := os.ReadFile(binPath); err != nil || string(b) != "TS!" {
		t.Fatalf("cache was not replaced with fresh segment: %q err=%v", b, err)
	}
}

func TestPersistentSessionIssuanceUpgradeAndLogout(t *testing.T) {
	a := newSecurityTestApp(t)
	farFuture := time.Now().Add(50 * 365 * 24 * time.Hour).Unix()
	checkPermanentToken := func(step, tok string) {
		t.Helper()
		user, exp, ok := parseAuthTokenWithSecurity(a.db.GetSecurity(), tok, time.Now().Unix())
		if !ok || user == "" {
			t.Fatalf("%s: token invalid", step)
		}
		if exp < farFuture {
			t.Fatalf("%s: token expiry %d is not persistent", step, exp)
		}
	}
	checkPermanentCookie := func(step string, w *httptest.ResponseRecorder) *http.Cookie {
		t.Helper()
		c := responseAuthCookie(t, w)
		if c == nil || c.Value == "" {
			t.Fatalf("%s: missing auth cookie", step)
		}
		if c.MaxAge != persistentCookieMaxAge || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode {
			t.Fatalf("%s: cookie not persistent/hardened: %+v", step, c)
		}
		if !c.Expires.After(time.Now().Add(5 * 365 * 24 * time.Hour)) {
			t.Fatalf("%s: cookie Expires not persistent: %v", step, c.Expires)
		}
		return c
	}

	w := httptest.NewRecorder()
	a.handleAuthSetup(w, securityTestRequest(http.MethodPost, "/api/auth/setup", `{"username":"admin","password":"test-password"}`, ""))
	if w.Code != 200 {
		t.Fatalf("setup status = %d", w.Code)
	}
	setupCookie := checkPermanentCookie("setup", w)
	checkPermanentToken("setup", setupCookie.Value)

	w = httptest.NewRecorder()
	a.handleAuthLogin(w, securityTestRequest(http.MethodPost, "/api/auth/login", `{"username":"admin","password":"test-password"}`, ""))
	if w.Code != 200 {
		t.Fatalf("login status = %d", w.Code)
	}
	loginCookie := checkPermanentCookie("login", w)
	checkPermanentToken("login", loginCookie.Value)

	w = httptest.NewRecorder()
	a.handleAuthPassword(w, securityTestRequest(http.MethodPost, "/api/auth/password", `{"oldPassword":"test-password","newPassword":"next-password"}`, loginCookie.Value))
	if w.Code != 200 {
		t.Fatalf("password change status = %d body=%s", w.Code, w.Body.String())
	}
	pwCookie := checkPermanentCookie("password change", w)
	checkPermanentToken("password change", pwCookie.Value)

	legacy := a.newAuthToken("admin", 30)
	w = httptest.NewRecorder()
	req := securityTestRequest(http.MethodGet, "/api/auth/status", "", legacy)
	a.handleAuthStatus(w, req)
	if w.Code != 200 {
		t.Fatalf("status upgrade code = %d", w.Code)
	}
	upgraded := checkPermanentCookie("legacy status upgrade", w)
	if upgraded.Value == legacy {
		t.Fatal("legacy 30-day token was not replaced with a persistent token")
	}
	checkPermanentToken("legacy status upgrade", upgraded.Value)
	if _, ok := a.parseAuthToken(upgraded.Value); !ok {
		t.Fatal("upgraded token was not accepted")
	}

	w = httptest.NewRecorder()
	a.handleAuthStatus(w, securityTestRequest(http.MethodGet, "/api/auth/status", "", upgraded.Value))
	refreshed := checkPermanentCookie("status refresh", w)
	if refreshed.Value != upgraded.Value {
		t.Fatal("already-persistent session token should be reused while refreshing the cookie")
	}

	w = httptest.NewRecorder()
	a.handleAuthStatus(w, securityTestRequest(http.MethodGet, "/api/auth/status", "", ""))
	if len(w.Result().Cookies()) != 0 {
		t.Fatal("unauthenticated status must not set a cookie")
	}

	w = httptest.NewRecorder()
	a.handleAuthLogout(w, securityTestRequest(http.MethodPost, "/api/auth/logout", "", refreshed.Value))
	if w.Code != 200 {
		t.Fatalf("logout status = %d", w.Code)
	}
	if c := responseAuthCookie(t, w); c == nil || c.MaxAge >= 0 {
		t.Fatalf("logout did not clear persistent cookie: %+v", c)
	}
	if _, ok := a.parseAuthToken(refreshed.Value); ok {
		t.Fatal("logged out persistent token is still valid")
	}
}
