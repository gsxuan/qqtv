package main

import (
	"bytes"
	"context"
	"embed"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// 内置站点目录与解析线路来自 iodefog/VipVideo（https://github.com/iodefog/VipVideo，MIT License）。
// QQTV 仅做入口聚合与第三方解析地址拼接，不破解、不绕过鉴权、不托管任何影视资源。

//go:embed vip_defaults.json
var vipDefaultsFS embed.FS

const (
	vipMaxPlatforms = 200
	vipMaxLines     = 100
	vipMaxBodyBytes = 2 << 20
	vipFetchTimeout = 18 * time.Second
	vipMaxDepth     = 2
	vipUserAgent    = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	vipMobileUA     = "Mozilla/5.0 (Linux; Android 13; Pixel 7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Mobile Safari/537.36"

	vipTencentSearchURL = "https://pbaccess.video.qq.com/trpc.videosearch.mobile_search.MultiTerminalSearch/MbSearch"
	vipIQiyiSearchURL   = "https://search.video.iqiyi.com/o"
	vipYoukuSearchURL   = "https://search.youku.com/api/search"
)

var vipPlatformNames = map[string]string{
	"tencent": "腾讯视频",
	"iqiyi":   "爱奇艺",
	"youku":   "优酷",
	"mango":   "芒果TV",
}

// 仅保留可搜索且适合 VIP 解析的剧集类型（过滤 UGC / 资讯等噪音结果）。
var vipAllowedTypes = map[string]bool{
	"电视剧": true, "电影": true, "综艺": true, "动漫": true, "动画": true,
	"纪录片": true, "少儿": true, "短剧": true, "戏剧": true, "演唱会": true,
	"原创": true, "漫剧": true,
}

var (
	vipHTMLTagRe  = regexp.MustCompile(`<[^>]*>`)
	vipEpisodesRe = regexp.MustCompile(`(?:共|全)\s*(\d{1,4})\s*集|(\d{1,4})\s*集全`)
	vipYearRe     = regexp.MustCompile(`^(19|20)\d{2}$`)
)

type vipCategory struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type VipPlatform struct {
	Name     string `json:"name"`
	URL      string `json:"url"`
	Category string `json:"category"`
	CanVip   int    `json:"canvip,omitempty"`
}

type VipLine struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

type vipDefaultFile struct {
	CategoryList []vipCategory `json:"categorylist"`
	PlatformList []VipPlatform `json:"platformlist"`
	List         []VipLine     `json:"list"`
}

var vipDefaults = func() vipDefaultFile {
	raw, err := vipDefaultsFS.ReadFile("vip_defaults.json")
	if err != nil {
		return vipDefaultFile{}
	}
	var out vipDefaultFile
	if err := json.Unmarshal(raw, &out); err != nil {
		return vipDefaultFile{}
	}
	return out
}()

var vipDefaultCategories = func() map[string]bool {
	m := make(map[string]bool, len(vipDefaults.CategoryList))
	for _, c := range vipDefaults.CategoryList {
		if c.ID != "" && c.ID != "all" {
			m[c.ID] = true
		}
	}
	return m
}()

var (
	vipMediaURLRe    = regexp.MustCompile(`(?i)https?://[A-Za-z0-9._~:/?#\[\]@!$&'()*+,;=%-]+\.(?:m3u8|mp4)(?:\?[A-Za-z0-9._~:/?#\[\]@!$&'()*+,;=%-]*)?`)
	vipIframeRe      = regexp.MustCompile(`(?i)<iframe[^>]+src\s*=\s*["']([^"']+)["']`)
	vipMetaRefreshRe = regexp.MustCompile(`(?i)<meta[^>]+http-equiv\s*=\s*["']?refresh["']?[^>]+content\s*=\s*["'][^"']*url=([^"';]+)["']`)
	vipJSRedirectRe  = regexp.MustCompile(`(?i)location(?:\.href)?\s*=\s*["']([^"']+)["']|location\.replace\(\s*["']([^"']+)["']\s*\)`)
)

type vipConfigView struct {
	Categories []vipCategory `json:"categories"`
	Platforms  []VipPlatform `json:"platforms"`
	Lines      []VipLine     `json:"lines"`
	UpdatedAt  string        `json:"updatedAt,omitempty"`
	Custom     bool          `json:"custom"`
}

type vipService struct {
	app    *App
	client *http.Client
	// searchEndpoints allows tests to override the public search endpoints.
	searchEndpoints map[string]string
}

type vipSearchResult struct {
	Title        string  `json:"title"`
	URL          string  `json:"url"`
	Platform     string  `json:"platform"`
	PlatformName string  `json:"platformName"`
	Poster       string  `json:"poster,omitempty"`
	Type         string  `json:"type,omitempty"`
	Year         string  `json:"year,omitempty"`
	Episodes     int     `json:"episodes,omitempty"`
	Score        float64 `json:"score,omitempty"`
}

type vipCompareResult struct {
	LineIndex     int     `json:"lineIndex"`
	Name          string  `json:"name"`
	OK            bool    `json:"ok"`
	Mode          string  `json:"mode,omitempty"`
	Kind          string  `json:"kind,omitempty"`
	TTFBMs        int     `json:"ttfbMs,omitempty"`
	Ms            int     `json:"ms"`
	TotalMs       int     `json:"totalMs,omitempty"`
	Kbps          int     `json:"kbps,omitempty"`
	QualityHeight int     `json:"qualityHeight,omitempty"`
	QualityLabel  string  `json:"qualityLabel,omitempty"`
	BandwidthKbps int     `json:"bandwidthKbps,omitempty"`
	ParseURL      string  `json:"parseUrl,omitempty"`
	PlayURL       string  `json:"playUrl,omitempty"`
	Error         string  `json:"error,omitempty"`
	Score         float64 `json:"score,omitempty"`
}

func newVipService(app *App) *vipService {
	tr := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           app.safeDialContext,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 12 * time.Second,
		MaxIdleConns:          16,
		IdleConnTimeout:       60 * time.Second,
	}
	return &vipService{
		app: app,
		client: &http.Client{
			Transport: tr,
			Timeout:   vipFetchTimeout,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) >= 6 {
					return errors.New("解析线路重定向次数过多")
				}
				return nil
			},
		},
	}
}

func (a *App) vipService() *vipService {
	a.vipMu.Lock()
	defer a.vipMu.Unlock()
	if a.vipSvc == nil {
		a.vipSvc = newVipService(a)
	}
	return a.vipSvc
}

func vipClonePlatforms(in []VipPlatform) []VipPlatform {
	return append([]VipPlatform(nil), in...)
}

func vipCloneLines(in []VipLine) []VipLine {
	return append([]VipLine(nil), in...)
}

// vipEffectiveConfig 合并用户保存的配置与 VipVideo 内置默认值。
func vipEffectiveConfig(stored VipConfig) (platforms []VipPlatform, lines []VipLine, custom bool) {
	custom = len(stored.Platforms) > 0 || len(stored.Lines) > 0
	platforms = vipClonePlatforms(stored.Platforms)
	lines = vipCloneLines(stored.Lines)
	if len(platforms) == 0 {
		platforms = vipClonePlatforms(vipDefaults.PlatformList)
	}
	if len(lines) == 0 {
		lines = vipCloneLines(vipDefaults.List)
	}
	return platforms, lines, custom
}

func vipSanitizePlatforms(in []VipPlatform) ([]VipPlatform, error) {
	if len(in) == 0 {
		return nil, errors.New("至少保留一个站点")
	}
	if len(in) > vipMaxPlatforms {
		return nil, fmt.Errorf("站点数量不能超过 %d 个", vipMaxPlatforms)
	}
	out := make([]VipPlatform, 0, len(in))
	for _, p := range in {
		p.Name = strings.TrimSpace(p.Name)
		p.URL = strings.TrimSpace(p.URL)
		p.Category = strings.TrimSpace(p.Category)
		if p.Name == "" || len([]rune(p.Name)) > 60 {
			return nil, errors.New("站点名称不能为空且不超过 60 个字符")
		}
		if !vipDefaultCategories[p.Category] {
			return nil, fmt.Errorf("站点「%s」的分类不合法", p.Name)
		}
		if len(p.URL) > 2048 || strings.ContainsAny(p.URL, " \t\r\n") {
			return nil, fmt.Errorf("站点「%s」的链接不合法", p.Name)
		}
		u, err := url.Parse(p.URL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return nil, fmt.Errorf("站点「%s」的链接需为 http/https 地址", p.Name)
		}
		if p.CanVip != 1 {
			p.CanVip = 0
		}
		out = append(out, p)
	}
	return out, nil
}

func vipSanitizeLines(in []VipLine) ([]VipLine, error) {
	if len(in) == 0 {
		return nil, errors.New("至少保留一条解析线路")
	}
	if len(in) > vipMaxLines {
		return nil, fmt.Errorf("解析线路不能超过 %d 条", vipMaxLines)
	}
	out := make([]VipLine, 0, len(in))
	for _, l := range in {
		l.Name = strings.TrimSpace(l.Name)
		l.URL = strings.TrimSpace(l.URL)
		if l.Name == "" || len([]rune(l.Name)) > 60 {
			return nil, errors.New("解析线路名称不能为空且不超过 60 个字符")
		}
		if l.URL != "" {
			if len(l.URL) > 500 || strings.ContainsAny(l.URL, " \t\r\n") {
				return nil, fmt.Errorf("解析线路「%s」的地址不合法", l.Name)
			}
			u, err := url.Parse(l.URL)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
				return nil, fmt.Errorf("解析线路「%s」的地址需为 http/https 地址，留空表示原地址", l.Name)
			}
		}
		out = append(out, l)
	}
	return out, nil
}

// composeVipParseURL 与 VipVideo 的线路拼接一致：以 ? = & 结尾的模板直接拼接原始目标地址。
func composeVipParseURL(lineURL, target string) string {
	lineURL = strings.TrimSpace(lineURL)
	if lineURL == "" {
		return target
	}
	if strings.HasSuffix(lineURL, "?") || strings.HasSuffix(lineURL, "=") || strings.HasSuffix(lineURL, "&") {
		return lineURL + target
	}
	if strings.Contains(lineURL, "?") {
		return lineURL + "&url=" + target
	}
	return lineURL + "?url=" + target
}

func normalizeVipText(s string) string {
	if strings.Contains(s, `\/`) {
		s = strings.ReplaceAll(s, `\/`, `/`)
	}
	replacer := strings.NewReplacer(
		`\u002F`, `/`, `\u002f`, `/`,
		`\u003A`, `:`, `\u003a`, `:`,
		`\u0026`, `&`,
		`&amp;`, `&`,
	)
	return replacer.Replace(s)
}

func vipIsM3U8(u string) bool {
	low := strings.ToLower(u)
	if i := strings.IndexAny(low, "?#"); i >= 0 {
		low = low[:i]
	}
	return strings.HasSuffix(low, ".m3u8")
}

func vipIsMP4(u string) bool {
	low := strings.ToLower(u)
	if i := strings.IndexAny(low, "?#"); i >= 0 {
		low = low[:i]
	}
	return strings.HasSuffix(low, ".mp4")
}

func vipLooksLikeMedia(u, contentType string) bool {
	if vipIsM3U8(u) || vipIsMP4(u) {
		return true
	}
	ct := strings.ToLower(contentType)
	return strings.Contains(ct, "mpegurl") || strings.HasPrefix(ct, "video/")
}

func vipExtractMediaURLs(text string) []string {
	matches := vipMediaURLRe.FindAllString(text, -1)
	seen := make(map[string]bool, len(matches))
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		m = strings.TrimRight(m, ".,;")
		if seen[m] {
			continue
		}
		u, err := url.Parse(m)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			continue
		}
		seen[m] = true
		out = append(out, m)
	}
	return out
}

func vipPickMedia(urls []string) string {
	for _, u := range urls {
		if vipIsM3U8(u) {
			return u
		}
	}
	for _, u := range urls {
		if vipIsMP4(u) {
			return u
		}
	}
	return ""
}

func vipOrigin(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

func (s *vipService) fetchPage(ctx context.Context, rawURL, referer string) (finalURL, contentType string, body []byte, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", "", nil, errors.New("解析地址不合法")
	}
	req.Header.Set("User-Agent", vipUserAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/json;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9")
	if referer != "" {
		req.Header.Set("Referer", referer)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			return "", "", nil, errors.New("解析超时，请切换其他线路重试")
		}
		return "", "", nil, fmt.Errorf("请求解析线路失败：%v", err)
	}
	defer resp.Body.Close()
	finalURL = resp.Request.URL.String()
	contentType = strings.ToLower(resp.Header.Get("Content-Type"))
	if resp.StatusCode < 200 || resp.StatusCode >= 400 {
		return finalURL, contentType, nil, fmt.Errorf("解析线路返回 HTTP %d", resp.StatusCode)
	}
	if vipLooksLikeMedia(finalURL, contentType) {
		return finalURL, contentType, nil, nil
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, vipMaxBodyBytes+1))
	if err != nil {
		return finalURL, contentType, nil, fmt.Errorf("读取解析结果失败：%v", err)
	}
	if len(data) > vipMaxBodyBytes {
		data = data[:vipMaxBodyBytes]
	}
	return finalURL, contentType, data, nil
}

func vipMediaKind(mediaURL, contentType string) string {
	if vipIsM3U8(mediaURL) {
		return "hls"
	}
	if vipIsMP4(mediaURL) {
		return "mp4"
	}
	ct := strings.ToLower(contentType)
	if strings.Contains(ct, "mpegurl") {
		return "hls"
	}
	return "mp4"
}

// resolve 按线路取回第三方解析页并尝试提取 m3u8 / mp4 播放地址。
func (s *vipService) resolve(ctx context.Context, line VipLine, target string) (mediaURL, parseURL, kind string, err error) {
	parseURL = composeVipParseURL(line.URL, target)
	if line.URL == "" && vipLooksLikeMedia(target, "") {
		return target, parseURL, vipMediaKind(target, ""), nil
	}
	referer := vipOrigin(target)
	visited := map[string]bool{}
	var walk func(pageURL string, depth int) (string, string, error)
	walk = func(pageURL string, depth int) (string, string, error) {
		u, perr := url.Parse(pageURL)
		if perr != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return "", "", errors.New("解析地址不合法")
		}
		if visited[pageURL] {
			return "", "", nil
		}
		visited[pageURL] = true
		finalURL, contentType, body, ferr := s.fetchPage(ctx, pageURL, referer)
		if ferr != nil {
			return "", "", ferr
		}
		if len(body) == 0 {
			if vipLooksLikeMedia(finalURL, contentType) {
				return finalURL, vipMediaKind(finalURL, contentType), nil
			}
			return "", "", errors.New("解析线路未返回内容")
		}
		text := normalizeVipText(string(body))
		if m := vipPickMedia(vipExtractMediaURLs(text)); m != "" {
			return m, vipMediaKind(m, ""), nil
		}
		if depth >= vipMaxDepth {
			return "", "", nil
		}
		base, _ := url.Parse(finalURL)
		resolveRef := func(ref string) string {
			ref = strings.TrimSpace(normalizeVipText(ref))
			if ref == "" {
				return ""
			}
			ru, rerr := url.Parse(ref)
			if rerr != nil {
				return ""
			}
			if base != nil {
				ru = base.ResolveReference(ru)
			}
			if ru.Scheme != "http" && ru.Scheme != "https" {
				return ""
			}
			return ru.String()
		}
		nexts := make([]string, 0, 4)
		for _, m := range vipIframeRe.FindAllStringSubmatch(text, -1) {
			nexts = append(nexts, resolveRef(m[1]))
		}
		for _, m := range vipMetaRefreshRe.FindAllStringSubmatch(text, -1) {
			nexts = append(nexts, resolveRef(m[1]))
		}
		for _, m := range vipJSRedirectRe.FindAllStringSubmatch(text, -1) {
			ref := m[1]
			if ref == "" {
				ref = m[2]
			}
			nexts = append(nexts, resolveRef(ref))
		}
		for _, next := range nexts {
			if next == "" {
				continue
			}
			if media, k, werr := walk(next, depth+1); werr == nil && media != "" {
				return media, k, nil
			}
		}
		return "", "", nil
	}
	media, mediaKind, rerr := walk(parseURL, 0)
	if rerr != nil {
		return "", parseURL, "", rerr
	}
	if media == "" {
		return "", parseURL, "", errors.New("未在解析结果中找到可播放的 m3u8 / mp4 地址，请切换线路重试或打开解析页")
	}
	mu, merr := url.Parse(media)
	if merr != nil || (mu.Scheme != "http" && mu.Scheme != "https") || mu.Host == "" {
		return "", parseURL, "", errors.New("解析结果中的播放地址不合法")
	}
	return media, parseURL, mediaKind, nil
}

// ---------- 平台剧集搜索 ----------

func vipStr(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case json.Number:
		return x.String()
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case bool:
		if x {
			return "true"
		}
		return "false"
	}
	return ""
}

func vipFloat(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case json.Number:
		f, _ := x.Float64()
		return f
	case string:
		f, _ := strconv.ParseFloat(strings.TrimSpace(x), 64)
		return f
	}
	return 0
}

func vipMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func vipArr(v any) []any {
	a, _ := v.([]any)
	return a
}

func vipCleanTitle(s string) string {
	s = vipHTMLTagRe.ReplaceAllString(s, "")
	s = html.UnescapeString(s)
	return strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(s, "\n", " "), "\r", " "))
}

func vipTypeAllowed(t string) bool {
	t = strings.TrimSpace(t)
	if t == "" {
		return true
	}
	return vipAllowedTypes[t]
}

func vipHTTPS(raw string) string {
	s := strings.TrimSpace(raw)
	if strings.HasPrefix(s, "//") {
		return "https:" + s
	}
	if strings.HasPrefix(strings.ToLower(s), "http://") {
		return "https://" + s[len("http://"):]
	}
	return s
}

func vipPlatformForURL(raw string) (string, string) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return "", ""
	}
	h := strings.ToLower(u.Hostname())
	switch {
	case h == "qq.com" || strings.HasSuffix(h, ".qq.com"):
		return "tencent", vipPlatformNames["tencent"]
	case h == "iqiyi.com" || strings.HasSuffix(h, ".iqiyi.com"):
		return "iqiyi", vipPlatformNames["iqiyi"]
	case h == "youku.com" || strings.HasSuffix(h, ".youku.com"):
		return "youku", vipPlatformNames["youku"]
	case h == "mgtv.com" || strings.HasSuffix(h, ".mgtv.com"):
		return "mango", vipPlatformNames["mango"]
	}
	return "", ""
}

// vipUnwrapRedirect 解包腾讯搜索的 search_redirect 外链并把已知平台链接升级为 https。
func vipUnwrapRedirect(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	if (host == "v.qq.com" || strings.HasSuffix(host, ".qq.com")) && strings.Contains(u.Path, "search_redirect") {
		if t := strings.TrimSpace(u.Query().Get("url")); strings.HasPrefix(t, "http://") || strings.HasPrefix(t, "https://") {
			return vipHTTPS(t)
		}
	}
	if platform, _ := vipPlatformForURL(raw); platform != "" {
		if strings.HasPrefix(strings.ToLower(raw), "http://") {
			return vipHTTPS(raw)
		}
	}
	if u.Scheme == "https" || u.Scheme == "http" {
		return raw
	}
	return ""
}

func vipTencentTargetFromDataKey(dataKey string) string {
	if strings.TrimSpace(dataKey) == "" {
		return ""
	}
	q, err := url.ParseQuery(dataKey)
	if err != nil {
		return ""
	}
	vid := strings.TrimSpace(q.Get("vid"))
	if vid == "" || !regexp.MustCompile(`^[A-Za-z0-9_-]{4,64}$`).MatchString(vid) {
		return ""
	}
	return "https://v.qq.com/x/page/" + vid + ".html"
}

func (s *vipService) searchEndpoint(platform, def string) string {
	if s != nil && s.searchEndpoints != nil {
		if v := strings.TrimSpace(s.searchEndpoints[platform]); v != "" {
			return v
		}
	}
	return def
}

func (s *vipService) searchFetch(ctx context.Context, rawURL string, headers map[string]string) ([]byte, error) {
	rctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(rctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, errors.New("搜索地址不合法")
	}
	req.Header.Set("User-Agent", vipUserAgent)
	req.Header.Set("Accept", "application/json,text/plain,*/*")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		if errors.Is(rctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
			return nil, errors.New("搜索超时")
		}
		return nil, errors.New("搜索请求失败")
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("搜索接口返回 HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, errors.New("读取搜索结果失败")
	}
	return raw, nil
}

func (s *vipService) searchTencent(ctx context.Context, q string) ([]vipSearchResult, error) {
	u := s.searchEndpoint("tencent", vipTencentSearchURL) + "?query=" + url.QueryEscape(q) + "&page_num=0&page_size=20&vplatform=2"
	raw, err := s.searchFetch(ctx, u, map[string]string{
		"User-Agent": vipMobileUA, "Origin": "https://v.qq.com", "Referer": "https://v.qq.com/",
	})
	if err != nil {
		return nil, err
	}
	var root map[string]any
	if err := json.Unmarshal(raw, &root); err != nil {
		return nil, errors.New("腾讯视频搜索返回格式异常")
	}
	data := vipMap(root["data"])
	nl := vipMap(data["normalList"])
	list := vipArr(nl["itemList"])
	out := make([]vipSearchResult, 0, 12)
	seen := map[string]bool{}
	for _, iv := range list {
		v := vipMap(vipMap(iv)["videoInfo"])
		if v == nil {
			continue
		}
		typ := strings.TrimSpace(vipStr(v["typeName"]))
		if !vipTypeAllowed(typ) {
			continue
		}
		title := vipCleanTitle(vipStr(v["title"]))
		if title == "" {
			continue
		}
		target := ""
		for _, psv := range vipArr(v["playSites"]) {
			pm := vipMap(psv)
			for _, epv := range vipArr(pm["episodeInfoList"]) {
				em := vipMap(epv)
				cand := strings.TrimSpace(vipStr(em["url"]))
				if cand == "" {
					cand = strings.TrimSpace(vipStr(em["id"]))
				}
				if strings.HasPrefix(cand, "http://") || strings.HasPrefix(cand, "https://") {
					target = vipUnwrapRedirect(cand)
					if target != "" {
						break
					}
				}
			}
			if target != "" {
				break
			}
		}
		if target == "" {
			vd := vipMap(v["videoDoc"])
			if vd != nil {
				for _, cand := range []string{vipStr(vd["url"]), vipStr(vd["pageUrl"])} {
					if strings.HasPrefix(cand, "http://") || strings.HasPrefix(cand, "https://") {
						target = vipUnwrapRedirect(cand)
						if target != "" {
							break
						}
					}
				}
				if target == "" {
					if cid := strings.TrimSpace(vipStr(vd["cid"])); cid != "" && regexp.MustCompile(`^[A-Za-z0-9_-]{4,64}$`).MatchString(cid) {
						target = "https://v.qq.com/x/cover/" + cid + ".html"
					}
				}
				if target == "" {
					target = vipTencentTargetFromDataKey(vipStr(vd["dataKey"]))
				}
			}
		}
		if target == "" || seen[target] {
			continue
		}
		seen[target] = true
		platform, platformName := vipPlatformForURL(target)
		if platform == "" {
			platform, platformName = "tencent", vipPlatformNames["tencent"]
		}
		year := strings.TrimSpace(vipStr(v["year"]))
		if year == "0" || !vipYearRe.MatchString(year) {
			year = ""
		}
		out = append(out, vipSearchResult{
			Title: title, URL: target, Platform: platform, PlatformName: platformName,
			Poster: vipHTTPS(vipStr(v["imgUrl"])), Type: typ, Year: year,
		})
		if len(out) >= 12 {
			break
		}
	}
	return out, nil
}

func (s *vipService) searchIQiyi(ctx context.Context, q string) ([]vipSearchResult, error) {
	u := s.searchEndpoint("iqiyi", vipIQiyiSearchURL) + "?if=html5&key=" + url.QueryEscape(q) + "&pageNum=1&pageSize=20&pos=1"
	raw, err := s.searchFetch(ctx, u, map[string]string{
		"User-Agent": vipMobileUA, "Referer": "https://so.iqiyi.com/",
	})
	if err != nil {
		return nil, err
	}
	var root map[string]any
	if err := json.Unmarshal(raw, &root); err != nil {
		return nil, errors.New("爱奇艺搜索返回格式异常")
	}
	data := vipMap(root["data"])
	docs := vipArr(data["docinfos"])
	out := make([]vipSearchResult, 0, 12)
	seen := map[string]bool{}
	for _, dv := range docs {
		a := vipMap(vipMap(dv)["albumDocInfo"])
		if a == nil {
			continue
		}
		siteID := strings.ToLower(strings.TrimSpace(vipStr(a["siteId"])))
		link := vipUnwrapRedirect(vipStr(a["albumLink"]))
		if link == "" {
			continue
		}
		lu, lerr := url.Parse(link)
		if lerr != nil {
			continue
		}
		host := strings.ToLower(lu.Hostname())
		if siteID != "iqiyi" && !strings.HasSuffix(host, "iqiyi.com") {
			continue
		}
		if host == "so.iqiyi.com" || strings.Contains(lu.Path, "/links/") || !strings.HasSuffix(host, "iqiyi.com") {
			continue
		}
		channel := vipStr(a["channel"])
		typ := ""
		if i := strings.Index(channel, ","); i >= 0 {
			typ = strings.TrimSpace(channel[:i])
		} else {
			typ = strings.TrimSpace(channel)
		}
		if typ == "" || !vipTypeAllowed(typ) {
			continue
		}
		title := vipCleanTitle(vipStr(a["albumTitle"]))
		if title == "" || seen[link] {
			continue
		}
		seen[link] = true
		poster := vipStr(a["albumImg"])
		if poster == "" {
			poster = vipStr(a["albumVImage"])
		}
		year := strings.TrimSpace(vipStr(a["releaseDate"]))
		if len(year) >= 4 && vipYearRe.MatchString(year[:4]) {
			year = year[:4]
		} else {
			year = ""
		}
		episodes := int(vipFloat(a["itemTotalNumber"]))
		out = append(out, vipSearchResult{
			Title: title, URL: link, Platform: "iqiyi", PlatformName: vipPlatformNames["iqiyi"],
			Poster: vipHTTPS(poster), Type: typ, Year: year, Episodes: episodes, Score: vipFloat(a["douban_score"]),
		})
		if len(out) >= 12 {
			break
		}
	}
	return out, nil
}

func (s *vipService) searchYouku(ctx context.Context, q string) ([]vipSearchResult, error) {
	u := s.searchEndpoint("youku", vipYoukuSearchURL) + "?keyword=" + url.QueryEscape(q)
	raw, err := s.searchFetch(ctx, u, map[string]string{
		"User-Agent": vipUserAgent, "Referer": "https://www.youku.com/",
	})
	if err != nil {
		return nil, err
	}
	var root map[string]any
	if err := json.Unmarshal(raw, &root); err != nil {
		return nil, errors.New("优酷搜索返回格式异常")
	}
	comps := vipArr(root["pageComponentList"])
	out := make([]vipSearchResult, 0, 12)
	seen := map[string]bool{}
	for _, cv := range comps {
		cd := vipMap(vipMap(cv)["commonData"])
		if cd == nil {
			continue
		}
		title := vipCleanTitle(vipStr(vipMap(cd["titleDTO"])["displayName"]))
		if title == "" {
			continue
		}
		target := vipUnwrapRedirect(vipStr(vipMap(vipMap(cd["leftButtonDTO"])["action"])["value"]))
		if target == "" {
			target = vipUnwrapRedirect(vipStr(vipMap(cd["action"])["value"]))
		}
		if target == "" {
			continue
		}
		tu, terr := url.Parse(target)
		if terr != nil {
			continue
		}
		host := strings.ToLower(tu.Hostname())
		if !strings.HasSuffix(host, "youku.com") || (!strings.Contains(tu.Path, "v_show") && !strings.Contains(tu.Path, "v_play")) {
			continue
		}
		feature := vipStr(cd["feature"])
		parts := strings.Split(feature, "·")
		year, typ, episodes := "", "", 0
		for _, p := range parts {
			p = strings.TrimSpace(p)
			if p == "" {
				continue
			}
			if year == "" && vipYearRe.MatchString(p) {
				year = p
				continue
			}
			if typ == "" && vipAllowedTypes[p] {
				typ = p
			}
		}
		if typ == "" || !vipTypeAllowed(typ) {
			continue
		}
		if m := vipEpisodesRe.FindStringSubmatch(feature); m != nil {
			for _, g := range m[1:] {
				if n, nerr := strconv.Atoi(g); nerr == nil && n > 0 {
					episodes = n
					break
				}
			}
		}
		if seen[target] {
			continue
		}
		seen[target] = true
		poster := vipStr(vipMap(cd["posterDTO"])["vThumbUrl"])
		if poster == "" {
			poster = vipStr(cd["sourceImg"])
		}
		out = append(out, vipSearchResult{
			Title: title, URL: target, Platform: "youku", PlatformName: vipPlatformNames["youku"],
			Poster: vipHTTPS(poster), Type: typ, Year: year, Episodes: episodes,
		})
		if len(out) >= 12 {
			break
		}
	}
	return out, nil
}

// search 汇总各平台剧集搜索；单平台失败不影响其它平台。
func (s *vipService) search(ctx context.Context, q, platform string) ([]vipSearchResult, map[string]string) {
	type job struct {
		key string
		fn  func(context.Context, string) ([]vipSearchResult, error)
	}
	catalog := []job{
		{"tencent", s.searchTencent},
		{"iqiyi", s.searchIQiyi},
		{"youku", s.searchYouku},
	}
	picked := make([]job, 0, len(catalog))
	for _, jb := range catalog {
		if platform == "all" || platform == jb.key {
			picked = append(picked, jb)
		}
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	byPlatform := map[string][]vipSearchResult{}
	errs := map[string]string{}
	for _, jb := range picked {
		wg.Add(1)
		go func(jb job) {
			defer wg.Done()
			res, err := jb.fn(ctx, q)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				errs[jb.key] = err.Error()
				return
			}
			byPlatform[jb.key] = res
		}(jb)
	}
	wg.Wait()
	out := make([]vipSearchResult, 0, 24)
	for _, jb := range picked {
		out = append(out, byPlatform[jb.key]...)
	}
	if len(errs) == 0 {
		errs = nil
	}
	return out, errs
}

// ---------- 线路测速对比 ----------

func vipEmbedPageUsable(text, contentType string, n int) bool {
	if n < 200 {
		return false
	}
	ct := strings.ToLower(contentType)
	if ct != "" && !strings.Contains(ct, "html") && !strings.Contains(ct, "text") {
		return false
	}
	low := strings.ToLower(text)
	for _, bad := range []string{"just a moment", "cf-chl", "checking your browser", "江湖路远", "后会无期", "功能已下线", "接口已失效", "该解析已失效", "域名已过期", "站点已关闭"} {
		if strings.Contains(low, bad) {
			return false
		}
	}
	return strings.Contains(low, "<script") || strings.Contains(low, "<iframe") || strings.Contains(low, "<video") || strings.Contains(low, "player")
}

var (
	vipResolutionRe = regexp.MustCompile(`(?i)RESOLUTION=(\d+)x(\d+)`)
	vipBandwidthRe  = regexp.MustCompile(`(?i)(?:AVERAGE-)?BANDWIDTH=(\d+)`)
	vipNameAttrRe   = regexp.MustCompile(`(?i)NAME="([^"]+)"`)
	vipNameHeightRe = regexp.MustCompile(`(?i)(\d{3,4})\s*[pP]?`)
)

func vipQualityLabel(height int) string {
	switch {
	case height >= 2000:
		return "4K"
	case height >= 1300:
		return "2K"
	case height >= 1000:
		return "1080P"
	case height >= 680:
		return "720P"
	case height >= 450:
		return "480P"
	case height > 0:
		return strconv.Itoa(height) + "P"
	}
	return ""
}

func vipQualityBonus(height int) float64 {
	if height <= 0 {
		return 0
	}
	return math.Min(float64(height)/2, 1080)
}

// vipParseHLSVariants 从 HLS 主播放列表提取最高分辨率与对应档位带宽。
func vipParseHLSVariants(head []byte) (height, bandKbps int) {
	if !bytes.Contains(head, []byte("#EXTM3U")) {
		return 0, 0
	}
	bestH, bestBw := 0, 0
	for _, raw := range strings.Split(string(head), "\n") {
		line := strings.TrimSpace(raw)
		if !strings.HasPrefix(strings.ToUpper(line), "#EXT-X-STREAM-INF:") {
			continue
		}
		attrs := line[len("#EXT-X-STREAM-INF:"):]
		h := 0
		if m := vipResolutionRe.FindStringSubmatch(attrs); m != nil {
			h, _ = strconv.Atoi(m[2])
		}
		if h == 0 {
			if m := vipNameAttrRe.FindStringSubmatch(attrs); m != nil {
				name := strings.ToUpper(m[1])
				switch {
				case strings.Contains(name, "4K"), strings.Contains(name, "2160"):
					h = 2160
				case strings.Contains(name, "2K"), strings.Contains(name, "1440"):
					h = 1440
				case strings.Contains(name, "1080"):
					h = 1080
				case strings.Contains(name, "720"):
					h = 720
				case strings.Contains(name, "480"):
					h = 480
				case strings.Contains(name, "蓝光"), strings.Contains(name, "超清"):
					h = 1080
				case strings.Contains(name, "高清"):
					h = 720
				case strings.Contains(name, "标清"):
					h = 480
				default:
					if m2 := vipNameHeightRe.FindStringSubmatch(name); m2 != nil {
						if n, nerr := strconv.Atoi(m2[1]); nerr == nil && n >= 240 && n <= 4320 {
							h = n
						}
					}
				}
			}
		}
		bw := 0
		if m := vipBandwidthRe.FindStringSubmatch(attrs); m != nil {
			bw, _ = strconv.Atoi(m[1])
		}
		if h > bestH || (h == bestH && bw > bestBw) {
			bestH, bestBw = h, bw
		}
	}
	return bestH, bestBw / 1000
}

// vipParseMP4Height 从 MP4 头部扫描 tkhd 轨道信息，取最大视频轨高度。
func vipParseMP4Height(head []byte) int {
	best := 0
	pos := 0
	for pos < len(head) {
		idx := bytes.Index(head[pos:], []byte("tkhd"))
		if idx < 0 {
			break
		}
		ti := pos + idx
		pos = ti + 4
		if ti+8 > len(head) {
			continue
		}
		version := head[ti+4]
		off := ti + 4 + 76
		if version == 1 {
			off = ti + 4 + 88
		}
		if off+8 > len(head) {
			continue
		}
		w := int(binary.BigEndian.Uint32(head[off:off+4]) >> 16)
		h := int(binary.BigEndian.Uint32(head[off+4:off+8]) >> 16)
		if w >= 64 && h >= 64 && w < 20000 && h < 20000 && h > best {
			best = h
		}
	}
	return best
}

func vipStreamQuality(mediaURL string, head []byte) (height int, label string, bandKbps int) {
	if vipIsM3U8(mediaURL) || (len(head) >= 7 && bytes.HasPrefix(head, []byte("#EXTM3U"))) {
		h, bw := vipParseHLSVariants(head)
		return h, vipQualityLabel(h), bw
	}
	if h := vipParseMP4Height(head); h > 0 {
		return h, vipQualityLabel(h), 0
	}
	return 0, "", 0
}

func (s *vipService) probeVipMedia(ctx context.Context, mediaURL, referer string) (ttfbMs, kbps int, head []byte) {
	pctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(pctx, http.MethodGet, mediaURL, nil)
	if err != nil {
		return 0, 0, nil
	}
	req.Header.Set("User-Agent", vipUserAgent)
	req.Header.Set("Accept", "*/*")
	if referer != "" {
		req.Header.Set("Referer", referer)
	}
	start := time.Now()
	resp, err := s.client.Do(req)
	if err != nil {
		return 0, 0, nil
	}
	defer resp.Body.Close()
	ttfbMs = int(time.Since(start).Milliseconds())
	if resp.StatusCode >= 400 {
		return ttfbMs, 0, nil
	}
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	elapsed := time.Since(start)
	if len(data) > 0 && elapsed > 0 {
		kbps = int(float64(len(data)*8) / elapsed.Seconds() / 1000)
	}
	return ttfbMs, kbps, data
}

func (s *vipService) attachStreamResult(ctx context.Context, res vipCompareResult, mediaURL, parseURL, target string, ttfbMs, elapsedMs int) vipCompareResult {
	mu, err := url.Parse(mediaURL)
	if err != nil || (mu.Scheme != "http" && mu.Scheme != "https") || mu.Host == "" {
		res.Error = "解析结果中的播放地址不合法"
		return res
	}
	res.ParseURL = parseURL
	if elapsedMs <= 0 {
		elapsedMs = ttfbMs
	}
	if elapsedMs <= 0 {
		elapsedMs = 1
	}
	res.TotalMs = elapsedMs
	res.Ms = elapsedMs
	referer := vipOrigin(target)
	pttfb, kbps, head := s.probeVipMedia(ctx, mediaURL, referer)
	if pttfb > 0 && res.TTFBMs == 0 {
		res.TTFBMs = pttfb
	}
	if res.TTFBMs == 0 && ttfbMs > 0 {
		res.TTFBMs = ttfbMs
	}
	if res.TTFBMs <= 0 {
		res.TTFBMs = 1
	}
	res.Kbps = kbps
	res.QualityHeight, res.QualityLabel, res.BandwidthKbps = vipStreamQuality(mediaURL, head)
	kind := vipMediaKind(mediaURL, "")
	if s.app != nil && s.app.gw != nil {
		headers := map[string]string{"User-Agent": vipUserAgent}
		if referer != "" {
			headers["Referer"] = referer
		}
		name := res.Name
		if host := strings.TrimPrefix(strings.ToLower(mustURLHost(target)), "www."); host != "" {
			name += " · " + host
		}
		sess := s.app.gw.CreateTransientSession(name, mediaURL, kind, headers)
		res.PlayURL = "/g/" + sess.Token + "/start"
	}
	res.OK = true
	res.Mode = "stream"
	res.Kind = kind
	res.Score = 1000 + vipQualityBonus(res.QualityHeight) + math.Min(float64(res.Kbps)/25, 160) + math.Max(0, 80-float64(res.TTFBMs)/60)
	res.Error = ""
	return res
}

func mustURLHost(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return ""
	}
	return u.Hostname()
}

func (s *vipService) compareLine(ctx context.Context, idx int, line VipLine, target string) vipCompareResult {
	res := vipCompareResult{LineIndex: idx, Name: line.Name}
	lineURL := strings.TrimSpace(line.URL)
	if lineURL == "" {
		if vipLooksLikeMedia(target, "") {
			return s.attachStreamResult(ctx, res, target, target, target, 0, 0)
		}
		res.Error = "原地址不参与自动解析测速"
		return res
	}
	parseURL := composeVipParseURL(lineURL, target)
	res.ParseURL = parseURL
	start := time.Now()
	lctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(lctx, http.MethodGet, parseURL, nil)
	if err != nil {
		res.Error = "解析地址不合法"
		return res
	}
	req.Header.Set("User-Agent", vipUserAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/json;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9")
	if ref := vipOrigin(target); ref != "" {
		req.Header.Set("Referer", ref)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		res.Ms = int(time.Since(start).Milliseconds())
		if errors.Is(lctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
			res.Error = "解析线路超时"
		} else {
			res.Error = "请求解析线路失败"
		}
		return res
	}
	defer resp.Body.Close()
	ttfbMs := int(time.Since(start).Milliseconds())
	if ttfbMs <= 0 {
		ttfbMs = 1
	}
	res.TTFBMs = ttfbMs
	finalURL := resp.Request.URL.String()
	contentType := strings.ToLower(resp.Header.Get("Content-Type"))
	if resp.StatusCode < 200 || resp.StatusCode >= 400 {
		res.Ms = int(time.Since(start).Milliseconds())
		res.Error = fmt.Sprintf("解析线路返回 HTTP %d", resp.StatusCode)
		return res
	}
	if vipLooksLikeMedia(finalURL, contentType) {
		return s.attachStreamResult(ctx, res, finalURL, parseURL, target, ttfbMs, 0)
	}
	data, rerr := io.ReadAll(io.LimitReader(resp.Body, vipMaxBodyBytes+1))
	elapsed := int(time.Since(start).Milliseconds())
	if elapsed <= 0 {
		elapsed = 1
	}
	if rerr != nil {
		res.Ms = elapsed
		res.Error = "读取解析页失败"
		return res
	}
	if len(data) > vipMaxBodyBytes {
		data = data[:vipMaxBodyBytes]
	}
	text := normalizeVipText(string(data))
	if media := vipPickMedia(vipExtractMediaURLs(text)); media != "" {
		return s.attachStreamResult(ctx, res, media, parseURL, target, ttfbMs, elapsed)
	}
	if !vipEmbedPageUsable(text, contentType, len(data)) {
		res.Ms = elapsed
		res.Error = "解析页不可用（可能已失效或被拦截）"
		return res
	}
	res.OK = true
	res.Mode = "embed"
	res.Kind = "embed"
	res.TotalMs = elapsed
	res.Ms = elapsed
	res.Score = 500 + math.Max(0, 100-float64(ttfbMs)/30) + math.Max(0, 50-float64(elapsed)/80)
	return res
}

// ---------- HTTP handlers ----------

func (a *App) vipConfigView() vipConfigView {
	stored := a.db.GetVipConfig()
	platforms, lines, custom := vipEffectiveConfig(stored)
	return vipConfigView{
		Categories: append([]vipCategory(nil), vipDefaults.CategoryList...),
		Platforms:  platforms,
		Lines:      lines,
		UpdatedAt:  stored.UpdatedAt,
		Custom:     custom,
	}
}

func (a *App) handleVipConfigGet(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{"ok": true, "config": a.vipConfigView()})
}

func (a *App) handleVipConfigSave(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Platforms []VipPlatform `json:"platforms"`
		Lines     []VipLine     `json:"lines"`
	}
	if err := decodeJSONBody(r, &body, 512<<10); err != nil {
		writeErr(w, 400, "请求格式错误")
		return
	}
	platforms, err := vipSanitizePlatforms(body.Platforms)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	lines, err := vipSanitizeLines(body.Lines)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	a.db.UpdateVipConfig(func(c *VipConfig) {
		c.Platforms = platforms
		c.Lines = lines
	})
	writeJSON(w, 200, map[string]any{"ok": true, "config": a.vipConfigView()})
}

func (a *App) handleVipConfigReset(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeErr(w, 405, "method not allowed")
		return
	}
	a.db.ResetVipConfig()
	writeJSON(w, 200, map[string]any{"ok": true, "config": a.vipConfigView()})
}

func (a *App) handleVipSearch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		writeErr(w, 405, "method not allowed")
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" || len([]rune(q)) > 40 || strings.ContainsAny(q, "\r\n\t") {
		writeErr(w, 400, "请输入 1-40 个字符的剧名")
		return
	}
	platform := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("platform")))
	if platform == "" {
		platform = "all"
	}
	switch platform {
	case "all", "tencent", "iqiyi", "youku":
	default:
		writeErr(w, 400, "暂不支持该平台搜索")
		return
	}
	results, errs := a.vipService().search(r.Context(), q, platform)
	if results == nil {
		results = []vipSearchResult{}
	}
	writeJSON(w, 200, map[string]any{
		"ok": true, "query": q, "platform": platform, "results": results, "errors": errs,
	})
}

func (a *App) handleVipCompare(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeErr(w, 405, "method not allowed")
		return
	}
	var body struct {
		URL   string `json:"url"`
		Title string `json:"title"`
	}
	if err := decodeJSONBody(r, &body, 1<<16); err != nil {
		writeErr(w, 400, "请求格式错误")
		return
	}
	target := strings.TrimSpace(body.URL)
	if len(target) > 2048 || strings.ContainsAny(target, " \t\r\n") {
		writeErr(w, 400, "请填写合法的视频页面链接（http/https）")
		return
	}
	tu, err := url.Parse(target)
	if err != nil || (tu.Scheme != "http" && tu.Scheme != "https") || tu.Host == "" {
		writeErr(w, 400, "请填写合法的视频页面链接（http/https）")
		return
	}
	_, lines, _ := vipEffectiveConfig(a.db.GetVipConfig())
	if len(lines) == 0 {
		writeErr(w, 400, "暂无可用解析线路，请先添加或恢复默认")
		return
	}
	if a.gw == nil {
		writeErr(w, 503, "播放网关尚未就绪")
		return
	}
	svc := a.vipService()
	ctx, cancel := context.WithTimeout(r.Context(), 16*time.Second)
	defer cancel()
	results := make([]vipCompareResult, len(lines))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	for i := range lines {
		wg.Add(1)
		go func(idx int, line VipLine) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			results[idx] = svc.compareLine(ctx, idx, line, target)
		}(i, lines[i])
	}
	wg.Wait()
	sort.SliceStable(results, func(i, j int) bool {
		aOK, bOK := results[i].OK, results[j].OK
		if aOK != bOK {
			return aOK
		}
		if aOK && results[i].Score != results[j].Score {
			return results[i].Score > results[j].Score
		}
		if aOK && results[i].QualityHeight != results[j].QualityHeight {
			return results[i].QualityHeight > results[j].QualityHeight
		}
		if aOK && results[i].Ms != results[j].Ms {
			return results[i].Ms < results[j].Ms
		}
		return results[i].LineIndex < results[j].LineIndex
	})
	best := -1
	for i := range results {
		if results[i].OK {
			best = results[i].LineIndex
			break
		}
	}
	writeJSON(w, 200, map[string]any{
		"ok": true, "targetUrl": target, "title": strings.TrimSpace(body.Title),
		"results": results, "bestLineIndex": best,
	})
}

func (a *App) handleVipResolve(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeErr(w, 405, "method not allowed")
		return
	}
	var body struct {
		URL       string `json:"url"`
		LineIndex int    `json:"lineIndex"`
	}
	if err := decodeJSONBody(r, &body, 1<<16); err != nil {
		writeErr(w, 400, "请求格式错误")
		return
	}
	target := strings.TrimSpace(body.URL)
	if len(target) > 2048 || strings.ContainsAny(target, " \t\r\n") {
		writeErr(w, 400, "请填写合法的视频页面链接（http/https）")
		return
	}
	tu, err := url.Parse(target)
	if err != nil || (tu.Scheme != "http" && tu.Scheme != "https") || tu.Host == "" {
		writeErr(w, 400, "请填写合法的视频页面链接（http/https）")
		return
	}
	_, lines, _ := vipEffectiveConfig(a.db.GetVipConfig())
	if body.LineIndex < 0 || body.LineIndex >= len(lines) {
		writeErr(w, 400, "解析线路不存在，请刷新后重试")
		return
	}
	line := lines[body.LineIndex]
	if a.gw == nil {
		writeErr(w, 503, "播放网关尚未就绪")
		return
	}
	svc := a.vipService()
	ctx, cancel := context.WithTimeout(r.Context(), vipFetchTimeout+4*time.Second)
	defer cancel()
	mediaURL, parseURL, resolvedKind, rerr := svc.resolve(ctx, line, target)
	if rerr != nil {
		writeJSON(w, 502, map[string]any{"error": rerr.Error(), "parseUrl": parseURL, "line": map[string]any{"index": body.LineIndex, "name": line.Name}})
		return
	}
	headers := map[string]string{"User-Agent": vipUserAgent}
	if ref := vipOrigin(target); ref != "" {
		headers["Referer"] = ref
	}
	kind := "mp4"
	if resolvedKind == "hls" {
		kind = "hls"
	}
	host := strings.TrimPrefix(strings.ToLower(tu.Hostname()), "www.")
	name := line.Name
	if host != "" {
		name += " · " + host
	}
	sess := a.gw.CreateTransientSession(name, mediaURL, kind, headers)
	writeJSON(w, 200, map[string]any{
		"ok": true, "kind": kind, "name": name,
		"playUrl": "/g/" + sess.Token + "/start", "probeUrl": "/g/" + sess.Token + "/probe",
		"parseUrl": parseURL, "targetUrl": target,
		"line": map[string]any{"index": body.LineIndex, "name": line.Name},
	})
}
