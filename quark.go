package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	qrcode "github.com/skip2/go-qrcode"
)

const (
	quarkDefaultWebBase     = "https://drive-pc.quark.cn/1/clouddrive"
	quarkDefaultShareBase   = "https://drive-h.quark.cn/1/clouddrive"
	quarkDefaultPlayBase    = "https://drive.quark.cn/1/clouddrive"
	quarkDefaultConfigBase  = "https://drive.quark.cn/1/clouddrive"
	quarkDefaultAccountBase = "https://pan.quark.cn"
	quarkDefaultCASBase     = "https://uop.quark.cn"
	quarkDefaultScanURL     = "https://su.quark.cn/4_eMHBJ"
	quarkDefaultPanSouURL   = "http://172.17.0.1:8897"

	quarkWebUA       = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	quarkDesktopUA   = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) quark-cloud-drive/2.5.20 Chrome/100.0.4896.160 Electron/18.3.5.4-b478491100 Safari/606.6 Channel/pckk_other_ch"
	quarkQRUA        = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	quarkQRClientID  = "532"
	quarkQRDuration  = 180 * time.Second
	quarkQRPollDelay = 2 * time.Second
)

var (
	errQuarkAuth        = errors.New("夸克登录已失效，请重新登录")
	errQuarkNotLoggedIn = errors.New("请先登录夸克网盘")

	quarkAuthCookieNames = []string{"__pus", "__puus", "__kp", "__kps", "__ktd", "__uid"}
	quarkAuthCookieSet   = map[string]bool{"__pus": true, "__puus": true, "__kp": true, "__kps": true, "__ktd": true, "__uid": true}

	quarkShareURLRe = regexp.MustCompile(`(?i)https?://pan\.quark\.cn/s/([A-Za-z0-9]+)`)
	quarkShareAltRe = regexp.MustCompile(`(?i)quark://share/([A-Za-z0-9]+)`)
	quarkPassRe     = regexp.MustCompile(`(?i)(?:密码|提取码|pwd|passcode)\s*[:：=]?\s*([A-Za-z0-9]{2,16})`)
	quarkFidRe      = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
)

type quarkAPIError struct {
	HTTPStatus int
	Status     int
	Code       int
	Message    string
}

func (e *quarkAPIError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return fmt.Sprintf("夸克接口错误（HTTP %d / status %d / code %d）", e.HTTPStatus, e.Status, e.Code)
}

type QuarkUser struct {
	Nickname      string `json:"nickname,omitempty"`
	Avatar        string `json:"avatar,omitempty"`
	MemberType    string `json:"memberType,omitempty"`
	TotalCapacity int64  `json:"totalCapacity"`
	UseCapacity   int64  `json:"useCapacity"`
}

type quarkSessionFile struct {
	Cookie     string    `json:"cookie"`
	User       QuarkUser `json:"user"`
	VerifiedAt time.Time `json:"verifiedAt"`
}

type quarkQRSession struct {
	mu        sync.Mutex
	id        string
	token     string
	client    *http.Client
	qrURL     string
	expiresAt time.Time
	nextPoll  time.Time
	inFlight  bool
}

type quarkState struct {
	app         *App
	account     string
	mu          sync.Mutex
	cookie      string
	user        QuarkUser
	verifiedAt  time.Time
	lastError   string
	qrSessions  map[string]*quarkQRSession
	client      *http.Client
	pansou      *http.Client
	webBase     string
	shareBase   string
	playBase    string
	configBase  string
	accountBase string
	casBase     string
	scanURL     string
	pansouURL   string
	now         func() time.Time
}

func newQuarkState(app *App) *quarkState {
	return newQuarkStateForUser(app, "local")
}

func newQuarkStateForUser(app *App, user string) *quarkState {
	user = strings.TrimSpace(user)
	if user == "" {
		user = "local"
	}
	tr := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           app.safeDialContext,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 20 * time.Second,
		MaxIdleConns:          16,
		IdleConnTimeout:       60 * time.Second,
	}
	pansouURL := strings.TrimSpace(os.Getenv("QQTV_PANSOU_URL"))
	if pansouURL == "" {
		pansouURL = quarkDefaultPanSouURL
	}
	q := &quarkState{
		app:         app,
		account:     user,
		qrSessions:  map[string]*quarkQRSession{},
		client:      &http.Client{Transport: tr, Timeout: 30 * time.Second},
		pansou:      &http.Client{Timeout: 35 * time.Second},
		webBase:     quarkDefaultWebBase,
		shareBase:   quarkDefaultShareBase,
		playBase:    quarkDefaultPlayBase,
		configBase:  quarkDefaultConfigBase,
		accountBase: quarkDefaultAccountBase,
		casBase:     quarkDefaultCASBase,
		scanURL:     quarkDefaultScanURL,
		pansouURL:   strings.TrimRight(pansouURL, "/"),
		now:         time.Now,
	}
	q.loadSession()
	return q
}

func (a *App) quarkService() *quarkState {
	return a.quarkServiceFor("local")
}

func (a *App) quarkServiceFor(user string) *quarkState {
	user = strings.TrimSpace(user)
	if user == "" {
		user = "local"
	}
	a.quarkMu.Lock()
	defer a.quarkMu.Unlock()
	if a.quarks == nil {
		a.quarks = map[string]*quarkState{}
	}
	if q := a.quarks[user]; q != nil {
		return q
	}
	q := newQuarkStateForUser(a, user)
	a.quarks[user] = q
	return q
}

func quarkSessionFileFor(root, user string) string {
	base := filepath.Join(root, "runtime", "quark")
	if user == "" || user == "local" {
		return filepath.Join(base, "session.json")
	}
	sum := sha256.Sum256([]byte("qqtv-quark|" + user))
	return filepath.Join(base, "users", hex.EncodeToString(sum[:8]), "session.json")
}

func (q *quarkState) sessionPath() string {
	return quarkSessionFileFor(q.app.root, q.account)
}

func (a *App) migrateLegacyQuarkSession() {
	sec := a.db.GetSecurity()
	if !securityHasUsers(sec) {
		return
	}
	admin := primaryAdminUsername(sec)
	if admin == "" {
		return
	}
	legacy := quarkSessionFileFor(a.root, "local")
	target := quarkSessionFileFor(a.root, admin)
	if legacy == target {
		return
	}
	b, err := os.ReadFile(legacy)
	if err != nil {
		return
	}
	if _, err := os.Stat(target); err == nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
		return
	}
	tmp, err := os.CreateTemp(filepath.Dir(target), ".migrate-*.tmp")
	if err != nil {
		return
	}
	tmpName := tmp.Name()
	ok := false
	if _, err := tmp.Write(b); err == nil {
		if err := tmp.Chmod(0600); err == nil {
			if err := tmp.Close(); err == nil {
				if err := os.Rename(tmpName, target); err == nil {
					ok = true
					_ = os.Remove(legacy)
				}
			}
		}
	}
	if !ok {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
}

func (q *quarkState) loadSession() {
	b, err := os.ReadFile(q.sessionPath())
	if err != nil {
		return
	}
	var sf quarkSessionFile
	if json.Unmarshal(b, &sf) == nil && strings.TrimSpace(sf.Cookie) != "" {
		q.cookie = strings.TrimSpace(sf.Cookie)
		q.user = sf.User
		q.verifiedAt = sf.VerifiedAt
	}
}

func (q *quarkState) saveLocked() error {
	if q.cookie == "" {
		return nil
	}
	dir := filepath.Dir(q.sessionPath())
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(quarkSessionFile{Cookie: q.cookie, User: q.user, VerifiedAt: q.verifiedAt}, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".session-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Chmod(0600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, q.sessionPath()); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

func (q *quarkState) clearSession(msg string) {
	q.mu.Lock()
	q.cookie = ""
	q.user = QuarkUser{}
	q.verifiedAt = time.Time{}
	q.lastError = msg
	q.qrSessions = map[string]*quarkQRSession{}
	_ = os.Remove(q.sessionPath())
	q.mu.Unlock()
}

func (a *App) removeQuarkState(user string) {
	user = strings.TrimSpace(user)
	if user == "" {
		user = "local"
	}
	a.quarkMu.Lock()
	q := a.quarks[user]
	delete(a.quarks, user)
	a.quarkMu.Unlock()
	if q != nil {
		q.clearSession("")
	}
}

func (q *quarkState) statusView() map[string]any {
	q.mu.Lock()
	loggedIn := q.cookie != ""
	user := q.user
	verified := q.verifiedAt
	lastErr := q.lastError
	q.mu.Unlock()
	verifiedAt := ""
	if !verified.IsZero() {
		verifiedAt = verified.UTC().Format(time.RFC3339)
	}
	return map[string]any{
		"ok":           true,
		"loggedIn":     loggedIn,
		"user":         user,
		"verifiedAt":   verifiedAt,
		"lastError":    lastErr,
		"pansouReady":  q.pansouURL != "",
		"pansouSource": "PanSou",
	}
}

func quarkStr(v any) string {
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x)
	case json.Number:
		return x.String()
	case float64:
		if x == float64(int64(x)) {
			return strconv.FormatInt(int64(x), 10)
		}
		return strconv.FormatFloat(x, 'f', -1, 64)
	case int:
		return strconv.Itoa(x)
	case int64:
		return strconv.FormatInt(x, 10)
	case bool:
		if x {
			return "true"
		}
		return "false"
	default:
		return ""
	}
}

func quarkInt64(v any) int64 {
	switch x := v.(type) {
	case json.Number:
		if n, err := x.Int64(); err == nil {
			return n
		}
		if f, err := x.Float64(); err == nil {
			return int64(f)
		}
	case float64:
		return int64(x)
	case int:
		return int64(x)
	case int64:
		return x
	case string:
		if n, err := strconv.ParseInt(strings.TrimSpace(x), 10, 64); err == nil {
			return n
		}
	}
	return 0
}

func (q *quarkState) currentCookie() string {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.cookie
}

func quarkParseCookie(raw string) map[string]string {
	out := map[string]string{}
	for _, part := range strings.Split(raw, ";") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		idx := strings.IndexByte(part, '=')
		if idx <= 0 {
			continue
		}
		name := strings.TrimSpace(part[:idx])
		value := strings.TrimSpace(part[idx+1:])
		if name != "" && value != "" {
			out[name] = value
		}
	}
	return out
}

func quarkFormatCookie(m map[string]string) string {
	parts := make([]string, 0, len(m))
	seen := map[string]bool{}
	for _, name := range quarkAuthCookieNames {
		if v := m[name]; v != "" {
			parts = append(parts, name+"="+v)
			seen[name] = true
		}
	}
	rest := make([]string, 0, len(m))
	for name, v := range m {
		if !seen[name] && v != "" {
			rest = append(rest, name+"="+v)
		}
	}
	sort.Strings(rest)
	parts = append(parts, rest...)
	return strings.Join(parts, "; ")
}

func quarkMergeCookie(raw string, resp *http.Response) string {
	if resp == nil || len(resp.Cookies()) == 0 {
		return raw
	}
	m := quarkParseCookie(raw)
	changed := false
	for _, c := range resp.Cookies() {
		if c.Name != "" && c.Value != "" && m[c.Name] != c.Value {
			m[c.Name] = c.Value
			changed = true
		}
	}
	if !changed {
		return raw
	}
	return quarkFormatCookie(m)
}

func quarkDefaultQuery(params url.Values) url.Values {
	q := url.Values{}
	for k, vals := range params {
		for _, v := range vals {
			q.Add(k, v)
		}
	}
	if q.Get("pr") == "" {
		q.Set("pr", "ucpro")
	}
	if q.Get("fr") == "" {
		q.Set("fr", "pc")
	}
	if _, ok := q["uc_param_str"]; !ok {
		q.Set("uc_param_str", "")
	}
	if q.Get("__t") == "" {
		q.Set("__t", strconv.FormatInt(time.Now().UnixMilli(), 10))
	}
	if q.Get("__dt") == "" {
		q.Set("__dt", "1000")
	}
	return q
}

func quarkBuildURL(rawURL string, params url.Values) (string, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", err
	}
	if params != nil {
		existing := u.Query()
		for k, vals := range params {
			existing.Del(k)
			for _, v := range vals {
				existing.Add(k, v)
			}
		}
		u.RawQuery = existing.Encode()
	}
	return u.String(), nil
}

func quarkDoJSON(ctx context.Context, client *http.Client, method, rawURL string, params url.Values, body any, cookie, ua, referer string) (map[string]any, string, *http.Response, error) {
	finalURL, err := quarkBuildURL(rawURL, params)
	if err != nil {
		return nil, cookie, nil, err
	}
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, cookie, nil, err
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, finalURL, reader)
	if err != nil {
		return nil, cookie, nil, err
	}
	if ua == "" {
		ua = quarkWebUA
	}
	req.Header.Set("Accept", "application/json, text/plain, */*")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9")
	req.Header.Set("User-Agent", ua)
	if referer == "" {
		referer = quarkDefaultAccountBase + "/"
	}
	req.Header.Set("Referer", referer)
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, cookie, nil, ctx.Err()
		}
		return nil, cookie, nil, fmt.Errorf("无法连接夸克服务：%w", err)
	}
	defer resp.Body.Close()
	merged := quarkMergeCookie(cookie, resp)
	data, readErr := io.ReadAll(io.LimitReader(resp.Body, 6<<20))
	if readErr != nil {
		return nil, merged, resp, fmt.Errorf("读取夸克响应失败：%w", readErr)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var env map[string]any
	if err := dec.Decode(&env); err != nil {
		if resp.StatusCode >= 400 {
			return nil, merged, resp, fmt.Errorf("夸克接口返回 HTTP %d", resp.StatusCode)
		}
		return nil, merged, resp, errors.New("夸克接口返回了无法识别的数据")
	}
	status := int(quarkInt64(env["status"]))
	codeVal, hasCode := env["code"]
	code := int(quarkInt64(codeVal))
	msg := quarkStr(env["message"])
	if resp.StatusCode == http.StatusUnauthorized || status == http.StatusUnauthorized || code == 31001 {
		return env, merged, resp, errQuarkAuth
	}
	if resp.StatusCode >= 400 || status >= 400 || (hasCode && codeVal != nil && code != 0) {
		if msg == "" {
			msg = fmt.Sprintf("夸克接口错误（HTTP %d / status %d / code %d）", resp.StatusCode, status, code)
		}
		return env, merged, resp, &quarkAPIError{HTTPStatus: resp.StatusCode, Status: status, Code: code, Message: msg}
	}
	return env, merged, resp, nil
}

func (q *quarkState) api(ctx context.Context, base, method, path string, params url.Values, body any, ua string) (map[string]any, error) {
	q.mu.Lock()
	cookie := q.cookie
	q.mu.Unlock()
	if cookie == "" {
		return nil, errQuarkNotLoggedIn
	}
	if ua == "" {
		ua = quarkWebUA
	}
	env, merged, _, err := quarkDoJSON(ctx, q.client, method, strings.TrimRight(base, "/")+path, quarkDefaultQuery(params), body, cookie, ua, q.accountBase+"/")
	if merged != "" && merged != cookie {
		q.mu.Lock()
		if q.cookie == cookie {
			q.cookie = merged
			_ = q.saveLocked()
		}
		q.mu.Unlock()
	}
	if errors.Is(err, errQuarkAuth) {
		q.mu.Lock()
		if q.cookie == cookie {
			q.cookie = ""
			q.user = QuarkUser{}
			q.verifiedAt = time.Time{}
			q.lastError = "夸克登录已失效，请重新登录"
			_ = os.Remove(q.sessionPath())
		}
		q.mu.Unlock()
	}
	return env, err
}

func quarkExtractUser(env map[string]any) QuarkUser {
	data, _ := env["data"].(map[string]any)
	if data == nil {
		return QuarkUser{}
	}
	u := QuarkUser{}
	pick := func(keys ...string) any {
		for _, k := range keys {
			if v, ok := data[k]; ok && v != nil && quarkStr(v) != "" {
				return v
			}
		}
		return nil
	}
	u.TotalCapacity = quarkInt64(pick("total_capacity", "totalCapacity", "capacity"))
	u.UseCapacity = quarkInt64(pick("use_capacity", "useCapacity", "used"))
	u.MemberType = quarkStr(pick("member_type", "memberType", "vip_type", "vipType", "level"))
	u.Nickname = quarkStr(pick("nickname", "nickName", "name", "username", "user_name"))
	u.Avatar = quarkStr(pick("avatar_uri", "avatarUri", "avatar", "avatar_url"))
	if nested, ok := data["member"].(map[string]any); ok {
		if u.TotalCapacity == 0 {
			u.TotalCapacity = quarkInt64(nested["total_capacity"])
		}
		if u.UseCapacity == 0 {
			u.UseCapacity = quarkInt64(nested["use_capacity"])
		}
		if u.MemberType == "" {
			u.MemberType = quarkStr(nested["member_type"])
		}
		if u.Nickname == "" {
			u.Nickname = quarkStr(nested["nickname"])
		}
	}
	return u
}

func (q *quarkState) fetchMemberRaw(ctx context.Context, client *http.Client, cookie string) (QuarkUser, string, error) {
	env, merged, _, err := quarkDoJSON(ctx, client, http.MethodGet, strings.TrimRight(q.webBase, "/")+"/member", quarkDefaultQuery(url.Values{
		"fetch_subscribe": {"false"}, "_ch": {"home"}, "fetch_identity": {"false"},
	}), nil, cookie, quarkWebUA, q.accountBase+"/")
	if err != nil {
		return QuarkUser{}, merged, err
	}
	if merged == "" {
		merged = cookie
	}
	return quarkExtractUser(env), merged, nil
}

func (q *quarkState) verifyCookieAndSave(ctx context.Context, client *http.Client, cookie string) (QuarkUser, error) {
	cookie = strings.TrimSpace(cookie)
	if cookie == "" {
		return QuarkUser{}, errQuarkAuth
	}
	parsed := quarkParseCookie(cookie)
	if parsed["__pus"] == "" && parsed["__puus"] == "" {
		return QuarkUser{}, errors.New("Cookie 中缺少 __pus 或 __puus 登录字段")
	}
	_, merged, _, err := quarkDoJSON(ctx, client, http.MethodGet, strings.TrimRight(q.webBase, "/")+"/file/sort", quarkDefaultQuery(url.Values{
		"pdir_fid": {"0"}, "_page": {"1"}, "_size": {"1"}, "_fetch_total": {"1"},
	}), nil, cookie, quarkWebUA, q.accountBase+"/")
	if err != nil {
		return QuarkUser{}, err
	}
	if merged == "" {
		merged = cookie
	}
	user, finalCookie, err := q.fetchMemberRaw(ctx, client, merged)
	if err != nil {
		return QuarkUser{}, err
	}
	q.mu.Lock()
	q.cookie = finalCookie
	q.user = user
	q.verifiedAt = q.now()
	q.lastError = ""
	saveErr := q.saveLocked()
	q.mu.Unlock()
	if saveErr != nil {
		return user, fmt.Errorf("登录成功但保存会话失败：%w", saveErr)
	}
	return user, nil
}

func (q *quarkState) refreshUser(ctx context.Context) error {
	q.mu.Lock()
	cookie := q.cookie
	q.mu.Unlock()
	if cookie == "" {
		return errQuarkNotLoggedIn
	}
	user, merged, err := q.fetchMemberRaw(ctx, q.client, cookie)
	if err != nil {
		if errors.Is(err, errQuarkAuth) {
			q.clearSession("夸克登录已失效，请重新登录")
		} else {
			q.mu.Lock()
			q.lastError = err.Error()
			q.mu.Unlock()
		}
		return err
	}
	q.mu.Lock()
	if q.cookie == cookie {
		q.cookie = merged
		q.user = user
		q.verifiedAt = q.now()
		q.lastError = ""
		_ = q.saveLocked()
	}
	q.mu.Unlock()
	return nil
}

// ---------- QR login (Quark CAS flow; protocol referenced from QuarkPan / AList) ----------

func quarkRandomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	return hex.EncodeToString(b)
}

func quarkUUID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return quarkRandomHex(16)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	h := hex.EncodeToString(b)
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}

func (q *quarkState) newQRClient() *http.Client {
	jar, _ := cookiejar.New(nil)
	var tr http.RoundTripper
	if q.client != nil {
		tr = q.client.Transport
	}
	return &http.Client{
		Jar:       jar,
		Timeout:   10 * time.Second,
		Transport: tr,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func quarkGetRaw(ctx context.Context, client *http.Client, rawURL string, params url.Values, headers map[string]string) (int, []byte, []*http.Cookie, error) {
	finalURL, err := quarkBuildURL(rawURL, params)
	if err != nil {
		return 0, nil, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, finalURL, nil)
	if err != nil {
		return 0, nil, nil, err
	}
	req.Header.Set("Accept", "application/json, text/plain, */*")
	for k, v := range headers {
		if strings.TrimSpace(v) != "" {
			req.Header.Set(k, v)
		}
	}
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return 0, nil, nil, ctx.Err()
		}
		return 0, nil, nil, errors.New("无法连接夸克服务")
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		if ctx.Err() != nil {
			return resp.StatusCode, nil, resp.Cookies(), ctx.Err()
		}
		return resp.StatusCode, nil, resp.Cookies(), errors.New("读取夸克响应失败")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp.StatusCode, body, resp.Cookies(), fmt.Errorf("夸克服务返回 HTTP %d", resp.StatusCode)
	}
	return resp.StatusCode, body, resp.Cookies(), nil
}

func (q *quarkState) quarkQRStart(ctx context.Context) (map[string]any, error) {
	client := q.newQRClient()
	headers := map[string]string{"User-Agent": quarkQRUA, "Origin": q.accountBase, "Referer": q.accountBase + "/", "Accept-Language": "zh-CN,zh;q=0.9"}

	// Open the login home page first so Quark issues the ctoken cookie needed
	// for the ticket exchange.
	homeReq, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(q.accountBase, "/")+"/", nil)
	if err != nil {
		return nil, err
	}
	for k, v := range headers {
		homeReq.Header.Set(k, v)
	}
	if homeResp, herr := client.Do(homeReq); herr == nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(homeResp.Body, 128<<10))
		_ = homeResp.Body.Close()
	}

	_, body, _, err := quarkGetRaw(ctx, client, strings.TrimRight(q.casBase, "/")+"/cas/ajax/getTokenForQrcodeLogin", url.Values{
		"client_id": {quarkQRClientID}, "v": {"1.2"}, "request_id": {quarkUUID()},
	}, headers)
	if err != nil {
		return nil, fmt.Errorf("获取夸克二维码失败：%w", err)
	}
	var tokenResp struct {
		Status int `json:"status"`
		Data   struct {
			Members struct {
				Token string `json:"token"`
			} `json:"members"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &tokenResp); err != nil || tokenResp.Status != 2000000 || tokenResp.Data.Members.Token == "" {
		return nil, errors.New("夸克二维码接口返回异常，请稍后重试")
	}
	token := tokenResp.Data.Members.Token
	scanQuery := url.Values{
		"token":        {token},
		"client_id":    {quarkQRClientID},
		"ssb":          {"weblogin"},
		"uc_param_str": {""},
		"uc_biz_str":   {"S:custom|OPT:SAREA@0|OPT:IMMERSIVE@1|OPT:BACK_BTN_STYLE@0"},
	}
	qrURL := q.scanURL + "?" + scanQuery.Encode()
	qrPNG, err := qrcode.Encode(qrURL, qrcode.Medium, 320)
	if err != nil {
		return nil, errors.New("生成夸克登录二维码失败")
	}
	now := q.now()
	sessionID := quarkRandomHex(16)
	sess := &quarkQRSession{
		id: sessionID, token: token, client: client, qrURL: qrURL,
		expiresAt: now.Add(quarkQRDuration), nextPoll: now.Add(quarkQRPollDelay),
	}
	q.mu.Lock()
	if q.qrSessions == nil {
		q.qrSessions = map[string]*quarkQRSession{}
	}
	for id, s := range q.qrSessions {
		if s == nil || !now.Before(s.expiresAt) {
			delete(q.qrSessions, id)
		}
	}
	if len(q.qrSessions) >= 8 {
		q.mu.Unlock()
		return nil, errors.New("登录请求过多，请稍后再试")
	}
	q.qrSessions[sessionID] = sess
	q.mu.Unlock()
	return map[string]any{
		"ok":        true,
		"sessionId": sessionID,
		"qrImage":   "data:image/png;base64," + base64.StdEncoding.EncodeToString(qrPNG),
		"expiresIn": int(quarkQRDuration / time.Second),
	}, nil
}

func (q *quarkState) quarkQRPoll(ctx context.Context, sessionID string) (string, map[string]any, error) {
	now := q.now()
	q.mu.Lock()
	sess := q.qrSessions[sessionID]
	if sess == nil || !now.Before(sess.expiresAt) {
		delete(q.qrSessions, sessionID)
		q.mu.Unlock()
		return "expired", nil, nil
	}
	q.mu.Unlock()

	sess.mu.Lock()
	if sess.inFlight || q.now().Before(sess.nextPoll) || sess.token == "" {
		sess.mu.Unlock()
		return "waiting", nil, nil
	}
	sess.inFlight = true
	sess.nextPoll = q.now().Add(quarkQRPollDelay)
	token := sess.token
	client := sess.client
	sess.mu.Unlock()

	finish := func() {
		sess.mu.Lock()
		sess.inFlight = false
		sess.mu.Unlock()
	}

	headers := map[string]string{"User-Agent": quarkQRUA, "Origin": q.accountBase, "Referer": q.accountBase + "/", "Accept-Language": "zh-CN,zh;q=0.9"}
	_, body, _, err := quarkGetRaw(ctx, client, strings.TrimRight(q.casBase, "/")+"/cas/ajax/getServiceTicketByQrcodeToken", url.Values{
		"client_id": {quarkQRClientID}, "v": {"1.2"}, "token": {token}, "request_id": {quarkUUID()},
	}, headers)
	if err != nil {
		finish()
		if ctx.Err() != nil {
			return "", nil, ctx.Err()
		}
		return "waiting", nil, err
	}
	var result struct {
		Status int `json:"status"`
		Data   struct {
			Members struct {
				Ticket string `json:"service_ticket"`
			} `json:"members"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		finish()
		return "", nil, errors.New("夸克登录查询返回异常")
	}
	switch result.Status {
	case 50004001:
		finish()
		return "waiting", nil, nil
	case 50004002:
		finish()
		q.removeQRSession(sessionID)
		return "expired", nil, nil
	case 2000000:
		sess.mu.Lock()
		if sess.token == token {
			sess.token = ""
		}
		sess.mu.Unlock()
		if result.Data.Members.Ticket == "" {
			finish()
			q.removeQRSession(sessionID)
			return "", nil, errors.New("夸克未返回登录票据，请刷新二维码")
		}
		user, err := q.exchangeQRTicket(ctx, client, result.Data.Members.Ticket)
		finish()
		q.removeQRSession(sessionID)
		if err != nil {
			return "", nil, err
		}
		return "authorized", map[string]any{"user": user, "statusView": q.statusView()}, nil
	case 50004003, 50004004:
		finish()
		q.removeQRSession(sessionID)
		return "", nil, errors.New("夸克扫码登录已取消或失败，请刷新二维码")
	default:
		finish()
		if result.Status == 50001 {
			return "waiting", nil, errors.New("夸克登录服务暂时不可用")
		}
		q.removeQRSession(sessionID)
		return "", nil, fmt.Errorf("夸克登录查询失败（状态 %d）", result.Status)
	}
}

func (q *quarkState) removeQRSession(id string) {
	q.mu.Lock()
	delete(q.qrSessions, id)
	q.mu.Unlock()
}

func (q *quarkState) exchangeQRTicket(ctx context.Context, client *http.Client, ticket string) (QuarkUser, error) {
	accountURL, _ := url.Parse(q.accountBase + "/")
	var ctoken string
	if client.Jar != nil {
		for _, ck := range client.Jar.Cookies(accountURL) {
			if ck.Name == "ctoken" {
				ctoken = ck.Value
				break
			}
		}
	}
	exClient := *client
	if tr, ok := exClient.Transport.(*http.Transport); ok && tr != nil {
		clone := tr.Clone()
		clone.DisableKeepAlives = true
		defer clone.CloseIdleConnections()
		exClient.Transport = clone
	}
	headers := map[string]string{"User-Agent": quarkQRUA, "Origin": q.accountBase, "Referer": q.accountBase + "/", "Accept-Language": "zh-CN,zh;q=0.9"}
	if ctoken != "" {
		headers["X-CSRF-Token"] = ctoken
	}
	_, body, _, err := quarkGetRaw(ctx, &exClient, q.accountBase+"/account/info", url.Values{"st": {ticket}, "lw": {"scan"}}, headers)
	if err != nil {
		return QuarkUser{}, fmt.Errorf("获取夸克登录凭证失败：%w", err)
	}
	var info struct {
		Success bool   `json:"success"`
		Code    string `json:"code"`
	}
	if err := json.Unmarshal(body, &info); err != nil {
		return QuarkUser{}, errors.New("夸克登录凭证响应无效，请刷新二维码")
	}
	if !info.Success {
		if info.Code == "AUTH_ERROR:50051" {
			return QuarkUser{}, errors.New("夸克登录票据已失效，请刷新二维码")
		}
		return QuarkUser{}, errors.New("夸克拒绝签发登录凭证，请刷新二维码")
	}
	auth := map[string]string{}
	if client.Jar != nil {
		for _, ck := range client.Jar.Cookies(accountURL) {
			if quarkAuthCookieSet[ck.Name] && ck.Value != "" {
				auth[ck.Name] = ck.Value
			}
		}
	}
	if auth["__puus"] == "" {
		if auth["__pus"] == "" {
			return QuarkUser{}, errors.New("扫码已确认，但夸克账号接口没有返回登录 Cookie")
		}
		steps := []struct {
			endpoint string
			query    url.Values
			ua       string
		}{
			{strings.TrimRight(q.configBase, "/") + "/config", url.Values{"pr": {"ucpro"}, "fr": {"pc"}}, quarkWebUA},
			{strings.TrimRight(q.webBase, "/") + "/file/sort", url.Values{"pr": {"ucpro"}, "fr": {"pc"}, "uc_param_str": {""}, "pdir_fid": {"0"}, "_page": {"1"}, "_size": {"50"}, "_fetch_total": {"1"}}, quarkWebUA},
		}
		noJarClient := exClient
		noJarClient.Jar = nil
		for _, step := range steps {
			stepHeaders := map[string]string{
				"User-Agent": step.ua,
				"Referer":    q.accountBase + "/",
				"Cookie":     quarkFormatCookie(auth),
			}
			_, _, cookies, stepErr := quarkGetRaw(ctx, &noJarClient, step.endpoint, step.query, stepHeaders)
			if stepErr != nil {
				continue
			}
			for _, ck := range cookies {
				if quarkAuthCookieSet[ck.Name] && ck.Value != "" {
					auth[ck.Name] = ck.Value
				}
			}
			if auth["__puus"] != "" {
				break
			}
		}
	}
	cookieStr := quarkFormatCookie(auth)
	if quarkParseCookie(cookieStr)["__puus"] == "" && quarkParseCookie(cookieStr)["__pus"] == "" {
		return QuarkUser{}, errors.New("扫码已确认，但未取得有效的夸克登录 Cookie，请重新扫码")
	}
	user, err := q.verifyCookieAndSave(ctx, q.client, cookieStr)
	if err != nil {
		return QuarkUser{}, fmt.Errorf("扫码成功但验证夸克凭证失败：%w", err)
	}
	log.Printf("quark login: QR authorized, cookie saved")
	return user, nil
}

// ---------- HTTP handlers ----------

func (a *App) writeQuarkErr(w http.ResponseWriter, err error) {
	if err != nil {
		log.Printf("quark api error: %v", err)
	}
	if errors.Is(err, errQuarkAuth) || errors.Is(err, errQuarkNotLoggedIn) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error(), "quarkAuthRequired": true})
		return
	}
	var apiErr *quarkAPIError
	if errors.As(err, &apiErr) {
		writeErr(w, http.StatusBadRequest, apiErr.Error())
		return
	}
	if errors.Is(err, context.DeadlineExceeded) {
		writeErr(w, http.StatusGatewayTimeout, "夸克请求超时，请稍后重试")
		return
	}
	writeErr(w, http.StatusBadGateway, err.Error())
}

func (a *App) handleQuarkStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "仅支持 GET")
		return
	}
	q := a.quarkServiceFor(a.quarkUsername(r))
	refreshing := r.URL.Query().Get("refresh") == "1"
	q.mu.Lock()
	logged := q.cookie != ""
	verified := q.verifiedAt
	q.mu.Unlock()
	if logged && (refreshing || verified.IsZero() || time.Since(verified) > 30*time.Second) {
		ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
		_ = q.refreshUser(ctx)
		cancel()
	}
	writeJSON(w, http.StatusOK, q.statusView())
}

func (a *App) handleQuarkQRStart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "仅支持 POST")
		return
	}
	q := a.quarkServiceFor(a.quarkUsername(r))
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	res, err := q.quarkQRStart(ctx)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (a *App) handleQuarkQRPoll(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "仅支持 POST")
		return
	}
	var body struct {
		SessionID string `json:"sessionId"`
	}
	if err := decodeJSONBody(r, &body, 1<<14); err != nil || strings.TrimSpace(body.SessionID) == "" {
		writeErr(w, http.StatusBadRequest, "缺少扫码会话")
		return
	}
	q := a.quarkServiceFor(a.quarkUsername(r))
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	status, data, err := q.quarkQRPoll(ctx, strings.TrimSpace(body.SessionID))
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "status": status, "error": err.Error()})
		return
	}
	out := map[string]any{"ok": true, "status": status}
	if data != nil {
		for k, v := range data {
			out[k] = v
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *App) handleQuarkCookie(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "仅支持 POST")
		return
	}
	var body struct {
		Cookie string `json:"cookie"`
	}
	if err := decodeJSONBody(r, &body, 1<<16); err != nil {
		writeErr(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	cookie := strings.TrimSpace(body.Cookie)
	cookie = strings.ReplaceAll(strings.ReplaceAll(cookie, "\r", ""), "\n", "")
	if cookie == "" {
		writeErr(w, http.StatusBadRequest, "请粘贴夸克网页版 Cookie")
		return
	}
	if len(cookie) > 16384 {
		writeErr(w, http.StatusBadRequest, "Cookie 内容过长")
		return
	}
	q := a.quarkServiceFor(a.quarkUsername(r))
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	user, err := q.verifyCookieAndSave(ctx, q.client, cookie)
	if err != nil {
		if errors.Is(err, errQuarkAuth) {
			writeErr(w, http.StatusBadRequest, "Cookie 无效或已过期，请重新登录夸克后复制最新 Cookie")
			return
		}
		var apiErr *quarkAPIError
		if errors.As(err, &apiErr) {
			writeErr(w, http.StatusBadRequest, "Cookie 验证失败："+apiErr.Error())
			return
		}
		writeErr(w, http.StatusBadGateway, "Cookie 验证失败："+err.Error())
		return
	}
	log.Printf("quark login: cookie saved (capacity %d/%d)", user.UseCapacity, user.TotalCapacity)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "user": user, "status": q.statusView()})
}

func (a *App) handleQuarkLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost && r.Method != http.MethodDelete {
		writeErr(w, http.StatusMethodNotAllowed, "仅支持 POST / DELETE")
		return
	}
	a.quarkServiceFor(a.quarkUsername(r)).clearSession("")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// ---------- PanSou resource search ----------

type quarkResourceItem struct {
	URL      string `json:"url"`
	Password string `json:"password,omitempty"`
	Note     string `json:"note"`
	Source   string `json:"source,omitempty"`
	Datetime string `json:"datetime,omitempty"`
}

func parseQuarkShareURL(raw string) (pwdID, passcode string, ok bool) {
	raw = strings.TrimSpace(raw)
	var m []string
	if mm := quarkShareURLRe.FindStringSubmatch(raw); len(mm) >= 2 {
		m = mm
	} else if mm := quarkShareAltRe.FindStringSubmatch(raw); len(mm) >= 2 {
		m = mm
	} else {
		return "", "", false
	}
	pwdID = m[1]
	if pm := quarkPassRe.FindStringSubmatch(raw); len(pm) >= 2 {
		passcode = pm[1]
	}
	return pwdID, passcode, true
}

func (q *quarkState) searchPanSou(ctx context.Context, keyword string, refresh bool) ([]quarkResourceItem, error) {
	if q.pansouURL == "" {
		return nil, errors.New("未配置 PanSou 资源搜索服务")
	}
	body := map[string]any{"kw": keyword, "res": "merge", "src": "all", "cloud_types": []string{"quark"}}
	if refresh {
		body["refresh"] = true
	}
	rawBody, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, q.pansouURL+"/api/search", bytes.NewReader(rawBody))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := q.pansou.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, errors.New("资源搜索请求超时，请稍后重试")
		}
		return nil, fmt.Errorf("资源搜索服务不可用：%w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, errors.New("读取资源搜索结果失败")
	}
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("资源搜索服务返回 HTTP %d", resp.StatusCode)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var env map[string]any
	if err := dec.Decode(&env); err != nil {
		return nil, errors.New("资源搜索服务返回了无法识别的数据")
	}
	root := env
	if codeVal, ok := env["code"]; ok && codeVal != nil {
		if quarkInt64(codeVal) != 0 {
			msg := quarkStr(env["message"])
			if msg == "" {
				msg = "资源搜索失败"
			}
			return nil, errors.New(msg)
		}
		if d, ok := env["data"].(map[string]any); ok {
			root = d
		}
	}
	merged, _ := root["merged_by_type"].(map[string]any)
	arr, _ := merged["quark"].([]any)
	items := make([]quarkResourceItem, 0, len(arr))
	seen := map[string]bool{}
	for _, raw := range arr {
		m, _ := raw.(map[string]any)
		if m == nil {
			continue
		}
		link := strings.TrimSpace(quarkStr(m["url"]))
		if _, _, ok := parseQuarkShareURL(link); !ok {
			continue
		}
		key := strings.ToLower(link)
		if seen[key] {
			continue
		}
		seen[key] = true
		note := html.UnescapeString(quarkStr(m["note"]))
		if note == "" {
			note = html.UnescapeString(quarkStr(m["title"]))
		}
		items = append(items, quarkResourceItem{
			URL:      link,
			Password: strings.TrimSpace(quarkStr(m["password"])),
			Note:     note,
			Source:   quarkStr(m["source"]),
			Datetime: quarkStr(m["datetime"]),
		})
		if len(items) >= 100 {
			break
		}
	}
	return items, nil
}

func (a *App) handleQuarkResources(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "仅支持 GET")
		return
	}
	keyword := strings.TrimSpace(r.URL.Query().Get("q"))
	if keyword == "" {
		writeErr(w, http.StatusBadRequest, "请输入搜索关键词")
		return
	}
	if len([]rune(keyword)) > 80 {
		writeErr(w, http.StatusBadRequest, "搜索关键词过长")
		return
	}
	refresh := r.URL.Query().Get("refresh") == "1"
	q := a.quarkServiceFor(a.quarkUsername(r))
	ctx, cancel := context.WithTimeout(r.Context(), 32*time.Second)
	defer cancel()
	items, err := q.searchPanSou(ctx, keyword, refresh)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "query": keyword, "total": len(items), "items": items})
}

// ---------- Share resolve & save ----------

func quarkIsFolderFields(m map[string]any) bool {
	folder := false
	if v, ok := m["file"]; ok {
		if b, ok := v.(bool); ok {
			folder = !b
		}
	}
	if v, ok := m["file_type"]; ok && v != nil {
		ft := quarkInt64(v)
		if ft == 0 {
			folder = true
		} else if ft == 1 {
			folder = false
		}
	}
	return folder
}

func quarkUpdatedISO(m map[string]any) string {
	ts := quarkInt64(m["updated_at"])
	if ts == 0 {
		ts = quarkInt64(m["l_updated_at"])
	}
	if ts == 0 {
		ts = quarkInt64(m["created_at"])
	}
	if ts <= 0 {
		return ""
	}
	if ts < 1e12 {
		ts *= 1000
	}
	return time.UnixMilli(ts).UTC().Format(time.RFC3339)
}

func quarkIsVideoName(name string) bool {
	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(name)))
	switch ext {
	case ".mp4", ".m4v", ".mov", ".webm", ".mkv", ".avi", ".ts", ".m2ts", ".flv", ".wmv", ".m3u8", ".mpg", ".mpeg":
		return true
	default:
		return false
	}
}

func (a *App) handleQuarkShareResolve(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "仅支持 POST")
		return
	}
	var body struct {
		URL      string `json:"url"`
		Password string `json:"password"`
		PdirFid  string `json:"pdirFid"`
	}
	if err := decodeJSONBody(r, &body, 1<<16); err != nil {
		writeErr(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	pwdID, autoPass, ok := parseQuarkShareURL(body.URL)
	if !ok {
		// Allow a bare share id as well.
		raw := strings.TrimSpace(body.URL)
		if quarkFidRe.MatchString(raw) && !strings.ContainsAny(raw, " /:") {
			pwdID, ok = raw, true
		}
	}
	if !ok {
		writeErr(w, http.StatusBadRequest, "无法识别的夸克分享链接")
		return
	}
	passcode := strings.TrimSpace(body.Password)
	if passcode == "" {
		passcode = autoPass
	}
	if len(passcode) > 16 {
		writeErr(w, http.StatusBadRequest, "提取码过长")
		return
	}
	pdirFid := strings.TrimSpace(body.PdirFid)
	if pdirFid == "" {
		pdirFid = "0"
	}
	if !quarkFidRe.MatchString(pdirFid) {
		writeErr(w, http.StatusBadRequest, "目录 ID 无效")
		return
	}
	q := a.quarkServiceFor(a.quarkUsername(r))
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	env, err := q.api(ctx, q.shareBase, http.MethodPost, "/share/sharepage/token", url.Values{"__dt": {"994"}}, map[string]any{
		"pwd_id": pwdID, "passcode": passcode,
	}, quarkWebUA)
	if err != nil {
		a.writeQuarkErr(w, err)
		return
	}
	data, _ := env["data"].(map[string]any)
	stoken := quarkStr(data["stoken"])
	if stoken == "" {
		writeErr(w, http.StatusBadRequest, "分享不存在、已失效或提取码错误")
		return
	}
	detailParams := url.Values{
		"pwd_id": {pwdID}, "stoken": {stoken}, "pdir_fid": {pdirFid}, "force": {"0"},
		"_page": {"1"}, "_size": {"100"}, "_fetch_banner": {"1"}, "_fetch_share": {"1"}, "_fetch_total": {"1"},
		"_sort": {"file_type:asc,updated_at:desc"}, "__dt": {"1589"},
	}
	denv, err := q.api(ctx, q.shareBase, http.MethodGet, "/share/sharepage/detail", detailParams, nil, quarkWebUA)
	if err != nil {
		a.writeQuarkErr(w, err)
		return
	}
	ddata, _ := denv["data"].(map[string]any)
	rawList, _ := ddata["list"].([]any)
	files := make([]map[string]any, 0, len(rawList))
	for _, raw := range rawList {
		m, _ := raw.(map[string]any)
		if m == nil {
			continue
		}
		fid := quarkStr(m["fid"])
		if fid == "" {
			continue
		}
		name := html.UnescapeString(quarkStr(m["file_name"]))
		if name == "" {
			name = html.UnescapeString(quarkStr(m["name"]))
		}
		folder := quarkIsFolderFields(m)
		files = append(files, map[string]any{
			"fid":       fid,
			"name":      name,
			"folder":    folder,
			"size":      quarkInt64(m["size"]),
			"category":  int(quarkInt64(m["category"])),
			"fidToken":  quarkStr(m["share_fid_token"]),
			"updatedAt": quarkUpdatedISO(m),
			"playable":  !folder && quarkIsVideoName(name),
		})
	}
	share, _ := ddata["share"].(map[string]any)
	shareInfo := map[string]any{}
	if share != nil {
		for _, k := range []string{"title", "size", "file_num", "share_type", "expired_type", "expired_at"} {
			if v, ok := share[k]; ok {
				shareInfo[k] = v
			}
		}
	}
	meta, _ := denv["metadata"].(map[string]any)
	total := 0
	if meta != nil {
		total = int(quarkInt64(meta["_total"]))
	}
	if total == 0 {
		total = len(files)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "pwdId": pwdID, "stoken": stoken, "passcode": passcode,
		"pdirFid": pdirFid, "share": shareInfo, "files": files, "total": total,
	})
}

func (a *App) handleQuarkShareSave(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "仅支持 POST")
		return
	}
	var body struct {
		PwdID     string `json:"pwdId"`
		Stoken    string `json:"stoken"`
		ToPdirFid string `json:"toPdirFid"`
		Files     []struct {
			Fid      string `json:"fid"`
			FidToken string `json:"fidToken"`
		} `json:"files"`
	}
	if err := decodeJSONBody(r, &body, 1<<20); err != nil {
		writeErr(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	pwdID := strings.TrimSpace(body.PwdID)
	stoken := strings.TrimSpace(body.Stoken)
	if !quarkFidRe.MatchString(pwdID) || stoken == "" || len(stoken) > 1024 {
		writeErr(w, http.StatusBadRequest, "分享凭证无效，请重新解析分享链接")
		return
	}
	if len(body.Files) == 0 {
		writeErr(w, http.StatusBadRequest, "请选择要转存的文件")
		return
	}
	if len(body.Files) > 100 {
		body.Files = body.Files[:100]
	}
	target := strings.TrimSpace(body.ToPdirFid)
	if target == "" {
		target = "0"
	}
	if !quarkFidRe.MatchString(target) {
		writeErr(w, http.StatusBadRequest, "目标文件夹 ID 无效")
		return
	}
	fids := make([]string, 0, len(body.Files))
	tokens := make([]string, 0, len(body.Files))
	for _, f := range body.Files {
		fid := strings.TrimSpace(f.Fid)
		tok := strings.TrimSpace(f.FidToken)
		if fid == "" {
			continue
		}
		fids = append(fids, fid)
		tokens = append(tokens, tok)
	}
	if len(fids) == 0 {
		writeErr(w, http.StatusBadRequest, "所选文件缺少有效 ID")
		return
	}
	q := a.quarkServiceFor(a.quarkUsername(r))
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	env, err := q.api(ctx, q.shareBase, http.MethodPost, "/share/sharepage/save", url.Values{"__dt": {"208097"}}, map[string]any{
		"fid_list": fids, "fid_token_list": tokens, "to_pdir_fid": target,
		"pwd_id": pwdID, "stoken": stoken, "pdir_fid": "0", "scene": "link",
	}, quarkWebUA)
	if err != nil {
		a.writeQuarkErr(w, err)
		return
	}
	data, _ := env["data"].(map[string]any)
	taskID := quarkStr(data["task_id"])
	finished := taskID == ""
	taskMsg := ""
	if taskID != "" {
		for i := 0; i < 12; i++ {
			time.Sleep(450 * time.Millisecond)
			tenv, terr := q.api(ctx, q.webBase, http.MethodGet, "/task", url.Values{
				"task_id": {taskID}, "retry_index": {strconv.Itoa(i)},
			}, nil, quarkWebUA)
			if terr != nil {
				if errors.Is(terr, errQuarkAuth) {
					a.writeQuarkErr(w, terr)
					return
				}
				continue
			}
			tdata, _ := tenv["data"].(map[string]any)
			st := int(quarkInt64(tdata["status"]))
			if st == 2 {
				finished = true
				break
			}
			if st == 3 {
				taskMsg = quarkStr(tdata["message"])
				if taskMsg == "" {
					taskMsg = "转存任务失败"
				}
				writeErr(w, http.StatusBadRequest, taskMsg)
				return
			}
		}
	}
	msg := "已转存到夸克网盘"
	if !finished {
		msg = "已提交转存任务，稍后可在「我的夸克」刷新查看"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "saved": true, "finished": finished, "taskId": taskID,
		"toPdirFid": target, "message": msg,
	})
}

// ---------- Own drive files ----------

func (a *App) handleQuarkFiles(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "仅支持 GET")
		return
	}
	dir := strings.TrimSpace(r.URL.Query().Get("dir"))
	if dir == "" {
		dir = "0"
	}
	if !quarkFidRe.MatchString(dir) {
		writeErr(w, http.StatusBadRequest, "目录 ID 无效")
		return
	}
	keyword := strings.TrimSpace(r.URL.Query().Get("q"))
	page := int(quarkInt64(r.URL.Query().Get("page")))
	if page < 1 {
		page = 1
	}
	size := int(quarkInt64(r.URL.Query().Get("size")))
	if size <= 0 {
		size = 100
	}
	if size > 100 {
		size = 100
	}
	q := a.quarkServiceFor(a.quarkUsername(r))
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	var env map[string]any
	var err error
	if keyword != "" {
		if len([]rune(keyword)) > 80 {
			writeErr(w, http.StatusBadRequest, "搜索关键词过长")
			return
		}
		env, err = q.api(ctx, q.webBase, http.MethodGet, "/file/search", url.Values{
			"q": {keyword}, "_page": {strconv.Itoa(page)}, "_size": {strconv.Itoa(size)},
			"_fetch_total": {"1"}, "_sort": {"file_type:desc,updated_at:desc"}, "_is_hl": {"1"},
		}, nil, quarkWebUA)
	} else {
		env, err = q.api(ctx, q.webBase, http.MethodGet, "/file/sort", url.Values{
			"pdir_fid": {dir}, "_page": {strconv.Itoa(page)}, "_size": {strconv.Itoa(size)},
			"_fetch_total": {"1"}, "_fetch_sub_dirs": {"1"}, "_sort": {"file_type:asc,updated_at:desc"},
		}, nil, quarkWebUA)
	}
	if err != nil {
		a.writeQuarkErr(w, err)
		return
	}
	data, _ := env["data"].(map[string]any)
	rawList, _ := data["list"].([]any)
	items := make([]map[string]any, 0, len(rawList))
	for _, raw := range rawList {
		m, _ := raw.(map[string]any)
		if m == nil {
			continue
		}
		fid := quarkStr(m["fid"])
		if fid == "" {
			continue
		}
		name := html.UnescapeString(quarkStr(m["file_name"]))
		if name == "" {
			name = html.UnescapeString(quarkStr(m["name"]))
		}
		folder := quarkIsFolderFields(m)
		items = append(items, map[string]any{
			"fid": fid, "name": name, "folder": folder, "size": quarkInt64(m["size"]),
			"category": int(quarkInt64(m["category"])), "updatedAt": quarkUpdatedISO(m),
			"thumbnail": quarkStr(m["thumbnail"]),
			"playable":  !folder && quarkIsVideoName(name),
		})
	}
	total := len(items)
	if meta, ok := env["metadata"].(map[string]any); ok {
		if t := int(quarkInt64(meta["_total"])); t > 0 {
			total = t
		}
	} else if t := int(quarkInt64(data["total"])); t > 0 {
		total = t
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "dir": dir, "query": keyword, "page": page, "size": size, "total": total, "items": items})
}

func (a *App) handleQuarkFolders(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "仅支持 GET")
		return
	}
	parent := strings.TrimSpace(r.URL.Query().Get("parent"))
	if parent == "" {
		parent = "0"
	}
	if !quarkFidRe.MatchString(parent) {
		writeErr(w, http.StatusBadRequest, "目录 ID 无效")
		return
	}
	q := a.quarkServiceFor(a.quarkUsername(r))
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	env, err := q.api(ctx, q.webBase, http.MethodGet, "/file/sort", url.Values{
		"pdir_fid": {parent}, "_page": {"1"}, "_size": {"100"}, "_fetch_total": {"1"},
		"_fetch_sub_dirs": {"1"}, "_sort": {"file_type:asc,updated_at:desc"},
	}, nil, quarkWebUA)
	if err != nil {
		a.writeQuarkErr(w, err)
		return
	}
	data, _ := env["data"].(map[string]any)
	rawList, _ := data["list"].([]any)
	folders := make([]map[string]any, 0, len(rawList))
	for _, raw := range rawList {
		m, _ := raw.(map[string]any)
		if m == nil || !quarkIsFolderFields(m) {
			continue
		}
		fid := quarkStr(m["fid"])
		if fid == "" {
			continue
		}
		folders = append(folders, map[string]any{"fid": fid, "name": html.UnescapeString(quarkStr(m["file_name"]))})
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "parent": parent, "folders": folders})
}

// ---------- Playback ----------

func (a *App) handleQuarkPlay(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "仅支持 POST")
		return
	}
	var body struct {
		Fid  string `json:"fid"`
		Name string `json:"name"`
	}
	if err := decodeJSONBody(r, &body, 1<<14); err != nil {
		writeErr(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	fid := strings.TrimSpace(body.Fid)
	if !quarkFidRe.MatchString(fid) {
		writeErr(w, http.StatusBadRequest, "文件 ID 无效")
		return
	}
	name := html.UnescapeString(strings.TrimSpace(body.Name))
	q := a.quarkServiceFor(a.quarkUsername(r))
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()

	// Best-effort metadata lookup for a friendly title and to confirm the file exists.
	if env, err := q.api(ctx, q.webBase, http.MethodGet, "/file", url.Values{"fids": {fid}}, nil, quarkWebUA); err == nil {
		if data, ok := env["data"].(map[string]any); ok {
			if list, ok := data["list"].([]any); ok && len(list) > 0 {
				if m, ok := list[0].(map[string]any); ok {
					if n := html.UnescapeString(quarkStr(m["file_name"])); n != "" && name == "" {
						name = n
					}
				}
			}
		}
	} else if errors.Is(err, errQuarkAuth) || errors.Is(err, errQuarkNotLoggedIn) {
		a.writeQuarkErr(w, err)
		return
	}
	if name == "" {
		name = "夸克视频"
	}

	var playURL, resolution, stream string
	var downloadErr, hlsErr error
	tryDownload := func() bool {
		env, err := q.api(ctx, q.webBase, http.MethodPost, "/file/download", url.Values{
			"sys": {"win32"}, "ve": {"2.5.56"}, "ut": {""}, "guid": {""},
		}, map[string]any{"fids": []string{fid}}, quarkDesktopUA)
		if err != nil {
			downloadErr = err
			return errors.Is(err, errQuarkAuth) || errors.Is(err, errQuarkNotLoggedIn)
		}
		dataList, _ := env["data"].([]any)
		if len(dataList) > 0 {
			if m, ok := dataList[0].(map[string]any); ok {
				playURL = strings.TrimSpace(quarkStr(m["download_url"]))
				if name == "夸克视频" {
					if n := html.UnescapeString(quarkStr(m["file_name"])); n != "" {
						name = n
					}
				}
			}
		}
		if playURL == "" {
			downloadErr = errors.New("夸克未返回下载直链")
			return false
		}
		stream = "download"
		return false
	}
	tryHLS := func() bool {
		u, res, err := q.quarkPlayHLS(ctx, fid)
		if err != nil {
			hlsErr = err
			return errors.Is(err, errQuarkAuth) || errors.Is(err, errQuarkNotLoggedIn)
		}
		playURL, resolution, stream = u, res, "transcode"
		return false
	}
	ext := strings.ToLower(filepath.Ext(name))
	preferHLS := ext != "" && ext != ".mp4" && ext != ".m4v" && ext != ".mov" && ext != ".webm"
	authFailed := false
	if preferHLS {
		authFailed = tryHLS()
		if !authFailed && playURL == "" {
			authFailed = tryDownload()
		}
	} else {
		authFailed = tryDownload()
		if !authFailed && playURL == "" {
			authFailed = tryHLS()
		}
	}
	if authFailed {
		a.writeQuarkErr(w, errQuarkAuth)
		return
	}
	if playURL == "" {
		// Pick the most useful error: a specific HLS error (e.g. not video)
		// or the download failure (e.g. 23018 size limit).
		if hlsErr != nil {
			var hlsAPI *quarkAPIError
			if errors.As(hlsErr, &hlsAPI) && quarkPlayErrorMessage(hlsAPI.Code) != "" {
				a.writeQuarkErr(w, hlsErr)
				return
			}
		}
		if downloadErr != nil {
			var dlAPI *quarkAPIError
			if errors.As(downloadErr, &dlAPI) && dlAPI.Code == 23018 {
				writeErr(w, http.StatusBadRequest, "该文件超过夸克下载大小限制且云端转码不可用；大视频请稍后重试或使用夸克客户端")
				return
			}
			a.writeQuarkErr(w, downloadErr)
			return
		}
		if hlsErr != nil {
			a.writeQuarkErr(w, hlsErr)
			return
		}
		writeErr(w, http.StatusBadGateway, "夸克未返回可播放地址")
		return
	}
	kind := "mp4"
	lowerURL := strings.ToLower(playURL)
	if strings.Contains(lowerURL, ".m3u8") || strings.Contains(lowerURL, "m3u8") {
		kind = "hls"
	}
	if u, err := url.Parse(playURL); err == nil && strings.EqualFold(filepath.Ext(u.Path), ".m3u8") {
		kind = "hls"
	}
	cookie := q.currentCookie()
	if cookie == "" {
		a.writeQuarkErr(w, errQuarkNotLoggedIn)
		return
	}
	headers := map[string]string{
		"Cookie":     cookie,
		"User-Agent": quarkDesktopUA,
		"Referer":    q.accountBase + "/",
	}
	if stream == "transcode" {
		headers["User-Agent"] = quarkWebUA
	}
	sess := a.gw.CreateTransientSession(name, playURL, kind, headers)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "name": name, "kind": kind, "stream": stream, "resolution": resolution,
		"playUrl": "/g/" + sess.Token + "/start", "probeUrl": "/g/" + sess.Token + "/probe",
	})
}

func quarkVideoRank(resolution string) int {
	switch strings.ToLower(strings.TrimSpace(resolution)) {
	case "4k":
		return 6
	case "2k":
		return 5
	case "super":
		return 4
	case "high":
		return 3
	case "normal":
		return 2
	case "low":
		return 1
	default:
		return 0
	}
}

func quarkPickVideoURL(env map[string]any) (string, string) {
	data, _ := env["data"].(map[string]any)
	if data == nil {
		return "", ""
	}
	list, _ := data["video_list"].([]any)
	bestURL, bestRes, bestRank := "", "", -1
	for _, raw := range list {
		m, _ := raw.(map[string]any)
		if m == nil {
			continue
		}
		info, _ := m["video_info"].(map[string]any)
		if info == nil {
			continue
		}
		if finish, ok := info["finish"].(bool); ok && !finish {
			continue
		}
		u := strings.TrimSpace(quarkStr(info["url"]))
		if u == "" {
			continue
		}
		res := quarkStr(m["resolution"])
		rank := quarkVideoRank(res)
		if rank > bestRank || (rank == bestRank && bestURL == "") {
			bestURL, bestRes, bestRank = u, res, rank
		}
	}
	return bestURL, bestRes
}

func quarkPlayErrorMessage(code int) string {
	switch code {
	case 21001:
		return "夸克视频文件不存在，无法播放"
	case 21002:
		return "夸克云端转码中，请稍后重试"
	case 21003:
		return "夸克无法播放该视频，请换一个文件"
	case 21005:
		return "该文件不是视频，无法在线播放"
	case 22001:
		return "该视频为风险文件，夸克禁止播放"
	case 21111:
		return "夸克暂不支持该清晰度档位"
	case 21112:
		return "该视频暂不支持在线播放，请下载到本地播放"
	default:
		return ""
	}
}

// quarkPlayHLS requests Quark's official web player endpoint (file/v2/play),
// polling while the cloud transcode job is pending (code 21002), then falls
// back to the legacy project endpoint for older accounts.
func (q *quarkState) quarkPlayHLS(ctx context.Context, fid string) (string, string, error) {
	body := map[string]any{"fid": fid, "resolutions": "low,normal,high,super,2k,4k", "supports": "fmp4,m3u8"}
	delays := []time.Duration{0, time.Second, 2 * time.Second, 3 * time.Second, 4 * time.Second, 5 * time.Second}
	var lastErr error
	pending := false
	for _, delay := range delays {
		if delay > 0 {
			select {
			case <-ctx.Done():
				return "", "", errors.New("夸克云端转码超时，请稍后重试")
			case <-time.After(delay):
			}
		}
		env, err := q.api(ctx, q.webBase, http.MethodPost, "/file/v2/play", nil, body, quarkWebUA)
		if err == nil {
			if u, res := quarkPickVideoURL(env); u != "" {
				return u, res, nil
			}
			lastErr = errors.New("夸克未返回转码播放地址")
			break
		}
		if errors.Is(err, errQuarkAuth) || errors.Is(err, errQuarkNotLoggedIn) {
			return "", "", err
		}
		var apiErr *quarkAPIError
		if errors.As(err, &apiErr) {
			if apiErr.Code == 21002 {
				pending = true
				lastErr = &quarkAPIError{HTTPStatus: apiErr.HTTPStatus, Status: apiErr.Status, Code: apiErr.Code, Message: quarkPlayErrorMessage(21002)}
				continue
			}
			if msg := quarkPlayErrorMessage(apiErr.Code); msg != "" {
				return "", "", &quarkAPIError{HTTPStatus: apiErr.HTTPStatus, Status: apiErr.Status, Code: apiErr.Code, Message: msg}
			}
			lastErr = err
			break
		}
		lastErr = err
		break
	}
	if pending {
		return "", "", lastErr
	}
	if env, err := q.api(ctx, q.playBase, http.MethodPost, "/file/v2/play/project", nil, map[string]any{
		"fid": fid, "resolutions": "low,normal,high,super,2k,4k", "supports": "fmp4_av,m3u8,dolby_vision",
	}, quarkDesktopUA); err == nil {
		if u, res := quarkPickVideoURL(env); u != "" {
			return u, res, nil
		}
	} else if errors.Is(err, errQuarkAuth) || errors.Is(err, errQuarkNotLoggedIn) {
		return "", "", err
	} else if lastErr == nil {
		lastErr = err
	}
	if lastErr == nil {
		lastErr = errors.New("夸克未返回可播放地址")
	}
	return "", "", lastErr
}
