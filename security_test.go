package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func newSecurityTestApp(t *testing.T) *App {
	t.Helper()
	db, err := OpenDB(filepath.Join(t.TempDir(), "store.json"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		previous := db.PersistenceError()
		if err := db.Close(); err != nil && previous == nil {
			t.Error(err)
		}
	})
	return &App{db: db}
}

func securityTestRequest(method, path, body, token string) *http.Request {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if token != "" {
		r.AddCookie(&http.Cookie{Name: "qqtv_auth", Value: token})
	}
	return r
}

func securityTestSetup(t *testing.T, a *App) string {
	t.Helper()
	w := httptest.NewRecorder()
	a.handleAuthSetup(w, securityTestRequest(http.MethodPost, "/api/auth/setup", `{"username":"admin","password":"test-password"}`, ""))
	if w.Code != 200 {
		t.Fatalf("setup status = %d", w.Code)
	}
	var body struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || body.Token == "" {
		t.Fatal("setup did not return a token")
	}
	return body.Token
}

func TestSecurityInitialAccessControl(t *testing.T) {
	a := newSecurityTestApp(t)
	r := securityTestRequest(http.MethodGet, "/api/titles", "", "")
	if a.isAuthed(r) {
		t.Fatal("unconfigured app must not authenticate")
	}
	h := a.securityMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	for _, path := range []string{"/api/auth/status", "/api/auth/login", "/api/auth/setup", "/api/auth/logout", "/api/health"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, securityTestRequest(http.MethodGet, path, "", ""))
		if w.Code != 204 {
			t.Errorf("public path %s status = %d", path, w.Code)
		}
	}
	for _, path := range []string{"/api/titles", "/api/security", "/api/metrics", "/metrics"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, securityTestRequest(http.MethodGet, path, "", ""))
		if w.Code != 401 {
			t.Errorf("protected path %s status = %d", path, w.Code)
		}
	}
	w := httptest.NewRecorder()
	a.handleAuthStatus(w, securityTestRequest(http.MethodGet, "/api/auth/status", "", ""))
	var status struct {
		Authenticated bool `json:"authenticated"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &status); err != nil || status.Authenticated {
		t.Fatal("status must report unauthenticated before setup")
	}
	securityTestSetup(t, a)
	a.db.UpdateSecurity(func(c *SecurityConfig) { c.Enabled = false })
	if !a.isAuthed(r) {
		t.Fatal("explicitly disabled configured app must remain open")
	}
}

func TestSecurityClientIPIgnoresForwardingHeaders(t *testing.T) {
	for _, remote := range []string{"192.0.2.7:1234", "[2001:db8::7]:1234"} {
		r := httptest.NewRequest(http.MethodPost, "/api/auth/login", nil)
		r.RemoteAddr = remote
		r.Header.Set("X-Forwarded-For", "203.0.113.1, 203.0.113.2")
		r.Header.Set("X-Real-IP", "203.0.113.3")
		want := "192.0.2.7"
		if strings.HasPrefix(remote, "[") {
			want = "2001:db8::7"
		}
		if clientIP(r) != want {
			t.Errorf("did not use RemoteAddr for %s", remote)
		}
	}
	a := newSecurityTestApp(t)
	securityTestSetup(t, a)
	for i := 0; i < 6; i++ {
		r := securityTestRequest(http.MethodPost, "/api/auth/login", `{"username":"admin","password":"wrong"}`, "")
		r.RemoteAddr = "192.0.2.7:1234"
		r.Header.Set("X-Forwarded-For", fmt.Sprintf("203.0.113.%d", i+1))
		w := httptest.NewRecorder()
		a.handleAuthLogin(w, r)
		want := 401
		if i >= 2 {
			want = 429
		}
		if w.Code != want {
			t.Fatalf("attempt %d status = %d, want %d", i+1, w.Code, want)
		}
	}
}

func TestSecurityConcurrentFirstSetup(t *testing.T) {
	a := newSecurityTestApp(t)
	const attempts = 8
	start := make(chan struct{})
	codes := make(chan int, attempts)
	var wg sync.WaitGroup
	for i := 0; i < attempts; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			w := httptest.NewRecorder()
			a.handleAuthSetup(w, securityTestRequest(http.MethodPost, "/api/auth/setup", `{"username":"admin","password":"test-password"}`, ""))
			codes <- w.Code
		}()
	}
	close(start)
	wg.Wait()
	close(codes)
	wins := 0
	for code := range codes {
		if code == 200 {
			wins++
		} else if code != 401 {
			t.Errorf("setup status = %d", code)
		}
	}
	if wins != 1 {
		t.Fatalf("first setup winners = %d", wins)
	}
}

func TestSecurityUsernameValidation(t *testing.T) {
	for _, name := range []string{"bad|user", "bad user", "bad\nuser", strings.Repeat("x", 129)} {
		if validAuthUsername(name) {
			t.Error("invalid username accepted")
		}
		a := newSecurityTestApp(t)
		data, _ := json.Marshal(map[string]string{"username": name, "password": "test-password"})
		w := httptest.NewRecorder()
		a.handleAuthSetup(w, securityTestRequest(http.MethodPost, "/api/auth/setup", string(data), ""))
		if w.Code != 400 {
			t.Errorf("invalid setup username status = %d", w.Code)
		}
	}
	a := newSecurityTestApp(t)
	tok := securityTestSetup(t, a)
	w := httptest.NewRecorder()
	a.handleSecurityConfig(w, securityTestRequest(http.MethodPost, "/api/security", `{"username":"bad|user"}`, tok))
	if w.Code != 400 {
		t.Errorf("invalid config username status = %d", w.Code)
	}
	payload := base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf("other|%d|nonce", time.Now().Add(time.Hour).Unix())))
	if _, ok := a.parseAuthToken(a.signAuthToken(payload)); ok {
		t.Fatal("signed token for a different user accepted")
	}
	payload = base64.RawURLEncoding.EncodeToString([]byte("admin|invalid|nonce"))
	if _, ok := a.parseAuthToken(a.signAuthToken(payload)); ok {
		t.Fatal("invalid expiry accepted")
	}
}

func TestSecurityPasswordAndSetupRotateSessions(t *testing.T) {
	a := newSecurityTestApp(t)
	tok := securityTestSetup(t, a)
	oldSecret := a.db.GetSecurity().SessionSecret
	oldVersion := a.db.GetSecurity().Users["admin"].TokenVersion
	w := httptest.NewRecorder()
	a.handleAuthPassword(w, securityTestRequest(http.MethodPost, "/api/auth/password", `{"oldPassword":"test-password","newPassword":"changed-password"}`, tok))
	if w.Code != 200 {
		t.Fatalf("password status = %d", w.Code)
	}
	if a.db.GetSecurity().Users["admin"].TokenVersion == oldVersion {
		t.Fatal("password change kept old user token version")
	}
	if a.db.GetSecurity().SessionSecret != oldSecret {
		t.Fatal("password change must not invalidate unrelated users")
	}
	if _, ok := a.parseAuthToken(tok); ok {
		t.Fatal("password change kept old session")
	}
	w = httptest.NewRecorder()
	a.handleAuthLogin(w, securityTestRequest(http.MethodPost, "/api/auth/login", `{"username":"admin","password":"changed-password"}`, ""))
	if w.Code != 200 {
		t.Fatalf("new password login status = %d", w.Code)
	}
	var login struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &login); err != nil || login.Token == "" {
		t.Fatal("new login did not return a token")
	}
	w = httptest.NewRecorder()
	a.handleAuthSetup(w, securityTestRequest(http.MethodPost, "/api/auth/setup", `{"username":"admin","password":"setup-password"}`, login.Token))
	if w.Code != 200 {
		t.Fatalf("authenticated setup status = %d", w.Code)
	}
	if _, ok := a.parseAuthToken(login.Token); ok {
		t.Fatal("setup kept old session")
	}
	w = httptest.NewRecorder()
	a.handleAuthSetup(w, securityTestRequest(http.MethodPost, "/api/auth/setup", `{"username":"admin","password":"overwrite-password"}`, ""))
	if w.Code != 401 {
		t.Fatalf("unauthenticated repeat setup status = %d", w.Code)
	}
}

func TestSecurityConfigSessionRotation(t *testing.T) {
	a := newSecurityTestApp(t)
	tok := securityTestSetup(t, a)
	oldSecret := a.db.GetSecurity().SessionSecret
	oldVersion := a.db.GetSecurity().Users["admin"].TokenVersion
	w := httptest.NewRecorder()
	a.handleSecurityConfig(w, securityTestRequest(http.MethodPost, "/api/security", `{"password":"next-password"}`, tok))
	if w.Code != 200 {
		t.Fatalf("config status = %d body=%s", w.Code, w.Body.String())
	}
	if a.db.GetSecurity().Users["admin"].TokenVersion == oldVersion {
		t.Fatal("credential config kept old user token version")
	}
	if a.db.GetSecurity().SessionSecret != oldSecret {
		t.Fatal("credential config must not invalidate unrelated users")
	}
	if _, ok := a.parseAuthToken(tok); ok {
		t.Fatal("credential config kept old session")
	}
	a = newSecurityTestApp(t)
	tok = securityTestSetup(t, a)
	w = httptest.NewRecorder()
	a.handleSecurityConfig(w, securityTestRequest(http.MethodPost, "/api/security", `{"maxStreams":8}`, tok))
	if w.Code != 200 {
		t.Fatalf("noncredential config status = %d", w.Code)
	}
	if _, ok := a.parseAuthToken(tok); !ok {
		t.Fatal("noncredential update invalidated session")
	}
}

func TestSecurityLogoutRevokesCookieAndHeader(t *testing.T) {
	a := newSecurityTestApp(t)
	cookieToken := securityTestSetup(t, a)
	headerToken := a.newAuthToken("admin", 30)
	otherToken := a.newAuthToken("admin", 30)
	r := securityTestRequest(http.MethodPost, "/api/auth/logout", "", cookieToken)
	r.Header.Set("X-Auth-Token", headerToken)
	w := httptest.NewRecorder()
	a.handleAuthLogout(w, r)
	if w.Code != 200 {
		t.Fatalf("logout status = %d", w.Code)
	}
	sec := a.db.GetSecurity()
	for _, tok := range []string{cookieToken, headerToken} {
		if _, ok := a.parseAuthToken(tok); ok {
			t.Fatal("logged out token is still valid")
		}
		if sec.RevokedTokens[authTokenDigest(tok)] <= time.Now().Unix() {
			t.Fatal("token digest missing expiry")
		}
		if _, ok := sec.RevokedTokens[tok]; ok {
			t.Fatal("raw token was saved")
		}
	}
	if _, ok := a.parseAuthToken(otherToken); !ok {
		t.Fatal("unrelated session was revoked")
	}
	db, err := OpenDB(a.db.path)
	if err != nil {
		t.Fatal(err)
	}
	reloaded := &App{db: db}
	if _, ok := reloaded.parseAuthToken(cookieToken); ok {
		t.Fatal("revocation did not survive restart")
	}
}

func TestSecurityRevocationCleanupAndCapacity(t *testing.T) {
	a := newSecurityTestApp(t)
	tok := securityTestSetup(t, a)
	a.db.UpdateSecurity(func(c *SecurityConfig) {
		c.RevokedTokens = map[string]int64{"expired": time.Now().Unix() - 1, "live": time.Now().Add(time.Hour).Unix()}
	})
	if _, ok := a.parseAuthToken(tok); !ok {
		t.Fatal("cleanup invalidated an unrelated token")
	}
	sec := a.db.GetSecurity()
	if _, ok := sec.RevokedTokens["expired"]; ok {
		t.Fatal("expired revocation was not cleaned")
	}
	if _, ok := sec.RevokedTokens["live"]; !ok {
		t.Fatal("live revocation was silently dropped")
	}
	a.db.UpdateSecurity(func(c *SecurityConfig) {
		c.RevokedTokens = make(map[string]int64, maxRevokedTokens)
		for i := 0; i < maxRevokedTokens; i++ {
			c.RevokedTokens[fmt.Sprintf("digest-%d", i)] = time.Now().Add(time.Hour).Unix()
		}
	})
	oldSecret := a.db.GetSecurity().SessionSecret
	otherToken := a.newAuthToken("admin", 30)
	w := httptest.NewRecorder()
	a.handleAuthLogout(w, securityTestRequest(http.MethodPost, "/api/auth/logout", "", tok))
	if w.Code != 200 {
		t.Fatalf("capacity logout status = %d", w.Code)
	}
	if a.db.GetSecurity().SessionSecret == oldSecret {
		t.Fatal("full revocation map did not rotate secret")
	}
	if _, ok := a.parseAuthToken(otherToken); ok {
		t.Fatal("full-map rotation kept old session")
	}
	if len(a.db.GetSecurity().RevokedTokens) > maxRevokedTokens {
		t.Fatal("revocation map exceeded capacity")
	}
}

func TestSecurityStreamResizeKeepsActiveCount(t *testing.T) {
	a := newSecurityTestApp(t)
	a.resetStreamLimiter(SecurityConfig{MaxStreams: 4})
	for i := 0; i < 4; i++ {
		if !a.acquireStream() {
			t.Fatal("initial acquire failed")
		}
	}
	if a.acquireStream() {
		t.Fatal("stream limit exceeded")
	}
	a.resetStreamLimiter(SecurityConfig{MaxStreams: 2})
	if a.currentStreams() != 4 || a.acquireStream() {
		t.Fatal("shrink cleared active streams")
	}
	a.releaseStream()
	a.releaseStream()
	if a.acquireStream() {
		t.Fatal("shrunken limit exceeded")
	}
	a.releaseStream()
	if !a.acquireStream() {
		t.Fatal("released slot not available")
	}
	a.resetStreamLimiter(SecurityConfig{MaxStreams: 5})
	if a.currentStreams() != 2 {
		t.Fatal("grow cleared active streams")
	}
	for i := 0; i < 3; i++ {
		if !a.acquireStream() {
			t.Fatal("grown slot not available")
		}
	}
	if a.acquireStream() {
		t.Fatal("grown limit exceeded")
	}
	for i := 0; i < 6; i++ {
		a.releaseStream()
	}
	if a.currentStreams() != 0 {
		t.Fatal("release underflow")
	}
}

func TestSecurityConcurrentStreamResize(t *testing.T) {
	a := newSecurityTestApp(t)
	a.resetStreamLimiter(SecurityConfig{MaxStreams: 8})
	var wg sync.WaitGroup
	for worker := 0; worker < 12; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 1000; i++ {
				if a.acquireStream() {
					a.releaseStream()
				}
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 1000; i++ {
			a.resetStreamLimiter(SecurityConfig{MaxStreams: 4 + i%8})
		}
	}()
	wg.Wait()
	if a.currentStreams() != 0 {
		t.Fatal("concurrent resize leaked active streams")
	}
}

func TestSecurityPersistenceFailureDoesNotExposeTokens(t *testing.T) {
	for _, action := range []string{"setup", "password", "config", "logout", "token", "delete-token", "login"} {
		t.Run(action, func(t *testing.T) {
			a := newSecurityTestApp(t)
			tok := ""
			if action != "setup" {
				tok = securityTestSetup(t, a)
			}
			// Renaming a persisted file over an existing directory must fail.
			a.db.path = t.TempDir()
			w := httptest.NewRecorder()
			switch action {
			case "setup":
				a.handleAuthSetup(w, securityTestRequest(http.MethodPost, "/api/auth/setup", `{"username":"admin","password":"test-password"}`, ""))
			case "password":
				a.handleAuthPassword(w, securityTestRequest(http.MethodPost, "/api/auth/password", `{"oldPassword":"test-password","newPassword":"next-password"}`, tok))
			case "config":
				a.handleSecurityConfig(w, securityTestRequest(http.MethodPost, "/api/security", `{"maxStreams":8}`, tok))
			case "logout":
				a.handleAuthLogout(w, securityTestRequest(http.MethodPost, "/api/auth/logout", "", tok))
			case "token":
				a.handleAuthToken(w, securityTestRequest(http.MethodPost, "/api/auth/token", "", tok))
			case "delete-token":
				a.handleAuthToken(w, securityTestRequest(http.MethodDelete, "/api/auth/token", "", tok))
			case "login":
				a.db.mu.Lock()
				a.db.data.Settings.Security.SessionSecret = ""
				a.db.mu.Unlock()
				a.handleAuthLogin(w, securityTestRequest(http.MethodPost, "/api/auth/login", `{"username":"admin","password":"test-password"}`, ""))
			}
			if w.Code != 500 {
				t.Fatalf("persistence failure status = %d", w.Code)
			}
			if strings.Contains(w.Body.String(), `"token"`) || len(w.Result().Cookies()) != 0 {
				t.Fatal("failed persistence exposed a token or set a cookie")
			}
		})
	}
}
