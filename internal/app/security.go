package app

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// ---------- password hashing & auth tokens ----------

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

func hashPassword(password, salt string, iterations int) string {
	key := []byte(salt)
	msg := []byte(password)
	mac := hmac.New(sha256.New, key)
	for i := 0; i < iterations; i++ {
		mac.Reset()
		mac.Write(msg)
		msg = mac.Sum(nil)
	}
	return hex.EncodeToString(msg)
}

func securityHasUsers(sec SecurityConfig) bool {
	return len(sec.Users) > 0 || (sec.PasswordHash != "" && validAuthUsername(sec.Username))
}

func (a *App) authEnabled() bool {
	sec := a.db.GetSecurity()
	return sec.Enabled && securityHasUsers(sec)
}

func securityAccount(sec SecurityConfig, username string) *UserAccount {
	if username == "" {
		return nil
	}
	if u := sec.Users[username]; u != nil {
		return u
	}
	if len(sec.Users) == 0 && username == sec.Username && sec.PasswordHash != "" {
		return &UserAccount{Username: username, Salt: sec.Salt, PasswordHash: sec.PasswordHash, Role: UserRoleAdmin}
	}
	return nil
}

func primaryAdminUsername(sec SecurityConfig) string {
	if u := sec.Users[sec.Username]; u != nil && u.Role == UserRoleAdmin && !u.Disabled {
		return sec.Username
	}
	names := make([]string, 0, len(sec.Users))
	for name := range sec.Users {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if u := sec.Users[name]; u != nil && u.Role == UserRoleAdmin && !u.Disabled {
			return name
		}
	}
	if len(sec.Users) == 0 && sec.PasswordHash != "" && validAuthUsername(sec.Username) {
		return sec.Username
	}
	return ""
}

func userSyncDeviceID(username string) string {
	h := sha1.Sum([]byte("qqtv-sync|" + username))
	return "acct-" + hex.EncodeToString(h[:6])
}

func (a *App) authSecret() []byte {
	sec := a.db.GetSecurity()
	if sec.SessionSecret == "" {
		sec = a.db.UpdateSecurity(func(c *SecurityConfig) {
			if c.SessionSecret == "" {
				c.SessionSecret = randomHex(32)
			}
		})
	}
	return []byte(sec.SessionSecret)
}

func (a *App) signAuthToken(payload string) string {
	mac := hmac.New(sha256.New, a.authSecret())
	mac.Write([]byte(payload))
	return payload + "." + hex.EncodeToString(mac.Sum(nil))
}

const maxRevokedTokens = 4096

const (
	// One login stays valid until logout or credential rotation.
	persistentSessionDays = 36500
	// Browsers clamp cookie lifetimes (Chrome to 400 days), so app boot
	// re-issues the cookie to keep active sessions effectively permanent.
	persistentCookieMaxAge = 10 * 365 * 86400
	// Legacy short-lived tokens are upgraded to persistent sessions on boot.
	persistentSessionMinRemaining = 10 * 365 * 86400
)

func validAuthUsername(username string) bool {
	if username == "" || len(username) > 128 || !utf8.ValidString(username) || strings.ContainsRune(username, '|') {
		return false
	}
	for _, r := range username {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return false
		}
	}
	return true
}

func authTokenDigest(tok string) string {
	sum := sha256.Sum256([]byte(tok))
	return hex.EncodeToString(sum[:])
}

func rotateSessionSecret(sec *SecurityConfig) {
	sec.SessionSecret = randomHex(32)
	sec.RevokedTokens = nil // Every token signed by the previous secret is now invalid.
}

func cleanRevokedTokens(sec *SecurityConfig, now int64) {
	for digest, exp := range sec.RevokedTokens {
		if exp <= now {
			delete(sec.RevokedTokens, digest)
		}
	}
	if len(sec.RevokedTokens) > maxRevokedTokens {
		rotateSessionSecret(sec)
	}
}

// Authentication traffic and logout periodically prune expired entries; live
// revocations are never evicted to make room for another token.
func (a *App) authSecurity() SecurityConfig {
	sec := a.db.GetSecurity()
	now := time.Now().Unix()
	needsCleanup := len(sec.RevokedTokens) > maxRevokedTokens
	for _, exp := range sec.RevokedTokens {
		if exp <= now {
			needsCleanup = true
			break
		}
	}
	if needsCleanup {
		sec = a.db.UpdateSecurity(func(c *SecurityConfig) { cleanRevokedTokens(c, now) })
	}
	return sec
}

// This snapshot-only validator can also run under UpdateSecurity's lock.
func parseAuthTokenWithSecurity(sec SecurityConfig, tok string, now int64) (string, int64, bool) {
	if len(tok) > 1024 || sec.SessionSecret == "" {
		return "", 0, false
	}
	i := strings.LastIndex(tok, ".")
	if i <= 0 || i == len(tok)-1 {
		return "", 0, false
	}
	payload, sig := tok[:i], tok[i+1:]
	mac := hmac.New(sha256.New, []byte(sec.SessionSecret))
	mac.Write([]byte(payload))
	want := hex.EncodeToString(mac.Sum(nil))
	if subtle.ConstantTimeCompare([]byte(sig), []byte(want)) != 1 {
		return "", 0, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		return "", 0, false
	}
	parts := strings.Split(string(raw), "|")
	if (len(parts) != 3 && len(parts) != 4) || !validAuthUsername(parts[0]) || parts[2] == "" {
		return "", 0, false
	}
	user := securityAccount(sec, parts[0])
	if user == nil || user.Disabled || user.PasswordHash == "" {
		return "", 0, false
	}
	version := ""
	if len(parts) == 4 {
		version = parts[3]
	}
	if user.TokenVersion != version {
		return "", 0, false
	}
	exp, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || exp <= now {
		return "", 0, false
	}
	if revokedUntil, ok := sec.RevokedTokens[authTokenDigest(tok)]; ok && revokedUntil > now {
		return "", 0, false
	}
	return parts[0], exp, true
}

func (a *App) parseAuthToken(tok string) (string, bool) {
	user, _, ok := parseAuthTokenWithSecurity(a.authSecurity(), tok, time.Now().Unix())
	return user, ok
}

func (a *App) checkSecurityPersistence(w http.ResponseWriter) bool {
	// Security and subtitle writes must be durable before replying, even when
	// the general store batches ordinary updates for background persistence.
	if err := a.db.FlushPersistence(); err != nil {
		writeErr(w, 500, "保存数据失败，请检查存储空间和权限")
		return false
	}
	if a.db.PersistenceError() != nil {
		writeErr(w, 500, "保存数据失败，请检查存储空间和权限")
		return false
	}
	return true
}

func newAuthTokenWithSecurity(sec SecurityConfig, username string, days int) string {
	if !validAuthUsername(username) || sec.SessionSecret == "" {
		return ""
	}
	user := securityAccount(sec, username)
	if user == nil || user.Disabled || user.PasswordHash == "" {
		return ""
	}
	raw := fmt.Sprintf("%s|%d|%s", username, time.Now().Add(time.Duration(days)*24*time.Hour).Unix(), randomHex(16))
	if user.TokenVersion != "" {
		raw += "|" + user.TokenVersion
	}
	payload := base64.RawURLEncoding.EncodeToString([]byte(raw))
	mac := hmac.New(sha256.New, []byte(sec.SessionSecret))
	mac.Write([]byte(payload))
	return payload + "." + hex.EncodeToString(mac.Sum(nil))
}

func (a *App) newAuthToken(username string, days int) string {
	a.authSecret()
	return newAuthTokenWithSecurity(a.db.GetSecurity(), username, days)
}

type authPrincipal struct {
	Username         string
	Role             string
	IsAdmin          bool
	ViaToken         bool
	MaxRating        float64
	ParentalLock     bool
	MaxContentRating string
}

func principalForUser(sec SecurityConfig, username string) (authPrincipal, bool) {
	user := securityAccount(sec, username)
	if user == nil || user.Disabled || user.PasswordHash == "" {
		return authPrincipal{}, false
	}
	role := user.Role
	if role != UserRoleAdmin {
		role = UserRoleUser
	}
	return authPrincipal{
		Username: username, Role: role, IsAdmin: role == UserRoleAdmin,
		MaxRating: user.MaxRating, ParentalLock: user.ParentalLock,
		MaxContentRating: user.MaxContentRating,
	}, true
}

func apiTokenMatches(sec SecurityConfig, r *http.Request) bool {
	if sec.APIToken == "" || r == nil {
		return false
	}
	auth := r.Header.Get("Authorization")
	if strings.HasPrefix(strings.ToLower(auth), "bearer ") {
		tok := strings.TrimSpace(auth[7:])
		if subtle.ConstantTimeCompare([]byte(tok), []byte(sec.APIToken)) == 1 {
			return true
		}
	}
	if qt := r.URL.Query().Get("token"); qt != "" && subtle.ConstantTimeCompare([]byte(qt), []byte(sec.APIToken)) == 1 {
		return true
	}
	return false
}

func authPrincipalWithSecurity(sec SecurityConfig, r *http.Request) (authPrincipal, bool) {
	if r == nil || !securityHasUsers(sec) {
		return authPrincipal{}, false
	}
	if !sec.Enabled {
		return authPrincipal{Username: "", Role: UserRoleAdmin, IsAdmin: true}, true
	}
	if apiTokenMatches(sec, r) {
		username := primaryAdminUsername(sec)
		if username == "" {
			username = "api"
		}
		return authPrincipal{Username: username, Role: UserRoleAdmin, IsAdmin: true, ViaToken: true}, true
	}
	now := time.Now().Unix()
	if c, err := r.Cookie("qqtv_auth"); err == nil && c.Value != "" {
		if username, _, ok := parseAuthTokenWithSecurity(sec, c.Value, now); ok {
			if p, ok := principalForUser(sec, username); ok {
				return p, true
			}
		}
	}
	if tok := r.Header.Get("X-Auth-Token"); tok != "" {
		if username, _, ok := parseAuthTokenWithSecurity(sec, tok, now); ok {
			if p, ok := principalForUser(sec, username); ok {
				return p, true
			}
		}
	}
	return authPrincipal{}, false
}

func isAuthedWithSecurity(sec SecurityConfig, r *http.Request) bool {
	_, ok := authPrincipalWithSecurity(sec, r)
	return ok
}

func isAdminWithSecurity(sec SecurityConfig, r *http.Request) bool {
	p, ok := authPrincipalWithSecurity(sec, r)
	return ok && p.IsAdmin
}

func (a *App) isAuthed(r *http.Request) bool {
	return isAuthedWithSecurity(a.authSecurity(), r)
}

// ---------- login rate limiting ----------

type loginAttempt struct {
	fails int
	until time.Time
	last  time.Time
}

type loginLimiter struct {
	mu sync.Mutex
	m  map[string]*loginAttempt
}

func (l *loginLimiter) blocked(ip string) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.m == nil {
		l.m = map[string]*loginAttempt{}
	}
	a := l.m[ip]
	if a != nil && time.Now().Before(a.until) {
		return true, time.Until(a.until)
	}
	return false, 0
}

func (l *loginLimiter) fail(ip string, maxFails int, ban time.Duration) (bool, int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.m == nil {
		l.m = map[string]*loginAttempt{}
	}
	if len(l.m) > 2000 {
		for k, v := range l.m {
			if time.Since(v.last) > time.Hour {
				delete(l.m, k)
			}
		}
	}
	now := time.Now()
	a := l.m[ip]
	if a == nil {
		a = &loginAttempt{}
		l.m[ip] = a
	}
	a.fails++
	a.last = now
	if a.fails >= maxFails {
		a.until = now.Add(ban)
		a.fails = 0
		return true, 0
	}
	return false, maxFails - a.fails
}

func (l *loginLimiter) reset(ip string) {
	l.mu.Lock()
	delete(l.m, ip)
	l.mu.Unlock()
}

func (l *loginLimiter) clear() {
	l.mu.Lock()
	l.m = map[string]*loginAttempt{}
	l.mu.Unlock()
}

const (
	defaultLoginMaxFails = 2
	defaultLoginBanDays  = 365
	maxLoginMaxFails     = 20
	maxLoginBanDays      = 3650
	maxLoginBans         = 1000
)

func loginPolicy(sec SecurityConfig) (int, int) {
	maxFails := sec.LoginMaxFails
	if maxFails <= 0 {
		maxFails = defaultLoginMaxFails
	}
	if maxFails > maxLoginMaxFails {
		maxFails = maxLoginMaxFails
	}
	banDays := sec.LoginBanDays
	if banDays <= 0 {
		banDays = defaultLoginBanDays
	}
	if banDays > maxLoginBanDays {
		banDays = maxLoginBanDays
	}
	return maxFails, banDays
}

func (a *App) loginBlocked(ip string) (bool, time.Duration) {
	if ip == "" {
		return false, 0
	}
	if blocked, wait := a.limiter.blocked(ip); blocked {
		return true, wait
	}
	sec := a.db.GetSecurity()
	if until := sec.LoginBans[ip]; until > 0 {
		untilAt := time.Unix(until, 0)
		if untilAt.After(time.Now()) {
			return true, time.Until(untilAt)
		}
	}
	return false, 0
}

func (a *App) loginFailed(ip string) (bool, int, int) {
	maxFails, banDays := a.loginPolicy()
	ban := time.Duration(banDays) * 24 * time.Hour
	banned, remaining := a.limiter.fail(ip, maxFails, ban)
	if !banned || ip == "" {
		return banned, remaining, banDays
	}
	until := time.Now().Add(ban).Unix()
	a.db.UpdateSecurity(func(c *SecurityConfig) {
		nowUnix := time.Now().Unix()
		if c.LoginBans == nil {
			c.LoginBans = map[string]int64{}
		}
		for key, expires := range c.LoginBans {
			if expires <= nowUnix {
				delete(c.LoginBans, key)
			}
		}
		if _, exists := c.LoginBans[ip]; !exists && len(c.LoginBans) >= maxLoginBans {
			var oldestIP string
			var oldestUntil int64
			for key, expires := range c.LoginBans {
				if oldestIP == "" || expires < oldestUntil {
					oldestIP, oldestUntil = key, expires
				}
			}
			if oldestIP != "" {
				delete(c.LoginBans, oldestIP)
			}
		}
		c.LoginBans[ip] = until
	})
	if err := a.db.FlushPersistence(); err != nil {
		log.Printf("persist login ban: %v", err)
	}
	return true, 0, banDays
}

func (a *App) loginPolicy() (int, int) {
	return loginPolicy(a.db.GetSecurity())
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil {
		return host
	}
	return r.RemoteAddr
}

func (a *App) trustProxyEnabled() bool {
	return a.db != nil && a.db.GetSecurity().TrustProxy
}

func forwardedClientIP(r *http.Request) string {
	for _, raw := range strings.Split(r.Header.Get("X-Forwarded-For"), ",") {
		if ip := net.ParseIP(strings.TrimSpace(raw)); ip != nil {
			return ip.String()
		}
	}
	if ip := net.ParseIP(strings.TrimSpace(r.Header.Get("X-Real-IP"))); ip != nil {
		return ip.String()
	}
	return ""
}

func (a *App) loginClientIP(r *http.Request) string {
	if a.trustProxyEnabled() {
		if ip := forwardedClientIP(r); ip != "" {
			return ip
		}
	}
	return clientIP(r)
}

func (a *App) requestHTTPS(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	if a.trustProxyEnabled() {
		proto := strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Proto"), ",")[0])
		return strings.EqualFold(proto, "https")
	}
	return false
}

func (a *App) setAuthCookie(w http.ResponseWriter, r *http.Request, tok string, maxAge int) {
	cookie := &http.Cookie{
		Name: "qqtv_auth", Value: tok, Path: "/", HttpOnly: true,
		SameSite: http.SameSiteLaxMode, MaxAge: maxAge, Secure: a.requestHTTPS(r),
	}
	if maxAge > 0 {
		cookie.Expires = time.Now().Add(time.Duration(maxAge) * time.Second)
	} else if maxAge < 0 {
		cookie.Expires = time.Unix(0, 0)
	}
	http.SetCookie(w, cookie)
}

// ---------- handlers ----------

func (a *App) handleAuthStatus(w http.ResponseWriter, r *http.Request) {
	sec := a.db.GetSecurity()
	principal, authed := authPrincipalWithSecurity(sec, r)
	username, role := "", ""
	syncDev := ""
	if authed {
		username = principal.Username
		role = principal.Role
		if principal.Username != "" && sec.Enabled {
			syncDev = userSyncDeviceID(principal.Username)
		}
	}
	now := time.Now().Unix()
	if c, err := r.Cookie("qqtv_auth"); err == nil && c.Value != "" {
		if u, exp, ok := parseAuthTokenWithSecurity(sec, c.Value, now); ok && sec.Enabled {
			tok := c.Value
			if exp-now < persistentSessionMinRemaining {
				if fresh := newAuthTokenWithSecurity(sec, u, persistentSessionDays); fresh != "" {
					tok = fresh
				}
			}
			a.setAuthCookie(w, r, tok, persistentCookieMaxAge)
		}
	}
	hasPw := securityHasUsers(sec)
	writeJSON(w, 200, map[string]any{
		"enabled":       sec.Enabled && hasPw,
		"authenticated": authed,
		"username":      username,
		"role":          role,
		"isAdmin":       authed && principal.IsAdmin,
		"hasPassword":   hasPw,
		"usersCount":    len(sec.Users),
		"allowPrivate":  sec.AllowPrivateUpstream,
		"maxStreams":    a.maxStreamsLimit(),
		"syncDeviceId":  syncDev,
		"version":       appVersion,
	})
}

func (a *App) handleAuthSetup(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := readJSON(r, &body, 1<<16); err != nil {
		writeErr(w, 400, "请求格式错误")
		return
	}
	body.Username = strings.TrimSpace(body.Username)
	if body.Username == "" {
		writeErr(w, 400, "请填写管理员用户名")
		return
	}
	if !validAuthUsername(body.Username) {
		writeErr(w, 400, "用户名不合法，不能包含空白、控制字符或 |")
		return
	}
	if len(body.Password) < 4 || len(body.Password) > 128 {
		writeErr(w, 400, "密码长度需为 4-128 位")
		return
	}
	salt := randomHex(16)
	hash := hashPassword(body.Password, salt, 40000)
	allowed := false
	updated := a.db.UpdateSecurity(func(c *SecurityConfig) {
		configured := securityHasUsers(*c)
		if configured {
			p, ok := authPrincipalWithSecurity(*c, r)
			if !ok || !p.IsAdmin || p.Username != body.Username {
				return
			}
		}
		if c.Users == nil {
			c.Users = map[string]*UserAccount{}
		}
		allowed = true
		now := time.Now().Format(time.RFC3339)
		u := c.Users[body.Username]
		if u == nil {
			u = &UserAccount{Username: body.Username, Role: UserRoleAdmin, CreatedAt: now}
			c.Users[body.Username] = u
		}
		u.Salt = salt
		u.PasswordHash = hash
		u.Role = UserRoleAdmin
		u.Disabled = false
		u.TokenVersion = randomHex(8)
		u.UpdatedAt = now
		c.Enabled = true
		if !configured || c.Username == "" || c.Username == body.Username {
			c.Username = body.Username
			c.Salt = salt
			c.PasswordHash = hash
		}
		if !configured {
			rotateSessionSecret(c)
		}
	})
	if !allowed {
		if securityHasUsers(a.db.GetSecurity()) {
			writeErr(w, 401, "已初始化，请先登录")
		} else {
			writeErr(w, 409, "已有管理员账号，请使用登录")
		}
		return
	}
	if !a.checkSecurityPersistence(w) {
		return
	}
	tok := newAuthTokenWithSecurity(updated, body.Username, persistentSessionDays)
	a.setAuthCookie(w, r, tok, persistentCookieMaxAge)
	writeJSON(w, 200, map[string]any{"ok": true, "token": tok, "username": body.Username, "role": UserRoleAdmin, "isAdmin": true})
}

func (a *App) handleAuthLogin(w http.ResponseWriter, r *http.Request) {
	ip := a.loginClientIP(r)
	sec := a.db.GetSecurity()
	if securityHasUsers(sec) && sec.Enabled {
		if blk, wait := a.loginBlocked(ip); blk {
			secs := int64(wait.Seconds()) + 1
			days := (secs + 86399) / 86400
			if days < 1 {
				days = 1
			}
			w.Header().Set("Retry-After", strconv.FormatInt(secs, 10))
			writeErr(w, 429, fmt.Sprintf("该 IP 因多次登录失败已被封禁，请在约 %d 天后重试", days))
			return
		}
	}
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := readJSON(r, &body, 1<<16); err != nil {
		writeErr(w, 400, "请求格式错误")
		return
	}
	if !securityHasUsers(sec) {
		writeErr(w, 401, "尚未设置密码，请先初始化")
		return
	}
	if !sec.Enabled {
		writeJSON(w, 200, map[string]any{"ok": true, "enabled": false})
		return
	}
	failLogin := func(msg string) {
		banned, remaining, banDays := a.loginFailed(ip)
		if banned {
			w.Header().Set("Retry-After", strconv.Itoa(banDays*86400))
			writeErr(w, 401, fmt.Sprintf("%s，该 IP 已封禁 %d 天", msg, banDays))
			return
		}
		writeErr(w, 401, fmt.Sprintf("%s，再失败 %d 次将封禁该 IP", msg, remaining))
	}
	user := strings.TrimSpace(body.Username)
	if user == "" {
		failLogin("请输入用户名和密码")
		return
	}
	account := securityAccount(sec, user)
	if account == nil || account.Disabled || account.PasswordHash == "" {
		failLogin("用户名或密码错误")
		return
	}
	hash := hashPassword(body.Password, account.Salt, 40000)
	if subtle.ConstantTimeCompare([]byte(hash), []byte(account.PasswordHash)) != 1 {
		failLogin("用户名或密码错误")
		return
	}
	a.limiter.reset(ip)
	if sec.SessionSecret == "" {
		sec = a.db.UpdateSecurity(func(c *SecurityConfig) {
			if c.SessionSecret == "" {
				rotateSessionSecret(c)
			}
		})
		account = securityAccount(sec, user)
		if account == nil || account.Disabled || account.PasswordHash == "" || subtle.ConstantTimeCompare([]byte(hash), []byte(account.PasswordHash)) != 1 {
			writeErr(w, 401, "登录信息已更改，请重新登录")
			return
		}
	}
	if !a.checkSecurityPersistence(w) {
		return
	}
	tok := newAuthTokenWithSecurity(sec, user, persistentSessionDays)
	a.setAuthCookie(w, r, tok, persistentCookieMaxAge)
	role := account.Role
	if role != UserRoleAdmin {
		role = UserRoleUser
	}
	writeJSON(w, 200, map[string]any{"ok": true, "token": tok, "username": user, "role": role, "isAdmin": role == UserRoleAdmin})
}

func (a *App) handleAuthLogout(w http.ResponseWriter, r *http.Request) {
	tokens := []string{r.Header.Get("X-Auth-Token")}
	if c, err := r.Cookie("qqtv_auth"); err == nil {
		tokens = append(tokens, c.Value)
	}
	now := time.Now().Unix()
	a.db.UpdateSecurity(func(c *SecurityConfig) {
		cleanRevokedTokens(c, now)
		for _, tok := range tokens {
			if _, exp, ok := parseAuthTokenWithSecurity(*c, tok, now); ok {
				if len(c.RevokedTokens) >= maxRevokedTokens {
					rotateSessionSecret(c)
					break
				}
				if c.RevokedTokens == nil {
					c.RevokedTokens = make(map[string]int64)
				}
				c.RevokedTokens[authTokenDigest(tok)] = exp
			}
		}
	})
	if !a.checkSecurityPersistence(w) {
		return
	}
	a.setAuthCookie(w, r, "", -1)
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (a *App) handleAuthPassword(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Old string `json:"oldPassword"`
		New string `json:"newPassword"`
	}
	if err := readJSON(r, &body, 1<<16); err != nil {
		writeErr(w, 400, "请求格式错误")
		return
	}
	if len(body.New) < 4 || len(body.New) > 128 {
		writeErr(w, 400, "新密码长度需为 4-128 位")
		return
	}
	principal, ok := a.requestPrincipal(r)
	if !ok || principal.Username == "" {
		writeErr(w, 401, "请先登录")
		return
	}
	sec := a.db.GetSecurity()
	account := securityAccount(sec, principal.Username)
	if account == nil || account.Disabled {
		writeErr(w, 401, "请先登录")
		return
	}
	oldHash := hashPassword(body.Old, account.Salt, 40000)
	if subtle.ConstantTimeCompare([]byte(oldHash), []byte(account.PasswordHash)) != 1 {
		writeErr(w, 403, "原密码不正确")
		return
	}
	salt := randomHex(16)
	hash := hashPassword(body.New, salt, 40000)
	changed := false
	updated := a.db.UpdateSecurity(func(c *SecurityConfig) {
		u := securityAccount(*c, principal.Username)
		if u == nil || u.Disabled || u.Salt != account.Salt || u.PasswordHash != account.PasswordHash {
			return
		}
		now := time.Now().Format(time.RFC3339)
		u.Salt = salt
		u.PasswordHash = hash
		u.TokenVersion = randomHex(8)
		u.UpdatedAt = now
		if c.Username == u.Username {
			c.Salt = salt
			c.PasswordHash = hash
		}
		changed = true
	})
	if !changed {
		writeErr(w, 409, "登录信息已更改，请重试")
		return
	}
	if !a.checkSecurityPersistence(w) {
		return
	}
	if tok := newAuthTokenWithSecurity(updated, principal.Username, persistentSessionDays); tok != "" {
		a.setAuthCookie(w, r, tok, persistentCookieMaxAge)
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

type loginBanView struct {
	IP              string `json:"ip"`
	BannedUntil     string `json:"bannedUntil"`
	BannedUntilUnix int64  `json:"bannedUntilUnix"`
	RemainingDays   int64  `json:"remainingDays"`
}

func activeLoginBanViews(sec SecurityConfig, now time.Time) []loginBanView {
	out := make([]loginBanView, 0, len(sec.LoginBans))
	nowUnix := now.Unix()
	for ip, until := range sec.LoginBans {
		if until <= nowUnix {
			continue
		}
		remaining := (until - nowUnix + 86399) / 86400
		if remaining < 1 {
			remaining = 1
		}
		out = append(out, loginBanView{
			IP: ip, BannedUntil: time.Unix(until, 0).Format(time.RFC3339),
			BannedUntilUnix: until, RemainingDays: remaining,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].BannedUntilUnix == out[j].BannedUntilUnix {
			return out[i].IP < out[j].IP
		}
		return out[i].BannedUntilUnix > out[j].BannedUntilUnix
	})
	return out
}

func (a *App) securityView() map[string]any {
	sec := a.db.GetSecurity()
	hint := ""
	if sec.APIToken != "" {
		hint = "••••"
		if len(sec.APIToken) > 4 {
			hint += sec.APIToken[len(sec.APIToken)-4:]
		}
	}
	hasUsers := securityHasUsers(sec)
	maxFails, banDays := loginPolicy(sec)
	return map[string]any{
		"enabled":              sec.Enabled && hasUsers,
		"hasPassword":          hasUsers,
		"username":             primaryAdminUsername(sec),
		"usersCount":           len(sec.Users),
		"apiTokenHint":         hint,
		"allowPrivateUpstream": sec.AllowPrivateUpstream,
		"trustProxy":           sec.TrustProxy,
		"allowedOrigins":       sec.AllowedOrigins,
		"maxStreams":           a.maxStreamsLimit(),
		"loginMaxFails":        maxFails,
		"loginBanDays":         banDays,
		"loginBans":            activeLoginBanViews(sec, time.Now()),
		"allowSignup":          sec.AllowSignup,
		"updatedAt":            sec.UpdatedAt,
	}
}

func (a *App) handleSecurityConfig(w http.ResponseWriter, r *http.Request) {
	principal, ok := a.requestPrincipal(r)
	if !ok {
		writeErr(w, 401, "请先登录")
		return
	}
	if !principal.IsAdmin {
		writeErr(w, 403, "需要管理员权限")
		return
	}
	if r.Method == http.MethodGet {
		writeJSON(w, 200, a.securityView())
		return
	}
	var body struct {
		Enabled              *bool    `json:"enabled"`
		Username             string   `json:"username"`
		Password             string   `json:"password"`
		AllowPrivateUpstream *bool    `json:"allowPrivateUpstream"`
		TrustProxy           *bool    `json:"trustProxy"`
		AllowedOrigins       []string `json:"allowedOrigins"`
		MaxStreams           *int     `json:"maxStreams"`
		LoginMaxFails        *int     `json:"loginMaxFails"`
		LoginBanDays         *int     `json:"loginBanDays"`
		AllowSignup          *bool    `json:"allowSignup"`
		UnbanIP              string   `json:"unbanIp"`
		ClearLoginBans       bool     `json:"clearLoginBans"`
		ClearAPIToken        bool     `json:"clearApiToken"`
	}
	if err := readJSON(r, &body, 1<<16); err != nil {
		writeErr(w, 400, "请求格式错误")
		return
	}
	body.Username = strings.TrimSpace(body.Username)
	if body.Username != "" && body.Username != principal.Username {
		writeErr(w, 400, "用户名不可修改，请在「用户管理」中新增账号")
		return
	}
	if body.Enabled != nil && !*body.Enabled {
		writeErr(w, 400, "多用户模式必须开启登录，不能关闭访问控制")
		return
	}
	if body.LoginMaxFails != nil && (*body.LoginMaxFails < 1 || *body.LoginMaxFails > maxLoginMaxFails) {
		writeErr(w, 400, fmt.Sprintf("登录失败封禁次数需为 1-%d", maxLoginMaxFails))
		return
	}
	if body.LoginBanDays != nil && (*body.LoginBanDays < 1 || *body.LoginBanDays > maxLoginBanDays) {
		writeErr(w, 400, fmt.Sprintf("封禁天数需为 1-%d 天", maxLoginBanDays))
		return
	}
	unbanIP := strings.TrimSpace(body.UnbanIP)
	if unbanIP != "" {
		parsed := net.ParseIP(unbanIP)
		if parsed == nil {
			writeErr(w, 400, "IP 地址不合法")
			return
		}
		unbanIP = parsed.String()
	}
	if body.AllowedOrigins != nil {
		for _, o := range body.AllowedOrigins {
			if strings.TrimSpace(o) == "*" {
				writeErr(w, 400, "CORS 允许来源不支持通配符 *，请填写完整 Origin")
				return
			}
		}
	}
	var newPwSalt, newPwHash string
	if len(body.Password) > 0 {
		if len(body.Password) < 4 || len(body.Password) > 128 {
			writeErr(w, 400, "密码长度需为 4-128 位")
			return
		}
		newPwSalt = randomHex(16)
		newPwHash = hashPassword(body.Password, newPwSalt, 40000)
	}
	applied := false
	passwordChanged := false
	updated := a.db.UpdateSecurity(func(c *SecurityConfig) {
		if !isAdminWithSecurity(*c, r) {
			return
		}
		applied = true
		if c.Enabled == false && securityHasUsers(*c) {
			c.Enabled = true
		}
		if newPwHash != "" {
			u := securityAccount(*c, principal.Username)
			if u != nil {
				u.Salt = newPwSalt
				u.PasswordHash = newPwHash
				u.TokenVersion = randomHex(8)
				u.UpdatedAt = time.Now().Format(time.RFC3339)
				if c.Username == u.Username {
					c.Salt = newPwSalt
					c.PasswordHash = newPwHash
				}
				passwordChanged = true
			}
		}
		if body.AllowPrivateUpstream != nil {
			c.AllowPrivateUpstream = *body.AllowPrivateUpstream
		}
		if body.TrustProxy != nil {
			c.TrustProxy = *body.TrustProxy
		}
		if body.AllowedOrigins != nil {
			c.AllowedOrigins = nil
			for _, o := range body.AllowedOrigins {
				o = strings.TrimSpace(o)
				if o != "" {
					c.AllowedOrigins = append(c.AllowedOrigins, o)
				}
			}
		}
		if body.MaxStreams != nil {
			v := *body.MaxStreams
			if v < 4 {
				v = 4
			}
			if v > 2048 {
				v = 2048
			}
			c.MaxStreams = v
		}
		if body.LoginMaxFails != nil {
			c.LoginMaxFails = *body.LoginMaxFails
		}
		if body.LoginBanDays != nil {
			c.LoginBanDays = *body.LoginBanDays
		}
		if body.AllowSignup != nil {
			c.AllowSignup = *body.AllowSignup
		}
		if unbanIP != "" {
			delete(c.LoginBans, unbanIP)
		}
		if body.ClearLoginBans {
			c.LoginBans = map[string]int64{}
		}
		if body.ClearAPIToken {
			c.APIToken = ""
		}
		if c.SessionSecret == "" {
			rotateSessionSecret(c)
		}
	})
	if !applied {
		writeErr(w, 403, "需要管理员权限")
		return
	}
	if body.ClearLoginBans {
		a.limiter.clear()
	} else if unbanIP != "" {
		a.limiter.reset(unbanIP)
	}
	a.resetStreamLimiter(updated)
	if !a.checkSecurityPersistence(w) {
		return
	}
	if passwordChanged {
		if tok := newAuthTokenWithSecurity(updated, principal.Username, persistentSessionDays); tok != "" {
			a.setAuthCookie(w, r, tok, persistentCookieMaxAge)
		}
	}
	writeJSON(w, 200, a.securityView())
}

func (a *App) handleAuthToken(w http.ResponseWriter, r *http.Request) {
	tok := ""
	if r.Method != http.MethodDelete {
		tok = "qq_" + randomHex(24)
	}
	applied := false
	a.db.UpdateSecurity(func(c *SecurityConfig) {
		if !isAdminWithSecurity(*c, r) {
			return
		}
		applied = true
		c.APIToken = tok
	})
	if !applied {
		if _, ok := a.requestPrincipal(r); !ok {
			writeErr(w, 401, "请先登录")
		} else {
			writeErr(w, 403, "需要管理员权限")
		}
		return
	}
	if !a.checkSecurityPersistence(w) {
		return
	}
	if r.Method == http.MethodDelete {
		writeJSON(w, 200, map[string]any{"ok": true})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "token": tok})
}

// ---------- middleware: auth + CORS + security headers ----------

func (a *App) allowedOrigin(origin, host string) bool {
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	if strings.EqualFold(u.Host, host) {
		return true
	}
	for _, o := range a.db.GetSecurity().AllowedOrigins {
		o = strings.TrimRight(strings.TrimSpace(o), "/")
		if o != "" && o != "*" && strings.EqualFold(o, origin) {
			return true
		}
	}
	return false
}

const contentSecurityPolicy = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob: http: https:; media-src 'self' blob: data:; connect-src 'self' blob: data:; frame-src http: https:; worker-src 'self' blob:; font-src 'self' data:; manifest-src 'self'; object-src 'none'; base-uri 'self'; form-action 'self'; frame-ancestors 'self'"

func (a *App) securityMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "SAMEORIGIN")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", contentSecurityPolicy)
		w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=(), usb=()")
		if a.requestHTTPS(r) {
			w.Header().Set("Strict-Transport-Security", "max-age=31536000")
		}
		if origin := r.Header.Get("Origin"); origin != "" && !a.allowedOrigin(origin, r.Host) {
			writeErr(w, 403, "跨域来源不被允许")
			return
		}
		if r.Method == http.MethodOptions {
			if origin := r.Header.Get("Origin"); origin != "" {
				w.Header().Add("Vary", "Origin")
				w.Header().Set("Access-Control-Allow-Origin", origin)
				w.Header().Set("Access-Control-Allow-Credentials", "true")
				w.Header().Set("Access-Control-Allow-Headers", "Content-Type, X-Device-Id, X-Auth-Token, Authorization")
				w.Header().Set("Access-Control-Allow-Methods", "GET, POST, DELETE, OPTIONS")
			}
			w.WriteHeader(204)
			return
		}
		p := r.URL.Path
		needsAuth := strings.HasPrefix(p, "/api/") || p == "/metrics"
		if needsAuth {
			public := p == "/api/auth/status" || p == "/api/auth/login" || p == "/api/auth/setup" || p == "/api/auth/signup" || p == "/api/auth/logout" || p == "/api/health"
			if !public {
				sec := a.authSecurity()
				principal, ok := authPrincipalWithSecurity(sec, r)
				if !ok {
					writeJSON(w, 401, map[string]any{"error": "需要登录后访问", "authRequired": true})
					return
				}
				if adminOnlyAPI(r) && !principal.IsAdmin {
					writeJSON(w, 403, map[string]any{"error": "需要管理员权限", "adminRequired": true})
					return
				}
				r = withAuthPrincipal(r, principal)
			}
		}
		next.ServeHTTP(w, r)
	})
}

// ---------- stream concurrency limiter ----------

func (a *App) maxStreamsLimit() int {
	sec := a.db.GetSecurity()
	if sec.MaxStreams <= 0 {
		return 64
	}
	return sec.MaxStreams
}

func (a *App) resetStreamLimiter(sec SecurityConfig) {
	n := sec.MaxStreams
	if n <= 0 {
		n = 64
	}
	a.streamMu.Lock()
	a.streamLimit = n
	a.streamMu.Unlock()
}

func (a *App) acquireStream() bool {
	a.streamMu.Lock()
	defer a.streamMu.Unlock()
	if a.streamLimit <= 0 {
		a.streamLimit = a.maxStreamsLimit()
	}
	if a.streamActive >= a.streamLimit {
		return false
	}
	a.streamActive++
	return true
}

func (a *App) releaseStream() {
	a.streamMu.Lock()
	defer a.streamMu.Unlock()
	if a.streamActive > 0 {
		a.streamActive--
	}
}

func (a *App) currentStreams() int {
	a.streamMu.Lock()
	defer a.streamMu.Unlock()
	return a.streamActive
}

// ---------- SSRF guard: validate resolved upstream IPs ----------

func isBlockedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsUnspecified() || ip.IsMulticast() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsInterfaceLocalMulticast() {
		return true
	}
	if v4 := ip.To4(); v4 != nil {
		// CGNAT 100.64.0.0/10, 0.0.0.0/8, benchmark 198.18/15, documentation ranges
		if v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127 {
			return true
		}
		if v4[0] == 0 {
			return true
		}
		if v4[0] == 198 && (v4[1] == 18 || v4[1] == 19) {
			return true
		}
	}
	return false
}

func (a *App) safeDialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	// If an environment proxy is configured, the dial target is the proxy itself;
	// trust it so local HTTP proxies (e.g. 127.0.0.1:7890) keep working.
	if prox, perr := http.ProxyFromEnvironment(&http.Request{URL: &url.URL{Scheme: "https", Host: addr}}); perr == nil && prox != nil && prox.Host != "" {
		if strings.EqualFold(prox.Host, addr) {
			return (&net.Dialer{Timeout: 8 * time.Second, KeepAlive: 30 * time.Second}).DialContext(ctx, network, addr)
		}
	}
	allowPrivate := a.db.GetSecurity().AllowPrivateUpstream
	if ip := net.ParseIP(host); ip != nil {
		if !allowPrivate && isBlockedIP(ip) {
			return nil, fmt.Errorf("已拦截内网/保留地址访问（可在安全设置中允许内网源站）")
		}
		return (&net.Dialer{Timeout: 8 * time.Second, KeepAlive: 30 * time.Second}).DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	var chosen net.IP
	for _, ipa := range ips {
		if allowPrivate || !isBlockedIP(ipa.IP) {
			chosen = ipa.IP
			break
		}
	}
	if chosen == nil {
		return nil, fmt.Errorf("目标域名解析到内网/保留地址，已拦截（可在安全设置中允许内网源站）")
	}
	return (&net.Dialer{Timeout: 8 * time.Second, KeepAlive: 30 * time.Second}).DialContext(ctx, network, net.JoinHostPort(chosen.String(), port))
}

// ---------- small helpers ----------

func decodeJSONBody(r *http.Request, v any, limit int64) error {
	defer r.Body.Close()
	b, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil {
		return err
	}
	if int64(len(b)) > limit {
		return fmt.Errorf("请求内容超过大小限制")
	}
	return json.Unmarshal(b, v)
}
