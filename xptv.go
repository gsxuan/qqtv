package main

import (
	"bytes"
	"context"
	"crypto/sha1"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

//go:embed tools/xptv-runner/dist/runner.cjs
var xptvRunnerBundle []byte

const xptvSearchSkillID = "xptv-search"

// ---------- data model ----------

type XptxSite struct {
	Key        string
	SkillID    string
	SkillName  string
	Name       string
	Type       int // 1 = macCMS JSON, 3 = XPTV csp JS extension
	API        string
	Ext        string
	Headers    map[string]string
	Adult      bool
	Ads        bool
	Searchable bool
	Supported  bool
	TimeoutSec int
	Enabled    bool
	Pinned     bool
	Weight     int
}

type XptxSkill struct {
	ID           string
	Name         string
	Description  string
	URL          string
	IncludeAdult bool
	TimeoutSec   int
	Disabled     bool
	Sites        []*XptxSite
	FetchedAt    time.Time
	Version      string
}

type xptxSearchCacheEntry struct {
	At   time.Time
	Data []byte
}

type xptxSiteHealth struct {
	Fails     int
	LastFail  time.Time
	LastOK    time.Time
	LastMS    int
	LastCount int
	TotalOK   int
	TotalFail int
	Blocked   bool
	// 三级健康度：可搜 / 可解 / 可播。
	Stage       string    // search | resolve | play（当前健康层级）
	StageFails  int       // 当前层级连续失败次数
	StageFailAt time.Time // 当前层级最近失败时间
	LongDown    bool      // 长期不可用（人工确认或长期失败）
	LongDownAt  time.Time // 标记长期不可用的时间
	ManualHold  bool      // 手动熔断（人工停用，不自动恢复）
}

const (
	xptxSearchConcurrency = 4
	xptxCMSConcurrency    = 10
	xptxNodeConcurrency   = 2
)

type xptxSearchFlight struct {
	done   chan struct{}
	cancel context.CancelFunc
	users  int
	data   []byte
	err    error
}

type XptxState struct {
	mu           sync.RWMutex
	skills       map[string]*XptxSkill
	searchCache  map[string]*xptxSearchCacheEntry
	health       map[string]*xptxSiteHealth
	inflight     map[string]*xptxSearchFlight
	searchSlots  chan struct{}
	siteSlots    chan struct{}
	nodeSlots    chan struct{}
	nodePingAt   time.Time
	nodePingPath string
	nodePingOK   bool
}

// acquireXptxSlot never starts a goroutine for queued work.
func acquireXptxSlot(ctx context.Context, slots chan struct{}) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case slots <- struct{}{}:
		if err := ctx.Err(); err != nil {
			<-slots
			return err
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func newXptxState() *XptxState {
	return &XptxState{
		skills:      map[string]*XptxSkill{},
		searchCache: map[string]*xptxSearchCacheEntry{},
		health:      map[string]*xptxSiteHealth{},
		inflight:    map[string]*xptxSearchFlight{},
		searchSlots: make(chan struct{}, xptxSearchConcurrency),
		siteSlots:   make(chan struct{}, xptxCMSConcurrency),
		nodeSlots:   make(chan struct{}, xptxNodeConcurrency),
	}
}

func (a *App) setXptxSkills(m map[string]*XptxSkill) {
	a.xptx.mu.Lock()
	a.xptx.skills = m
	for key, flight := range a.xptx.inflight {
		flight.cancel()
		delete(a.xptx.inflight, key)
	}
	// Config/site changes invalidate cached search responses and site health.
	a.xptx.searchCache = map[string]*xptxSearchCacheEntry{}
	a.xptx.health = map[string]*xptxSiteHealth{}
	a.xptx.mu.Unlock()
	a.invalidateHot()
}

const (
	xptxSearchTimeoutSec = 5
	xptxSearchTimeoutMin = 2
	xptxSearchCacheTTL   = 90 * time.Second
	xptxFailSkipWindow   = 10 * time.Minute
	xptxFailSlowWindow   = 5 * time.Minute

	// 阶梯退避：连续失败后按层级逐步延长停用窗口。
	xptxBackoffTier1 = 30 * time.Minute  // 短期：临时抖动
	xptxBackoffTier2 = 24 * time.Hour   // 中期：反复失败
	xptxBackoffLong  = 7 * 24 * time.Hour // 长期：接近判定不可用

	// 各级退避所需的连续失败阈值。
	xptxTier1FailThreshold = 2
	xptxTier2FailThreshold = 4
	xptxLongFailThreshold  = 8
)

// siteSearchTimeout returns the per-site search budget and whether to skip it
// because it failed repeatedly in the recent window.
func (a *App) siteSearchTimeout(site *XptxSite) (int, bool) {
	sec := site.TimeoutSec
	if sec <= 0 || sec > xptxSearchTimeoutSec {
		sec = xptxSearchTimeoutSec
	}
	now := time.Now()
	a.xptx.mu.RLock()
	h := a.xptx.health[site.Key]
	a.xptx.mu.RUnlock()

	// 阶梯退避：手动熔断 / 长期不可用 / 多级跳过。
	if skip, _ := siteHealthSkip(h, now); skip {
		return 0, true
	}

	if h != nil && h.Fails > 0 && !h.LastFail.IsZero() {
		age := now.Sub(h.LastFail)
		if h.Fails >= 1 && age < xptxFailSlowWindow && sec > xptxSearchTimeoutMin {
			sec = xptxSearchTimeoutMin
		}
	}
	if sec < 1 {
		sec = 1
	}
	return sec, false
}

func (a *App) recordSiteSearch(key string, ok bool, ms int) {
	a.recordSiteSearchResult(key, ok, ms, -1)
}

func (a *App) recordSiteSearchResult(key string, ok bool, ms int, count int) {
	now := time.Now()
	a.xptx.mu.Lock()
	if a.xptx.health == nil {
		a.xptx.health = map[string]*xptxSiteHealth{}
	}
	h := a.xptx.health[key]
	if h == nil {
		h = &xptxSiteHealth{}
		a.xptx.health[key] = h
	}
	if ok {
		h.Fails = 0
		h.StageFails = 0
		h.LastOK = now
		h.LastMS = ms
		h.Stage = "search"
		h.LongDown = false
		if count >= 0 {
			h.LastCount = count
		}
		h.TotalOK++
		h.Blocked = false
	} else {
		h.Fails++
		h.StageFails++
		h.LastFail = now
		h.Stage = "search"
		h.TotalFail++
		if h.Fails >= 2 {
			h.Blocked = true
		}
		if h.Fails >= xptxLongFailThreshold {
			h.LongDown = true
			h.LongDownAt = now
		}
	}
	a.xptx.mu.Unlock()
}

func (a *App) getSearchCache(key string) ([]byte, bool) {
	a.xptx.mu.RLock()
	e := a.xptx.searchCache[key]
	if e != nil && time.Since(e.At) < xptxSearchCacheTTL {
		data := e.Data
		a.xptx.mu.RUnlock()
		return data, true
	}
	a.xptx.mu.RUnlock()
	return nil, false
}

func (a *App) putSearchCache(key string, data []byte) {
	a.xptx.mu.Lock()
	defer a.xptx.mu.Unlock()
	a.putSearchCacheLocked(key, data)
}

func (a *App) putSearchCacheLocked(key string, data []byte) {
	if a.xptx.searchCache == nil {
		a.xptx.searchCache = map[string]*xptxSearchCacheEntry{}
	}
	if len(a.xptx.searchCache) >= 80 {
		for k, e := range a.xptx.searchCache {
			if time.Since(e.At) >= xptxSearchCacheTTL {
				delete(a.xptx.searchCache, k)
			}
		}
		if len(a.xptx.searchCache) >= 80 {
			// Drop the oldest entry to keep memory bounded.
			var oldestKey string
			var oldestAt time.Time
			for k, e := range a.xptx.searchCache {
				if oldestKey == "" || e.At.Before(oldestAt) {
					oldestKey, oldestAt = k, e.At
				}
			}
			if oldestKey != "" {
				delete(a.xptx.searchCache, oldestKey)
			}
		}
	}
	a.xptx.searchCache[key] = &xptxSearchCacheEntry{At: time.Now(), Data: append([]byte(nil), data...)}
}

func (a *App) xptxSnapshot() map[string]*XptxSkill {
	a.xptx.mu.RLock()
	defer a.xptx.mu.RUnlock()
	out := make(map[string]*XptxSkill, len(a.xptx.skills))
	for k, v := range a.xptx.skills {
		out[k] = v
	}
	return out
}

func (a *App) findXptxSite(key string) (*XptxSkill, *XptxSite, bool) {
	a.xptx.mu.RLock()
	defer a.xptx.mu.RUnlock()
	for _, sk := range a.xptx.skills {
		for _, s := range sk.Sites {
			if s.Key == key {
				return sk, s, true
			}
		}
	}
	return nil, nil, false
}

// ---------- runtime (embedded Node runner) ----------

func (a *App) ensureXptxRuntime() error {
	// Concurrent Node operations must not execute a half-written bundle.
	a.xptx.mu.Lock()
	defer a.xptx.mu.Unlock()
	dir := filepath.Join(a.root, "runtime")
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	p := filepath.Join(dir, "runner.cjs")
	if cur, err := os.ReadFile(p); err == nil && bytes.Equal(cur, xptvRunnerBundle) {
		return nil
	}
	return os.WriteFile(p, xptvRunnerBundle, 0644)
}

func (a *App) xptxRunnerPath() string {
	return filepath.Join(a.root, "runtime", "runner.cjs")
}

func (a *App) xptxRunnerCacheDir() string {
	dir := filepath.Join(a.root, "runtime", "xptx-cache")
	_ = os.MkdirAll(dir, 0755)
	return dir
}

func (a *App) xptxNodePath() string {
	if v := strings.TrimSpace(os.Getenv("XPTX_NODE")); v != "" {
		return v
	}
	for _, name := range []string{"node", "node.exe"} {
		p := filepath.Join(a.root, "runtime", name)
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	if p, err := exec.LookPath("node"); err == nil {
		return p
	}
	return ""
}

func (a *App) xptxRuntimeStatus(ctx context.Context) (string, bool) {
	node := a.xptxNodePath()
	a.xptx.mu.RLock()
	cached := a.xptx.nodePingPath == node && !a.xptx.nodePingAt.IsZero()
	age := time.Since(a.xptx.nodePingAt)
	ok := a.xptx.nodePingOK
	a.xptx.mu.RUnlock()
	if cached && ((ok && age < 5*time.Minute) || (!ok && age < 20*time.Second)) {
		return node, ok
	}
	ok = false
	if node != "" {
		out, err := a.runXptxNode(ctx, map[string]any{"op": "ping"}, 2*time.Second)
		ok = err == nil && bytes.Contains(out, []byte(`"ok":true`))
	}
	if ctx.Err() == nil {
		a.xptx.mu.Lock()
		a.xptx.nodePingAt = time.Now()
		a.xptx.nodePingPath = node
		a.xptx.nodePingOK = ok
		a.xptx.mu.Unlock()
	}
	return node, ok
}

type cappedBuffer struct {
	buf      bytes.Buffer
	limit    int
	overflow bool
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	if c.limit <= 0 {
		c.limit = 16 << 20
	}
	orig := len(p)
	if orig > c.limit-c.buf.Len() {
		c.overflow = true
	}
	if rem := c.limit - c.buf.Len(); rem > 0 {
		if len(p) > rem {
			p = p[:rem]
		}
		_, _ = c.buf.Write(p)
	}
	return orig, nil
}

func (c *cappedBuffer) Bytes() []byte { return c.buf.Bytes() }

// vm contexts are compatibility containers, not a security boundary. Only run
// trusted extensions; OS/container isolation is still required for hostile code.
func xptxNodeEnv() []string {
	allowed := map[string]bool{}
	for _, key := range strings.Fields("PATH PATHEXT SYSTEMROOT WINDIR HOME USERPROFILE TMP TEMP TMPDIR LANG LC_ALL TZ") {
		allowed[key] = true
	}
	var env []string
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if allowed[strings.ToUpper(key)] {
			env = append(env, entry)
		}
	}
	return append(env, "NODE_NO_WARNINGS=1")
}

func (a *App) runXptxNode(ctx context.Context, req any, timeout time.Duration) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if err := acquireXptxSlot(ctx, a.xptx.nodeSlots); err != nil {
		return nil, err
	}
	defer func() { <-a.xptx.nodeSlots }()
	node := a.xptxNodePath()
	if node == "" {
		return nil, fmt.Errorf("未找到 Node.js 运行时（XPTX JS 扩展需要；请将 node 放到 runtime/node 或设置 XPTX_NODE）")
	}
	if err := a.ensureXptxRuntime(); err != nil {
		return nil, fmt.Errorf("写入 runner 失败: %v", err)
	}
	payload, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	var request map[string]json.RawMessage
	if err := json.Unmarshal(payload, &request); err != nil || request == nil {
		return nil, fmt.Errorf("runner 请求必须是 JSON 对象")
	}
	allowPrivate := a.db != nil && a.db.GetSecurity().AllowPrivateUpstream
	request["allowPrivateUpstream"], _ = json.Marshal(allowPrivate)
	payload, err = json.Marshal(request)
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, node, "--max-old-space-size=192", a.xptxRunnerPath())
	cmd.WaitDelay = 2 * time.Second
	cmd.Stdin = bytes.NewReader(payload)
	stdout := &cappedBuffer{limit: 16 << 20}
	stderr := &cappedBuffer{limit: 64 << 10}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	cmd.Env = xptxNodeEnv()
	runErr := cmd.Run()
	if ctx.Err() != nil {
		return nil, fmt.Errorf("JS 扩展执行终止: %w", ctx.Err())
	}
	if stdout.overflow {
		return nil, fmt.Errorf("JS 扩展返回内容过大")
	}
	out := stdout.Bytes()
	// The runner writes a JSON error payload on failure; prefer that message.
	if len(out) > 0 {
		var probe struct {
			OK    bool   `json:"ok"`
			Error string `json:"error"`
		}
		if json.Unmarshal(out, &probe) == nil && !probe.OK && probe.Error != "" {
			if runErr != nil || probe.Error != "" {
				return nil, fmt.Errorf("%s", probe.Error)
			}
		}
	}
	if runErr != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return nil, fmt.Errorf("JS 扩展执行超时")
		}
		if ctx.Err() == context.Canceled {
			return nil, fmt.Errorf("JS 扩展执行已取消")
		}
		msg := strings.TrimSpace(string(stderr.Bytes()))
		if msg == "" {
			msg = runErr.Error()
		}
		return nil, fmt.Errorf("JS 扩展执行失败: %s", trimText(msg, 240))
	}
	return out, nil
}

// ---------- XPTX skill loading ----------

type xptxRawSite struct {
	Key        string            `json:"key"`
	Name       string            `json:"name"`
	Type       int               `json:"type"`
	API        string            `json:"api"`
	Ext        json.RawMessage   `json:"ext"`
	Searchable *int              `json:"searchable"`
	Timeout    int               `json:"timeout"`
	Header     map[string]string `json:"header"`
	Ads        bool              `json:"ads"`
}

type xptxRawConfig struct {
	Sites []xptxRawSite `json:"sites"`
}

var (
	xptxAdultRe = regexp.MustCompile(`(?i)(porn|javdb|jav_|xhamster|pornhub|4k-av|4kav|biu \| 91|(^|[^a-z0-9])91([^0-9]|$)|csp_biu_ph|ph_vod|成人|情色|麻豆|里番|福利|nsfw|adult|sex)`)
	xptxAdsRe   = regexp.MustCompile(`(?i)(广告|推广|博彩|菠菜|棋牌|彩金|威尼斯人|新葡京|太阳城|娱乐城|现金网|六合彩|开奖|(^|[^a-z])ads?([^a-z]|$)|adsvod)`)
	xptxYearRe  = regexp.MustCompile(`(19|20)\d{2}`)
)

func rawJSONToString(m json.RawMessage) string {
	s := strings.TrimSpace(string(m))
	if s == "" || s == "null" {
		return ""
	}
	if s[0] == '"' {
		var out string
		if json.Unmarshal(m, &out) == nil {
			return out
		}
	}
	return s
}

func mergeHeaders(sets ...map[string]string) map[string]string {
	var out map[string]string
	for _, m := range sets {
		for k, v := range m {
			if strings.TrimSpace(k) == "" || v == "" {
				continue
			}
			if out == nil {
				out = map[string]string{}
			}
			out[k] = v
		}
	}
	return out
}

func (a *App) xptxHTTPGet(ctx context.Context, rawURL string, headers map[string]string, timeout time.Duration, maxBytes int64) ([]byte, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("无效地址: %s", trimText(rawURL, 80))
	}
	if err := acquireXptxSlot(ctx, a.xptx.siteSlots); err != nil {
		return nil, err
	}
	defer func() { <-a.xptx.siteSlots }()
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", browserUA)
	req.Header.Set("Accept", "*/*")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.6")
	for k, v := range headers {
		if strings.EqualFold(k, "User-Agent") || strings.EqualFold(k, "Accept-Encoding") || strings.EqualFold(k, "Range") {
			req.Header.Set(k, v)
			continue
		}
		req.Header.Set(k, v)
	}
	resp, err := a.gw.client.Do(req)
	if err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return nil, fmt.Errorf("请求超时")
		}
		if ctx.Err() == context.Canceled {
			return nil, fmt.Errorf("请求已取消")
		}
		return nil, fmt.Errorf("%v", trimText(err.Error(), 140))
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("读取响应失败: %v", err)
	}
	if int64(len(body)) > maxBytes {
		return nil, fmt.Errorf("响应内容过大")
	}
	return body, nil
}

func (a *App) loadXptxSkill(ctx context.Context, sf *SkillFile) (*XptxSkill, error) {
	rawURL := strings.TrimSpace(sf.URL)
	if rawURL == "" && len(sf.Sites) == 0 {
		return nil, fmt.Errorf("缺少 url（XPTX 配置地址）或内联 sites")
	}
	timeout := sf.TimeoutSec
	if timeout <= 0 {
		timeout = 12
	}
	if timeout < 3 {
		timeout = 3
	}
	if timeout > 30 {
		timeout = 30
	}
	xs := &XptxSkill{
		ID: sf.ID, Name: sf.Name, Description: sf.Description, URL: rawURL,
		IncludeAdult: sf.IncludeAdult, TimeoutSec: timeout, Disabled: sf.Disabled, FetchedAt: time.Now(),
	}
	cachePath := filepath.Join(a.root, "data", "xptx-cache", sf.ID+".json")
	var body []byte
	var err error
	if len(sf.Sites) > 0 {
		body, err = json.Marshal(xptxRawConfig{Sites: sf.Sites})
		if err != nil {
			return nil, fmt.Errorf("内联站点序列化失败: %v", err)
		}
	} else if strings.HasPrefix(rawURL, "local:") {
		p, ok := mediaPath(a.root, rawURL)
		if !ok {
			return nil, fmt.Errorf("非法本地路径")
		}
		body, err = os.ReadFile(p)
		if err != nil {
			return nil, fmt.Errorf("读取本地配置失败: %v", err)
		}
	} else {
		body, err = a.xptxHTTPGet(ctx, rawURL, sf.Headers, time.Duration(timeout)*time.Second, 4<<20)
		if err != nil {
			if cached, cerr := os.ReadFile(cachePath); cerr == nil && len(bytes.TrimSpace(cached)) > 0 {
				body = cached
				err = nil
			} else {
				return nil, fmt.Errorf("拉取配置失败: %v", err)
			}
		} else if len(body) > 0 {
			_ = os.MkdirAll(filepath.Dir(cachePath), 0755)
			_ = os.WriteFile(cachePath, body, 0644)
		}
	}
	body = bytes.TrimPrefix(body, []byte{0xEF, 0xBB, 0xBF})
	xs.Version = configHash(body)
	var cfg xptxRawConfig
	if err := json.Unmarshal(body, &cfg); err != nil {
		return nil, fmt.Errorf("配置 JSON 解析失败: %v", err)
	}
	seen := map[string]int{}
	for i, rs := range cfg.Sites {
		name := strings.TrimSpace(rs.Name)
		api := strings.TrimSpace(rs.API)
		ext := rawJSONToString(rs.Ext)
		if name == "" {
			name = api
		}
		if name == "" {
			name = fmt.Sprintf("站点 %d", i+1)
		}
		baseKey := rs.Key
		if baseKey == "" {
			baseKey = api
		}
		if baseKey == "" {
			baseKey = name
		}
		h := sha1.Sum([]byte(fmt.Sprintf("%d|%s|%s", i, baseKey, name)))
		key := sf.ID + ":" + hex.EncodeToString(h[:5])
		if n := seen[key]; n > 0 {
			key = fmt.Sprintf("%s-%d", key, n+1)
		}
		seen[key]++
		stype := rs.Type
		searchable := rs.Searchable == nil || *rs.Searchable != 0
		hdrs := mergeHeaders(sf.Headers, rs.Header)
		site := &XptxSite{
			Key: key, SkillID: sf.ID, SkillName: sf.Name, Name: name, Type: stype,
			API: api, Ext: ext, Headers: hdrs,
			Adult:      xptxAdultRe.MatchString(name + " " + api + " " + ext),
			Ads:        rs.Ads || xptxAdsRe.MatchString(name+" "+api+" "+ext),
			Searchable: searchable,
			Supported: (stype == 1 && (strings.HasPrefix(api, "http://") || strings.HasPrefix(api, "https://"))) ||
				(stype == 3 && (strings.HasPrefix(ext, "http://") || strings.HasPrefix(ext, "https://") || strings.HasPrefix(ext, "local:"))),
		}
		st := rs.Timeout
		if st <= 0 {
			st = timeout
		}
		if st < 3 {
			st = 3
		}
		if st > 30 {
			st = 30
		}
		site.TimeoutSec = st
		site.Enabled = true
		if ov, ok := a.db.GetSiteOverride(key); ok {
			site.Enabled = ov.Enabled
			site.Pinned = ov.Pinned
			site.Weight = ov.Weight
		}
		xs.Sites = append(xs.Sites, site)
	}
	if len(xs.Sites) == 0 {
		return nil, fmt.Errorf("配置中没有任何站点")
	}
	return xs, nil
}

// ---------- CMS (macCMS JSON) helpers ----------

type xptEpisode struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

type xptLine struct {
	Name     string       `json:"name"`
	Episodes []xptEpisode `json:"episodes"`
}

type XptxLineSummary struct {
	Name         string `json:"name"`
	EpisodeCount int    `json:"episodeCount"`
	FirstEpisode string `json:"firstEpisode,omitempty"`
}

type XptxSearchItem struct {
	SiteKey      string            `json:"siteKey"`
	SiteName     string            `json:"siteName"`
	SkillID      string            `json:"skillId"`
	SkillName    string            `json:"skillName"`
	SiteType     int               `json:"siteType"`
	VodID        string            `json:"vodId"`
	Title        string            `json:"title"`
	Year         string            `json:"year,omitempty"`
	TypeName     string            `json:"typeName,omitempty"`
	Remarks      string            `json:"remarks,omitempty"`
	Pic          string            `json:"pic,omitempty"`
	LineCount    int               `json:"lineCount"`
	EpisodeCount int               `json:"episodeCount,omitempty"`
	Lines        []XptxLineSummary `json:"lines,omitempty"`
	LatencyMs    int               `json:"latencyMs,omitempty"`
	Ext          json.RawMessage   `json:"ext,omitempty"`
	PageURL      string            `json:"pageUrl,omitempty"`
	SiteAds      bool              `json:"siteAds,omitempty"`
	SitePinned   bool              `json:"-"`
	SiteWeight   int               `json:"-"`
}

type XptxGroup struct {
	Key          string           `json:"key"`
	Title        string           `json:"title"`
	Year         string           `json:"year,omitempty"`
	TypeName     string           `json:"typeName,omitempty"`
	Pic          string           `json:"pic,omitempty"`
	SourceCount  int              `json:"sourceCount"`
	MaxLineCount int              `json:"maxLineCount"`
	Sources      []XptxSearchItem `json:"sources"`
}

type XptxSiteStatus struct {
	SiteKey   string `json:"siteKey"`
	SiteName  string `json:"siteName"`
	SkillID   string `json:"skillId"`
	SkillName string `json:"skillName"`
	SiteType  int    `json:"siteType"`
	Adult     bool   `json:"adult,omitempty"`
	Ads       bool   `json:"ads,omitempty"`
	OK        bool   `json:"ok"`
	LatencyMs int    `json:"ms"`
	Count     int    `json:"count"`
	Error     string `json:"error,omitempty"`
}

func jsonToString(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return strings.TrimSpace(x)
	case json.Number:
		return x.String()
	case float64:
		if x == float64(int64(x)) {
			return strconv.FormatInt(int64(x), 10)
		}
		return strconv.FormatFloat(x, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(x)
	default:
		return strings.TrimSpace(fmt.Sprint(x))
	}
}

func pickField(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			s := jsonToString(v)
			if s != "" {
				return s
			}
		}
	}
	return ""
}

func normalizeYear(s string) string {
	if m := xptxYearRe.FindString(s); m != "" {
		return m
	}
	return ""
}

func isHTTPURL(s string) bool {
	return strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://")
}

func parseCMSPlay(playFrom, playURL string) []xptLine {
	fromParts := strings.Split(playFrom, "$$$")
	urlParts := strings.Split(playURL, "$$$")
	n := len(urlParts)
	if len(fromParts) > n {
		n = len(fromParts)
	}
	var lines []xptLine
	for i := 0; i < n && len(lines) < 20; i++ {
		lineName := ""
		if i < len(fromParts) {
			lineName = strings.TrimSpace(fromParts[i])
		}
		if lineName == "" {
			lineName = fmt.Sprintf("线路 %d", i+1)
		}
		group := ""
		if i < len(urlParts) {
			group = urlParts[i]
		}
		var eps []xptEpisode
		for _, raw := range strings.Split(group, "#") {
			raw = strings.TrimSpace(raw)
			if raw == "" {
				continue
			}
			name, link := "", raw
			if idx := strings.Index(raw, "$"); idx >= 0 {
				name = strings.TrimSpace(raw[:idx])
				link = strings.TrimSpace(raw[idx+1:])
			}
			if !isHTTPURL(link) {
				continue
			}
			if name == "" {
				if len(strings.Split(group, "#")) == 1 {
					name = "正片"
				} else if len(eps) == 0 {
					name = "第1集"
				} else {
					name = fmt.Sprintf("第%d集", len(eps)+1)
				}
			}
			eps = append(eps, xptEpisode{Name: name, URL: link})
			if len(eps) >= 300 {
				break
			}
		}
		if len(eps) == 0 {
			continue
		}
		lines = append(lines, xptLine{Name: lineName, Episodes: eps})
	}
	return lines
}

func summarizeLines(lines []xptLine) []XptxLineSummary {
	out := make([]XptxLineSummary, 0, len(lines))
	for _, l := range lines {
		s := XptxLineSummary{Name: l.Name, EpisodeCount: len(l.Episodes)}
		if len(l.Episodes) > 0 {
			s.FirstEpisode = l.Episodes[0].Name
		}
		out = append(out, s)
	}
	return out
}

func decodeJSONMap(body []byte) (map[string]any, error) {
	body = bytes.TrimPrefix(body, []byte{0xEF, 0xBB, 0xBF})
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var root map[string]any
	if err := dec.Decode(&root); err != nil {
		return nil, err
	}
	return root, nil
}

func (a *App) cmsSearchSite(ctx context.Context, skill *XptxSkill, site *XptxSite, query string, limit int) ([]XptxSearchItem, error) {
	u, err := url.Parse(site.API)
	if err != nil {
		return nil, fmt.Errorf("源站地址无效")
	}
	q := u.Query()
	q.Set("ac", "videolist")
	q.Set("wd", query)
	q.Set("pg", "1")
	u.RawQuery = q.Encode()
	timeout := time.Duration(site.TimeoutSec) * time.Second
	body, err := a.xptxHTTPGet(ctx, u.String(), site.Headers, timeout, 8<<20)
	if err != nil {
		return nil, err
	}
	root, err := decodeJSONMap(body)
	if err != nil {
		return nil, fmt.Errorf("源站返回非 JSON 数据")
	}
	list, _ := root["list"].([]any)
	items := make([]XptxSearchItem, 0, limit)
	for _, raw := range list {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		title := pickField(m, "vod_name", "title", "name")
		if title == "" {
			continue
		}
		lines := parseCMSPlay(pickField(m, "vod_play_from", "play_from"), pickField(m, "vod_play_url", "play_url"))
		vodID := pickField(m, "vod_id", "id")
		item := XptxSearchItem{
			SiteKey: site.Key, SiteName: site.Name, SkillID: skill.ID, SkillName: skill.Name, SiteType: 1,
			VodID:     vodID,
			Title:     title,
			Year:      normalizeYear(pickField(m, "vod_year", "vod_pubdate", "year")),
			TypeName:  pickField(m, "type_name", "typeName", "type"),
			Remarks:   pickField(m, "vod_remarks", "vodRemarks", "remarks", "note"),
			Pic:       pickField(m, "vod_pic", "vodPic", "pic"),
			LineCount: len(lines),
			PageURL:   xptxSourcePageURL(site, vodID),
			SiteAds:   site.Ads,
		}
		for _, l := range lines {
			if len(l.Episodes) > item.EpisodeCount {
				item.EpisodeCount = len(l.Episodes)
			}
		}
		item.Lines = summarizeLines(lines)
		items = append(items, item)
		if len(items) >= limit {
			break
		}
	}
	return items, nil
}

func (a *App) cmsDetail(ctx context.Context, skill *XptxSkill, site *XptxSite, vodID string) (meta map[string]string, lines []xptLine, err error) {
	vodID = strings.TrimSpace(vodID)
	if vodID == "" {
		return nil, nil, fmt.Errorf("缺少影片 ID")
	}
	u, err := url.Parse(site.API)
	if err != nil {
		return nil, nil, fmt.Errorf("源站地址无效")
	}
	q := u.Query()
	q.Del("wd")
	q.Del("pg")
	q.Set("ac", "videolist")
	q.Set("ids", vodID)
	u.RawQuery = q.Encode()
	timeout := time.Duration(site.TimeoutSec) * time.Second
	body, err := a.xptxHTTPGet(ctx, u.String(), site.Headers, timeout, 8<<20)
	if err != nil {
		return nil, nil, err
	}
	root, err := decodeJSONMap(body)
	if err != nil {
		return nil, nil, fmt.Errorf("源站返回非 JSON 数据")
	}
	list, _ := root["list"].([]any)
	for _, raw := range list {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		lines = parseCMSPlay(pickField(m, "vod_play_from", "play_from"), pickField(m, "vod_play_url", "play_url"))
		meta = map[string]string{
			"title":    pickField(m, "vod_name", "title", "name"),
			"year":     normalizeYear(pickField(m, "vod_year", "vod_pubdate", "year")),
			"typeName": pickField(m, "type_name", "typeName", "type"),
			"remarks":  pickField(m, "vod_remarks", "vodRemarks", "remarks", "note"),
			"pic":      pickField(m, "vod_pic", "vodPic", "pic"),
			"content":  pickField(m, "vod_content", "vod_blurb", "content", "des"),
		}
		return meta, lines, nil
	}
	return nil, nil, fmt.Errorf("源站未返回影片详情")
}

// ---------- Node runner request/response ----------

type xptxRunnerSite struct {
	Key       string            `json:"key"`
	Name      string            `json:"name,omitempty"`
	Ext       string            `json:"ext"`
	Headers   map[string]string `json:"headers,omitempty"`
	TimeoutMs int               `json:"timeoutMs"`
}

type xptxRunnerCard struct {
	VodID    string          `json:"vodId"`
	Title    string          `json:"title"`
	Year     string          `json:"year"`
	TypeName string          `json:"typeName"`
	Remarks  string          `json:"remarks"`
	Pic      string          `json:"pic"`
	Ext      json.RawMessage `json:"ext"`
}

type xptxRunnerSearchResult struct {
	Key   string           `json:"key"`
	OK    bool             `json:"ok"`
	MS    int              `json:"ms"`
	Items []xptxRunnerCard `json:"items"`
	Error string           `json:"error"`
}

type xptxRunnerSearchResp struct {
	OK      bool                     `json:"ok"`
	Error   string                   `json:"error"`
	Results []xptxRunnerSearchResult `json:"results"`
}

type xptxRunnerTracksResp struct {
	OK     bool   `json:"ok"`
	Error  string `json:"error"`
	MS     int    `json:"ms"`
	Groups []struct {
		Title  string `json:"title"`
		Tracks []struct {
			Name string `json:"name"`
		} `json:"tracks"`
	} `json:"groups"`
}

type xptxRunnerResolveResult struct {
	Key   string `json:"key"`
	OK    bool   `json:"ok"`
	MS    int    `json:"ms"`
	Error string `json:"error"`
	Track struct {
		Group string `json:"group"`
		Name  string `json:"name"`
	} `json:"track"`
	Episodes []struct {
		Name string          `json:"name"`
		Ext  json.RawMessage `json:"ext"`
	} `json:"episodes"`
	URLs    []string          `json:"urls"`
	Headers map[string]string `json:"headers"`
	Groups  []any             `json:"groups"`
}

type xptxRunnerResolveResp struct {
	OK      bool                      `json:"ok"`
	Error   string                    `json:"error"`
	Results []xptxRunnerResolveResult `json:"results"`
}

func toRunnerSite(site *XptxSite) xptxRunnerSite {
	ms := site.TimeoutSec * 1000
	if ms < 1000 {
		ms = 1000
	}
	return xptxRunnerSite{
		Key: site.Key, Name: site.Name, Ext: site.Ext,
		Headers: site.Headers, TimeoutMs: ms,
	}
}

func (a *App) runnerSearchSites(ctx context.Context, sites []*XptxSite, query string) (map[string]*xptxRunnerSearchResult, error) {
	out := map[string]*xptxRunnerSearchResult{}
	if len(sites) == 0 {
		return out, nil
	}
	reqSites := make([]xptxRunnerSite, 0, len(sites))
	maxTimeout := 0
	for _, s := range sites {
		reqSites = append(reqSites, toRunnerSite(s))
		if s.TimeoutSec > maxTimeout {
			maxTimeout = s.TimeoutSec
		}
	}
	req := map[string]any{
		"op": "search", "query": query, "sites": reqSites,
		"cacheDir": a.xptxRunnerCacheDir(), "maxItems": 12,
	}
	// Four runner workers process the sites in waves; include queue time while
	// retaining the request's overall 45-second deadline.
	batchSeconds := min(maxTimeout*((len(sites)+3)/4)+6, 45)
	outBytes, err := a.runXptxNode(ctx, req, time.Duration(batchSeconds)*time.Second)
	if err != nil {
		return out, err
	}
	var resp xptxRunnerSearchResp
	if err := json.Unmarshal(outBytes, &resp); err != nil {
		return out, fmt.Errorf("runner 返回解析失败")
	}
	if !resp.OK {
		return out, fmt.Errorf("%s", resp.Error)
	}
	for i := range resp.Results {
		r := resp.Results[i]
		out[r.Key] = &resp.Results[i]
	}
	return out, nil
}

// ---------- /api/search ----------

func canonTitle(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return strings.ToLower(strings.TrimSpace(s))
	}
	return b.String()
}

// mediaIdentity deliberately leaves missing or unrecognized metadata unknown.
// A title alone is never evidence that two search cards are the same work.
type mediaIdentity struct {
	Title string
	Year  string
	Kind  string
}

func normalizeMediaKind(typeName string) string {
	s := canonTitle(typeName)
	categories := []struct {
		kind  string
		words []string
	}{
		{"动漫", []string{"动漫", "动画", "anime", "animation", "cartoon"}},
		{"综艺", []string{"综艺", "真人秀", "脱口秀", "variety", "reality"}},
		{"纪录片", []string{"纪录", "记录片", "documentary"}},
		{"剧集", []string{"电视剧", "剧集", "连续剧", "短剧", "国产剧", "大陆剧", "内地剧", "港台剧", "港剧", "台剧", "香港剧", "台湾剧", "欧美剧", "美剧", "英剧", "日韩剧", "日剧", "韩剧", "日本剧", "韩国剧", "泰剧", "海外剧", "tvseries", "televisionseries", "series"}},
		{"电影", []string{"电影", "动作片", "喜剧片", "爱情片", "科幻片", "恐怖片", "惊悚片", "剧情片", "战争片", "犯罪片", "悬疑片", "冒险片", "奇幻片", "武侠片", "古装片", "伦理片", "movie", "film"}},
		{"体育", []string{"体育", "sport"}},
		{"音乐", []string{"音乐", "演唱会", "music"}},
	}
	kind := ""
	for _, category := range categories {
		for _, word := range category.words {
			if !strings.Contains(s, word) {
				continue
			}
			if kind != "" && kind != category.kind {
				// Animated films/series and documentary films/series retain
				// their specialized class; unrelated mixed labels are unknown.
				if (kind == "动漫" || kind == "纪录片") && (category.kind == "电影" || category.kind == "剧集") {
					break
				}
				return ""
			}
			kind = category.kind
			break
		}
	}
	return kind
}

func newMediaIdentity(title, year, typeName string) mediaIdentity {
	return mediaIdentity{Title: canonTitle(title), Year: normalizeYear(year), Kind: normalizeMediaKind(typeName)}
}

func (id mediaIdentity) complete() bool {
	return id.Title != "" && id.Year != "" && id.Kind != ""
}

func (id mediaIdentity) conflict(other mediaIdentity) bool {
	return (id.Title != "" && other.Title != "" && id.Title != other.Title) ||
		(id.Year != "" && other.Year != "" && id.Year != other.Year) ||
		(id.Kind != "" && other.Kind != "" && id.Kind != other.Kind)
}

func (id mediaIdentity) key(isolation string) string {
	// JSON boundaries avoid collisions between user-controlled fields.
	b, _ := json.Marshal([]string{id.Title, id.Year, id.Kind, isolation})
	return string(b)
}

func mediaOrigin(siteKey, vodID string, ext json.RawMessage, remarks, pic string) string {
	if vodID = strings.TrimSpace(vodID); vodID != "" {
		b, _ := json.Marshal([]string{siteKey, "vod", vodID})
		return string(b)
	}
	var value any
	payload := bytes.TrimSpace(ext)
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.UseNumber()
	if decoder.Decode(&value) == nil {
		// Stable across whitespace and JSON object property ordering, without
		// rounding large numeric extension IDs through float64.
		payload, _ = json.Marshal(value)
	}
	if len(payload) == 0 || string(payload) == "null" || string(payload) == "{}" {
		payload, _ = json.Marshal([]string{remarks, pic})
	}
	h := sha1.Sum(payload)
	b, _ := json.Marshal([]string{siteKey, "ext", hex.EncodeToString(h[:])})
	return string(b)
}

func searchItemIdentityKey(it XptxSearchItem) string {
	id := newMediaIdentity(it.Title, it.Year, it.TypeName)
	isolation := ""
	if !id.complete() {
		isolation = mediaOrigin(it.SiteKey, it.VodID, it.Ext, it.Remarks, it.Pic)
	}
	return id.key(isolation)
}

// openIdentity validates the entire selection before scheduling CMS or JS work.
// Missing request fields may be filled only by an unambiguous known selection.
// Unknown cards are usable individually, but never merged across candidates.
func openIdentity(request mediaIdentity, candidates []xptxOpenCandidate) (mediaIdentity, string, []error, error) {
	selected := request
	errs := make([]error, len(candidates))
	isolation := ""
	for i, c := range candidates {
		id := newMediaIdentity(c.Title, c.Year, c.TypeName)
		if id.Title == "" || request.conflict(id) {
			errs[i] = fmt.Errorf("候选片名、年份或媒体类型与所选身份冲突")
			continue
		}
		if len(candidates) > 1 && !id.complete() {
			errs[i] = fmt.Errorf("候选身份资料不完整，不能跨源合并")
			continue
		}
		if selected.conflict(id) {
			return request, "", errs, fmt.Errorf("候选包含不同年份或媒体类型，请分别选择")
		}
		if selected.Year == "" {
			selected.Year = id.Year
		}
		if selected.Kind == "" {
			selected.Kind = id.Kind
		}
		if !id.complete() {
			isolation = mediaOrigin(c.SiteKey, c.VodID, c.Ext, c.Remarks, c.Pic)
		}
	}
	return selected, isolation, errs, nil
}

func trimText(s string, max int) string {
	s = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(s, "\r", " "), "\n", " "))
	if len([]rune(s)) > max {
		return string([]rune(s)[:max]) + "…"
	}
	return s
}

// ---------- /api/search/tracks ----------

func (a *App) handleSearchTracks(w http.ResponseWriter, r *http.Request) {
	var body struct {
		SiteKey string          `json:"siteKey"`
		Ext     json.RawMessage `json:"ext"`
	}
	if err := readJSON(r, &body, 1<<20); err != nil {
		writeErr(w, 400, "请求格式错误")
		return
	}
	sk, site, ok := a.findXptxSite(body.SiteKey)
	if !ok {
		writeErr(w, 404, "源站不存在，请刷新后重试")
		return
	}
	if site.Adult && !sk.IncludeAdult {
		writeErr(w, 403, "该站点为成人源，已按配置过滤")
		return
	}
	if site.Type != 3 {
		writeErr(w, 400, "仅 XPTX JS 扩展需要解析线路")
		return
	}
	ext := body.Ext
	if len(bytes.TrimSpace(ext)) == 0 {
		ext = json.RawMessage(`{}`)
	}
	req := map[string]any{
		"op": "tracks", "site": toRunnerSite(site), "ext": ext, "cacheDir": a.xptxRunnerCacheDir(),
	}
	workCtx, cancelWork := context.WithTimeout(r.Context(), time.Duration(site.TimeoutSec+12)*time.Second)
	defer cancelWork()
	outBytes, err := a.runXptxNode(workCtx, req, time.Duration(site.TimeoutSec+8)*time.Second)
	if err != nil {
		writeErr(w, 502, "解析线路失败："+err.Error())
		return
	}
	var resp xptxRunnerTracksResp
	if err := json.Unmarshal(outBytes, &resp); err != nil {
		writeErr(w, 502, "解析线路返回无法识别")
		return
	}
	if !resp.OK {
		writeErr(w, 502, "解析线路失败："+resp.Error)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "ms": resp.MS, "groups": resp.Groups})
}

// ---------- /api/search/open ----------

type xptxOpenCandidate struct {
	SiteKey  string          `json:"siteKey"`
	VodID    string          `json:"vodId"`
	Title    string          `json:"title"`
	Year     string          `json:"year"`
	TypeName string          `json:"typeName"`
	Remarks  string          `json:"remarks"`
	Pic      string          `json:"pic,omitempty"`
	Ext      json.RawMessage `json:"ext"`
}

type xptxBuiltSource struct {
	site     *XptxSite
	label    string
	url      string
	quality  string
	notes    string
	headers  map[string]string
	episodes []Episode
	siteKey  string
	pageURL  string
}

func xptxHTTPOrigin(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return ""
	}
	return u.Scheme + "://" + u.Host + "/"
}

func xptxSourcePageURL(site *XptxSite, vodID string) string {
	if site == nil {
		return ""
	}
	if site.Type == 1 {
		if origin := xptxHTTPOrigin(site.API); origin != "" {
			return origin
		}
	}
	if raw := strings.TrimSpace(site.Ext); raw != "" {
		if u, err := url.Parse(raw); err == nil && u.Host != "" && (u.Scheme == "http" || u.Scheme == "https") {
			if strings.EqualFold(u.Host, "raw.githubusercontent.com") {
				parts := strings.Split(strings.Trim(u.Path, "/"), "/")
				if len(parts) >= 4 {
					var blob string
					if len(parts) >= 6 && parts[2] == "refs" && (parts[3] == "heads" || parts[3] == "tags") {
						blob = "/" + strings.Join([]string{parts[0], parts[1], "blob", parts[4], strings.Join(parts[5:], "/")}, "/")
					} else {
						blob = "/" + strings.Join([]string{parts[0], parts[1], "blob", strings.Join(parts[2:], "/")}, "/")
					}
					cu := *u
					cu.Host = "github.com"
					cu.Path = blob
					cu.RawQuery = ""
					cu.Fragment = ""
					return cu.String()
				}
			}
			return u.String()
		}
	}
	if origin := xptxHTTPOrigin(site.API); origin != "" {
		return origin
	}
	return ""
}

var xptxQualityRe = regexp.MustCompile(`(?i)(2160p|1080p|720p|480p|4k|蓝光|超清|高清|原画)`)

var xptxMediaExts = []string{".m3u8", ".mp4", ".flv", ".mkv", ".webm", ".mov", ".ts", ".avi", ".m4v"}

// looksLikeDirectMedia 判断 macCMS 播放地址是否为可直接播放的媒体直链，
// 过滤掉「xx云播」等返回网页播放器的分享链接。
func looksLikeDirectMedia(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return false
	}
	p := strings.ToLower(u.Path)
	for _, ext := range xptxMediaExts {
		if strings.HasSuffix(p, ext) {
			return true
		}
	}
	return false
}

func detectQualityHint(s string) string {
	m := xptxQualityRe.FindString(s)
	if m == "" {
		return ""
	}
	return strings.ToLower(m)
}

func sanitizeSourceHeaders(h map[string]string) map[string]string {
	var out map[string]string
	for k, v := range h {
		kl := strings.ToLower(strings.TrimSpace(k))
		if kl == "" || kl == "host" || kl == "content-length" || kl == "connection" || kl == "range" || kl == "if-range" || kl == "accept-encoding" {
			continue
		}
		if strings.TrimSpace(v) == "" {
			continue
		}
		if out == nil {
			out = map[string]string{}
		}
		out[k] = v
	}
	return out
}

func (a *App) handleSearchOpen(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Title      string              `json:"title"`
		Year       string              `json:"year"`
		TypeName   string              `json:"typeName"`
		Candidates []xptxOpenCandidate `json:"candidates"`
	}
	if err := readJSON(r, &body, 2<<20); err != nil {
		writeErr(w, 400, "请求格式错误")
		return
	}
	title := strings.TrimSpace(body.Title)
	if title == "" {
		writeErr(w, 400, "缺少片名")
		return
	}
	if len([]rune(title)) > 120 {
		title = string([]rune(title)[:120])
	}
	if len(body.Candidates) == 0 {
		writeErr(w, 400, "缺少候选源")
		return
	}
	if len(body.Candidates) > 24 {
		body.Candidates = body.Candidates[:24]
	}
	selected, isolation, identityErrors, err := openIdentity(newMediaIdentity(title, body.Year, body.TypeName), body.Candidates)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	workCtx, cancelWork := context.WithTimeout(r.Context(), 35*time.Second)
	defer cancelWork()
	if err := a.admitSearch(workCtx); err != nil {
		if r.Context().Err() == nil {
			w.Header().Set("Retry-After", "1")
			writeErr(w, searchErrorCode(err), err.Error())
		}
		return
	}
	defer func() { <-a.xptx.searchSlots }()
	type skippedErr struct {
		SiteName string `json:"siteName"`
		Error    string `json:"error"`
	}
	var skipped []skippedErr
	var built []xptxBuiltSource
	seenURL := map[string]bool{}
	posterHint := ""

	type cmsDetailResult struct {
		meta  map[string]string
		lines []xptLine
		err   error
	}
	cmsTargets := []int{}
	cmsCands := map[int]*xptxOpenCandidate{}
	cmsSites := map[int]*XptxSite{}
	cmsSkills := map[int]*XptxSkill{}
	var jsTargets []map[string]any
	var jsCandByKey = map[string]*xptxOpenCandidate{}
	var jsSiteByKey = map[string]*XptxSite{}
	var jsSkillByKey = map[string]*XptxSkill{}

	for i := range body.Candidates {
		c := &body.Candidates[i]
		if identityErrors[i] != nil {
			skipped = append(skipped, skippedErr{SiteName: c.SiteKey, Error: identityErrors[i].Error()})
			continue
		}
		sk, site, ok := a.findXptxSite(c.SiteKey)
		if !ok {
			skipped = append(skipped, skippedErr{SiteName: strings.TrimSpace(c.SiteKey), Error: "源站已不存在"})
			continue
		}
		if site.Adult && !sk.IncludeAdult {
			skipped = append(skipped, skippedErr{SiteName: site.Name, Error: "成人源已按配置过滤"})
			continue
		}
		if !site.Enabled {
			skipped = append(skipped, skippedErr{SiteName: site.Name, Error: "站点已在源站管理中被禁用"})
			continue
		}
		if !site.Supported {
			skipped = append(skipped, skippedErr{SiteName: site.Name, Error: "不支持的站点类型"})
			continue
		}
		if site.Type == 1 {
			cmsTargets = append(cmsTargets, i)
			cmsCands[i] = c
			cmsSites[i] = site
			cmsSkills[i] = sk
		} else if site.Type == 3 {
			ext := c.Ext
			if len(bytes.TrimSpace(ext)) == 0 {
				ext = json.RawMessage(`{}`)
			}
			key := fmt.Sprintf("t%d", i)
			jsTargets = append(jsTargets, map[string]any{
				"key": key, "site": toRunnerSite(site), "ext": ext,
			})
			jsCandByKey[key] = c
			jsSiteByKey[key] = site
			jsSkillByKey[key] = sk
		}
	}

	cmsRes := make([]cmsDetailResult, len(body.Candidates))
	var wg sync.WaitGroup
	workers := min(len(cmsTargets), xptxCMSConcurrency)
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for idx := worker; idx < len(cmsTargets); idx += workers {
				if workCtx.Err() != nil {
					return
				}
				i := cmsTargets[idx]
				siteCopy := *cmsSites[i]
				if siteCopy.TimeoutSec > 8 {
					siteCopy.TimeoutSec = 8
				}
				meta, lines, err := a.cmsDetail(workCtx, cmsSkills[i], &siteCopy, cmsCands[i].VodID)
				cmsRes[i] = cmsDetailResult{meta: meta, lines: lines, err: err}
			}
		}(worker)
	}
	var jsResp xptxRunnerResolveResp
	var jsErr error
	if len(jsTargets) > 0 {
		req := map[string]any{"op": "resolve", "targets": jsTargets, "cacheDir": a.xptxRunnerCacheDir()}
		var outBytes []byte
		outBytes, jsErr = a.runXptxNode(workCtx, req, 22*time.Second)
		if jsErr == nil {
			if err := json.Unmarshal(outBytes, &jsResp); err != nil || !jsResp.OK {
				jsErr = fmt.Errorf("JS 扩展解析失败")
			}
		}
	}
	finished := make(chan struct{})
	go func() {
		wg.Wait()
		close(finished)
	}()
	select {
	case <-workCtx.Done():
		return
	case <-finished:
	}
	if workCtx.Err() != nil {
		return
	}

	// Type 1 (macCMS): one source per play line, with the full episode list.
	for _, i := range cmsTargets {
		c := cmsCands[i]
		site := cmsSites[i]
		res := cmsRes[i]
		if res.err != nil {
			skipped = append(skipped, skippedErr{SiteName: site.Name, Error: trimText(res.err.Error(), 120)})
			continue
		}
		detailID := newMediaIdentity(res.meta["title"], res.meta["year"], res.meta["typeName"])
		candidateID := newMediaIdentity(c.Title, c.Year, c.TypeName)
		if selected.conflict(detailID) || candidateID.conflict(detailID) {
			skipped = append(skipped, skippedErr{SiteName: site.Name, Error: "CMS 详情片名、年份或媒体类型与所选身份冲突"})
			continue
		}
		if len(res.lines) == 0 {
			skipped = append(skipped, skippedErr{SiteName: site.Name, Error: "未解析到播放线路"})
			continue
		}
		remarks := strings.TrimSpace(c.Remarks)
		if remarks == "" && res.meta != nil {
			remarks = res.meta["remarks"]
		}
		if posterHint == "" {
			if p := strings.TrimSpace(c.Pic); p != "" {
				posterHint = p
			} else if res.meta != nil {
				posterHint = strings.TrimSpace(res.meta["pic"])
			}
		}
		added := 0
		for li, line := range res.lines {
			if li >= 8 || len(built) >= 24 {
				break
			}
			if len(line.Episodes) == 0 {
				continue
			}
			// 仅保留直链媒体（m3u8/mp4 等），跳过 xx 云播分享页等非直链线路
			eps := make([]Episode, 0, len(line.Episodes))
			for _, e := range line.Episodes {
				u := strings.TrimSpace(e.URL)
				if u == "" || !looksLikeDirectMedia(u) {
					continue
				}
				if len(eps) >= 240 {
					break
				}
				eps = append(eps, Episode{Name: strings.TrimSpace(e.Name), URL: u})
			}
			if len(eps) == 0 {
				continue
			}
			ep := eps[0]
			if seenURL[ep.URL] {
				continue
			}
			seenURL[ep.URL] = true
			label := site.Name + " · " + line.Name
			notes := fmt.Sprintf("来源：%s（macCMS）", site.SkillName)
			if len(eps) > 1 {
				notes += fmt.Sprintf(" · 共 %d 集 · 无历史默认播放最新一集", len(eps))
			} else if remarks != "" {
				notes += " · " + remarks
			}
			// 同一站点最多保留 4 条线路
			if added >= 4 {
				break
			}
			added++
			built = append(built, xptxBuiltSource{
				site: site, label: label, url: ep.URL,
				quality:  detectQualityHint(line.Name + " " + remarks + " " + ep.Name),
				notes:    notes,
				episodes: eps,
				siteKey:  site.Key,
				pageURL:  xptxSourcePageURL(site, c.VodID),
			})
		}
		if added == 0 {
			skipped = append(skipped, skippedErr{SiteName: site.Name, Error: "仅解析到非直链播放页（云播等），已跳过"})
		}
	}
	// Type 3 (XPTX JS): one source per extension, carrying its full episode list.
	if len(jsTargets) > 0 {
		if jsErr != nil {
			for _, t := range jsTargets {
				key, _ := t["key"].(string)
				if site := jsSiteByKey[key]; site != nil {
					skipped = append(skipped, skippedErr{SiteName: site.Name, Error: trimText(jsErr.Error(), 120)})
				}
			}
		} else {
			for i := range jsResp.Results {
				res := &jsResp.Results[i]
				site := jsSiteByKey[res.Key]
				cand := jsCandByKey[res.Key]
				if site == nil {
					continue
				}
				if !res.OK || len(res.URLs) == 0 {
					msg := res.Error
					if msg == "" {
						msg = "未解析到播放地址"
					}
					skipped = append(skipped, skippedErr{SiteName: site.Name, Error: trimText(msg, 120)})
					continue
				}
				if len(built) >= 24 {
					break
				}
				u := res.URLs[0]
				if seenURL[u] {
					continue
				}
				seenURL[u] = true
				if posterHint == "" && cand != nil {
					posterHint = strings.TrimSpace(cand.Pic)
				}
				eps := make([]Episode, 0, len(res.Episodes))
				for ei, e := range res.Episodes {
					if len(eps) >= 240 {
						break
					}
					ex := e.Ext
					if len(bytes.TrimSpace(ex)) == 0 {
						ex = json.RawMessage(`{}`)
					}
					ep := Episode{Name: strings.TrimSpace(e.Name), Ext: ex}
					if ei == 0 {
						ep.URL = u
					}
					eps = append(eps, ep)
				}
				if len(eps) == 0 {
					eps = []Episode{{Name: "正片", URL: u}}
				}
				trackName := strings.TrimSpace(res.Track.Group)
				if trackName == "" {
					trackName = strings.TrimSpace(res.Track.Name)
				}
				if trackName == "" {
					trackName = "默认线路"
				}
				remarks := ""
				if cand != nil {
					remarks = strings.TrimSpace(cand.Remarks)
				}
				notes := fmt.Sprintf("来源：%s（XPTX JS 扩展）", site.SkillName)
				if len(eps) > 1 {
					notes += fmt.Sprintf(" · 共 %d 集 · 无历史默认播放最新一集", len(eps))
				} else if remarks != "" {
					notes += " · " + remarks
				}
				pageURL := xptxSourcePageURL(site, "")
				built = append(built, xptxBuiltSource{
					site: site, label: site.Name + " · " + trackName, url: u,
					quality:  detectQualityHint(trackName + " " + remarks),
					notes:    notes,
					headers:  sanitizeSourceHeaders(res.Headers),
					episodes: eps,
					siteKey:  site.Key,
					pageURL:  pageURL,
				})
			}
		}
	}

	if len(built) == 0 {
		msg := "未能从所选站点解析到可用播放地址"
		if len(skipped) > 0 {
			msg += "：" + skipped[0].SiteName + "（" + skipped[0].Error + "）"
		}
		writeErr(w, 502, msg)
		return
	}
	// Do not promote an isolated unknown card into a known title using detail
	// metadata: its search identity and namespace must remain stable.
	yearInt, _ := strconv.Atoi(selected.Year)
	h := sha1.Sum([]byte(selected.key(isolation)))
	titleID := "xptv-" + hex.EncodeToString(h[:6])
	dynTitle := &Title{
		ID: titleID, Title: title, Year: yearInt,
		Description: fmt.Sprintf("由「搜片对比」从已配置的 XPTX 源站聚合生成，共 %d 个候选源；播放页可测速对比。", len(built)),
		License:     "配置源聚合",
		Tags:        []string{"搜片对比", "多源聚合"},
		Poster:      posterHint,
		SkillID:     xptvSearchSkillID, SkillName: "搜片对比", Dynamic: true,
	}
	if selected.Kind != "" {
		dynTitle.Genres = []string{selected.Kind}
	}
	srcs := make([]*Source, 0, len(built))
	for _, b := range built {
		sh := sha1.Sum([]byte(b.site.Key + "|" + b.label + "|" + b.url))
		sid := titleID + "#" + hex.EncodeToString(sh[:5])
		kind := detectKind(b.url)
		srcs = append(srcs, &Source{
			ID: sid, TitleID: titleID, SkillID: xptvSearchSkillID, Label: b.label,
			Kind: kind, URL: b.url, Quality: b.quality, Notes: b.notes, Headers: b.headers,
			Enabled: true, InSkill: true, SiteKey: b.siteKey, PageURL: b.pageURL, Episodes: b.episodes,
		})
	}
	a.db.ReplaceDynamicTitle(dynTitle, srcs)
	writeJSON(w, 200, map[string]any{
		"ok": true, "titleId": titleID, "title": title, "sourceCount": len(srcs), "skipped": skipped,
	})
}

// ---------- /api/xptx/status ----------

func (a *App) handleXptxStatus(w http.ResponseWriter, r *http.Request) {
	skillsMap := a.xptxSnapshot()
	ids := make([]string, 0, len(skillsMap))
	for id := range skillsMap {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	type skillView struct {
		ID             string `json:"id"`
		Name           string `json:"name"`
		URL            string `json:"url"`
		IncludeAdult   bool   `json:"includeAdult"`
		TimeoutSec     int    `json:"timeoutSec"`
		Disabled       bool   `json:"disabled,omitempty"`
		SiteCount      int    `json:"siteCount"`
		AdultSiteCount int    `json:"adultSiteCount"`
		AdsSiteCount   int    `json:"adsSiteCount"`
		ActiveCount    int    `json:"activeCount"`
		CMS            int    `json:"cms"`
		JS             int    `json:"js"`
	}
	list := make([]skillView, 0, len(ids))
	activeSites, adultSites, adsSites := 0, 0, 0
	for _, id := range ids {
		sk := skillsMap[id]
		sv := skillView{
			ID: sk.ID, Name: sk.Name, URL: sk.URL, IncludeAdult: sk.IncludeAdult,
			TimeoutSec: sk.TimeoutSec, Disabled: sk.Disabled, SiteCount: len(sk.Sites),
		}
		for _, s := range sk.Sites {
			if s.Adult {
				sv.AdultSiteCount++
				adultSites++
			}
			if s.Ads {
				sv.AdsSiteCount++
				adsSites++
			}
			if s.Type == 1 {
				sv.CMS++
			} else if s.Type == 3 {
				sv.JS++
			}
			if !sk.Disabled && s.Enabled && s.Searchable && s.Supported && (!s.Adult || sk.IncludeAdult) {
				sv.ActiveCount++
				activeSites++
			}
		}
		list = append(list, sv)
	}
	node, runtimeOK := a.xptxRuntimeStatus(r.Context())
	writeJSON(w, 200, map[string]any{
		"jsRuntime":   runtimeOK,
		"nodePath":    node,
		"runnerPath":  a.xptxRunnerPath(),
		"activeSites": activeSites,
		"adultSites":  adultSites,
		"adsSites":    adsSites,
		"skills":      list,
	})
}

// ---------- /api/xptx/config ----------

func (a *App) handleXptxConfig(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ID           string `json:"id"`
		IncludeAdult *bool  `json:"includeAdult"`
		Disabled     *bool  `json:"disabled"`
		TimeoutSec   *int   `json:"timeoutSec"`
	}
	if err := readJSON(r, &body, 1<<16); err != nil {
		writeErr(w, 400, "请求格式错误")
		return
	}
	id := strings.TrimSpace(body.ID)
	if !skillIDRe.MatchString(id) {
		writeErr(w, 400, "skill id 不合法")
		return
	}
	path := filepath.Join(a.skillsDir, id+".json")
	raw, err := os.ReadFile(path)
	if err != nil {
		writeErr(w, 404, "Skill 不存在")
		return
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		writeErr(w, 500, "Skill 文件解析失败")
		return
	}
	if t, _ := m["type"].(string); t != "xptx" {
		writeErr(w, 400, "仅 xptx 类型 Skill 支持该配置")
		return
	}
	if body.IncludeAdult != nil {
		if *body.IncludeAdult {
			m["includeAdult"] = true
		} else {
			delete(m, "includeAdult")
		}
	}
	if body.Disabled != nil {
		if *body.Disabled {
			m["disabled"] = true
		} else {
			delete(m, "disabled")
		}
	}
	if body.TimeoutSec != nil {
		ts := *body.TimeoutSec
		if ts < 3 {
			ts = 3
		}
		if ts > 60 {
			ts = 60
		}
		m["timeoutSec"] = ts
	}
	out, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		writeErr(w, 500, "编码失败")
		return
	}
	if err := os.WriteFile(path, out, 0644); err != nil {
		writeErr(w, 500, "写入失败: "+err.Error())
		return
	}
	if err := a.LoadSkills(); err != nil {
		writeErr(w, 500, "重新加载失败: "+err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}
