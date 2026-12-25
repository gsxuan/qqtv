package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	dramaSourceHongguo     = "hongguo"
	dramaHongguoBase       = "https://hongguoduanju.com"
	dramaHongguoUA         = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	dramaMaxBodyBytes      = 8 << 20
	dramaDetailTTL         = 3 * time.Minute
	dramaSearchIndexTTL    = 10 * time.Minute
	dramaMaxDetailCache    = 300
	dramaPageSize          = 24
	dramaSearchResultLimit = 24
)

type dramaCategory struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type dramaSourceView struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

type dramaItem struct {
	ID          string   `json:"id"`
	Source      string   `json:"source"`
	SourceName  string   `json:"sourceName"`
	SourceID    string   `json:"sourceId"`
	Title       string   `json:"title"`
	Description string   `json:"description,omitempty"`
	Cover       string   `json:"cover,omitempty"`
	Episodes    int      `json:"episodes,omitempty"`
	FreeCount   int      `json:"freeEpisodes,omitempty"`
	Category    string   `json:"category,omitempty"`
	Tags        []string `json:"tags,omitempty"`
	Status      string   `json:"status,omitempty"`
	StatusLabel string   `json:"statusLabel,omitempty"`
	Score       string   `json:"score,omitempty"`
	Heat        string   `json:"heat,omitempty"`
	UpdatedAt   string   `json:"updatedAt,omitempty"`
	Year        string   `json:"year,omitempty"`
	License     string   `json:"license,omitempty"`
	Credit      string   `json:"credit,omitempty"`
	SourceURL   string   `json:"sourceUrl,omitempty"`
}

type dramaEpisode struct {
	ID          string `json:"id"`
	No          int    `json:"no"`
	Title       string `json:"title"`
	Playable    bool   `json:"playable"`
	DurationSec int    `json:"durationSec,omitempty"`
	Quality     string `json:"quality,omitempty"`
	Kind        string `json:"kind,omitempty"`
	MediaURL    string `json:"-"`
}

type dramaDetail struct {
	Drama            dramaItem      `json:"drama"`
	Episodes         []dramaEpisode `json:"episodes"`
	TotalEpisodes    int            `json:"totalEpisodes"`
	PlayableEpisodes int            `json:"playableEpisodes"`
}

type dramaDetailCacheEntry struct {
	detail  *dramaDetail
	expires time.Time
}

type dramaService struct {
	app          *App
	client       *http.Client
	base         string
	fediBase     string
	fediChannels []fediChannelDef
	mu           sync.Mutex
	details      map[string]*dramaDetailCacheEntry
	index        []dramaItem
	indexAt      time.Time
	fediIndex    []fediEntry
	fediIndexAt  time.Time
}

type dramaCategoryDef struct {
	ID   string
	Path string
	Name string
}

// Mainland-friendly official categories from hongguoduanju.com. Only these
// curated catalog pages are exposed.
var dramaCategoryDefs = []dramaCategoryDef{
	{"real-drama", "/category/real-drama", "真人剧"},
	{"real-drama/romance", "/category/real-drama/romance", "爱情"},
	{"real-drama/urban", "/category/real-drama/urban", "都市"},
	{"real-drama/costume", "/category/real-drama/costume", "古装"},
	{"real-drama/suspense", "/category/real-drama/suspense", "悬疑"},
	{"real-drama/fantasy", "/category/real-drama/fantasy", "玄幻"},
	{"real-drama/youth", "/category/real-drama/youth", "青春"},
	{"real-drama/comedy", "/category/real-drama/comedy", "喜剧"},
	{"real-drama/family", "/category/real-drama/family", "家庭"},
	{"real-drama/comeback", "/category/real-drama/comeback", "逆袭"},
	{"real-drama/cute-kids", "/category/real-drama/cute-kids", "萌宝"},
	{"real-drama/wonder", "/category/real-drama/wonder", "奇幻"},
	{"real-drama/sci-fi", "/category/real-drama/sci-fi", "科幻"},
	{"real-drama/thriller", "/category/real-drama/thriller", "惊悚"},
	{"real-drama/period", "/category/real-drama/period", "年代"},
	{"real-drama/action", "/category/real-drama/action", "动作"},
	{"comic-drama", "/category/comic-drama", "漫剧"},
	{"ai-drama", "/category/ai-drama", "AI剧"},
}

var dramaCategoryByID = func() map[string]dramaCategoryDef {
	m := map[string]dramaCategoryDef{}
	for _, def := range dramaCategoryDefs {
		m[def.ID] = def
	}
	return m
}()

const dramaDefaultCategory = "real-drama"

var (
	dramaHongguoSeriesRe = regexp.MustCompile(`^[0-9]{6,25}$`)
	dramaHongguoVidRe    = regexp.MustCompile(`^[A-Za-z0-9_-]{8,180}$`)
	dramaUnsafeTitleRe   = regexp.MustCompile(`(?i)(色情|情色|porn|nsfw|成人短剧|做爱|性爱|内射|口交|肛交|乱伦|\bnude\b|\bnudist\b|\bsex\b|\bsexual\b|\berotic\b|\bstag film\b|\bfetish\b|\bexploitation\b|\bxxx\b|\badult film\b)`)
)

func dramaTitleAllowed(title string) bool {
	title = strings.TrimSpace(title)
	if title == "" {
		return false
	}
	return !dramaUnsafeTitleRe.MatchString(title)
}

func newDramaService(app *App) *dramaService {
	tr := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           app.safeDialContext,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 15 * time.Second,
		MaxIdleConns:          16,
		IdleConnTimeout:       60 * time.Second,
	}
	return &dramaService{
		app: app, client: &http.Client{Transport: tr, Timeout: 25 * time.Second},
		base: dramaHongguoBase, fediBase: dramaFediBase, fediChannels: append([]fediChannelDef(nil), fediChannelDefs...),
		details: map[string]*dramaDetailCacheEntry{},
	}
}

func newDramaServiceForTest(app *App, client *http.Client, base string) *dramaService {
	base = strings.TrimRight(base, "/")
	var channels []fediChannelDef
	for _, def := range fediChannelDefs {
		if def.Base == "" {
			channels = append(channels, def)
		}
	}
	return &dramaService{
		app: app, client: client, base: base, fediBase: base, fediChannels: channels,
		details: map[string]*dramaDetailCacheEntry{},
	}
}

func (a *App) dramaService() *dramaService {
	a.dramaMu.Lock()
	defer a.dramaMu.Unlock()
	if a.dramaSvc == nil {
		a.dramaSvc = newDramaService(a)
	}
	return a.dramaSvc
}

func dramaCleanText(v any, maxRunes int) string {
	s := ""
	switch x := v.(type) {
	case string:
		s = strings.TrimSpace(x)
	case json.Number:
		s = x.String()
	case float64:
		s = strconv.FormatFloat(x, 'f', -1, 64)
	}
	if maxRunes > 0 {
		r := []rune(s)
		if len(r) > maxRunes {
			s = string(r[:maxRunes])
		}
	}
	return s
}

func dramaMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func dramaInt(v any) int {
	switch x := v.(type) {
	case json.Number:
		n, _ := strconv.Atoi(x.String())
		return n
	case float64:
		return int(x)
	case int:
		return x
	case string:
		n, _ := strconv.Atoi(strings.TrimSpace(x))
		return n
	}
	return 0
}

func dramaFloat(v any) float64 {
	switch x := v.(type) {
	case json.Number:
		f, _ := strconv.ParseFloat(x.String(), 64)
		return f
	case float64:
		return x
	case string:
		f, _ := strconv.ParseFloat(strings.TrimSpace(x), 64)
		return f
	}
	return 0
}

func dramaStr(v any) string {
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x)
	case json.Number:
		return x.String()
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case int:
		return strconv.Itoa(x)
	}
	return ""
}

func dramaCoverURL(v any) string {
	raw := dramaStr(v)
	if raw == "" {
		return ""
	}
	if strings.HasPrefix(raw, "//") {
		raw = "https:" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil || len(raw) > 2048 {
		return ""
	}
	return u.String()
}

func (s *dramaService) sources() []dramaSourceView {
	return []dramaSourceView{
		{ID: dramaSourceFedi, Name: "开放剧库", Description: "公版 / CC 授权 · 影片、纪录片与网络剧集 · 自动最高画质"},
		{ID: dramaSourceHongguo, Name: "红果短剧", Description: "官方剧库 · 真人剧 / 漫剧 / AI剧"},
	}
}

func (s *dramaService) listCategories() []dramaCategory {
	out := make([]dramaCategory, 0, len(dramaCategoryDefs))
	for _, def := range dramaCategoryDefs {
		out = append(out, dramaCategory{ID: def.ID, Name: def.Name})
	}
	return out
}

func (s *dramaService) categoriesForSource(source string) ([]dramaCategory, string, bool) {
	switch source {
	case dramaSourceFedi:
		return fediCategoryList(), fediDefaultCategory, true
	case dramaSourceHongguo:
		return s.listCategories(), dramaDefaultCategory, true
	default:
		return nil, "", false
	}
}

func (s *dramaService) fetchHTML(ctx context.Context, path string) (string, error) {
	if !strings.HasPrefix(path, "/") || strings.ContainsAny(path, "\r\n") {
		return "", errors.New("短剧请求路径无效")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.base+path, nil)
	if err != nil {
		return "", errors.New("无法创建短剧请求")
	}
	req.Header.Set("User-Agent", dramaHongguoUA)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/json;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9")
	req.Header.Set("Referer", s.base+"/")
	resp, err := s.client.Do(req)
	if err != nil {
		return "", errors.New("红果短剧连接失败，请稍后重试")
	}
	defer resp.Body.Close()
	data, readErr := io.ReadAll(io.LimitReader(resp.Body, dramaMaxBodyBytes+1))
	if readErr != nil || int64(len(data)) > dramaMaxBodyBytes {
		return "", errors.New("红果短剧返回内容过大或读取失败")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if resp.StatusCode == http.StatusNotFound {
			return "", errors.New("红果短剧未找到该内容")
		}
		return "", fmt.Errorf("红果短剧暂时不可用（HTTP %d）", resp.StatusCode)
	}
	return string(data), nil
}

func extractDramaJSON(html, key string) (any, error) {
	needle := `"` + key + `":`
	idx := strings.Index(html, needle)
	if idx < 0 {
		return nil, fmt.Errorf("missing %s", key)
	}
	start := idx + len(needle)
	for start < len(html) && (html[start] == ' ' || html[start] == '\t' || html[start] == '\r' || html[start] == '\n') {
		start++
	}
	dec := json.NewDecoder(strings.NewReader(html[start:]))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	return v, nil
}

func (s *dramaService) itemFromRow(v any) (dramaItem, error) {
	row := dramaMap(v)
	id := dramaStr(row["series_id"])
	title := dramaCleanText(row["series_name"], 160)
	if !dramaHongguoSeriesRe.MatchString(id) || title == "" || !dramaTitleAllowed(title) {
		return dramaItem{}, errors.New("红果短剧返回的条目无效")
	}
	desc := dramaCleanText(row["series_intro"], 4000)
	cover := dramaCoverURL(row["series_cover"])
	var tags []string
	if list, ok := row["tags"].([]any); ok {
		for _, raw := range list {
			tag := dramaCleanText(raw, 32)
			if tag != "" && len(tags) < 12 {
				tags = append(tags, tag)
			}
		}
	}
	category := ""
	if len(tags) > 0 {
		category = tags[0]
	}
	episodes := dramaInt(row["episode_cnt"])
	free := dramaInt(row["accessible_episode_cnt"])
	if vids, ok := row["vid_list"].([]any); ok && len(vids) > 0 {
		free = len(vids)
	}
	if free > episodes && episodes > 0 {
		free = episodes
	}
	statusLabel := dramaCleanText(row["episode_right_text"], 40)
	if statusLabel == "" && episodes > 0 {
		statusLabel = fmt.Sprintf("共%d集", episodes)
	}
	score := ""
	if rating := dramaFloat(row["rating"]); rating > 0 && rating <= 10 {
		score = strconv.FormatFloat(rating, 'f', -1, 64)
	}
	heat := dramaCleanText(dramaMap(row["hot_score_data"])["text"], 32)
	return dramaItem{
		ID: dramaSourceHongguo + ":" + id, Source: dramaSourceHongguo, SourceName: "红果短剧", SourceID: id,
		Title: title, Description: desc, Cover: cover, Episodes: episodes, FreeCount: free,
		Category: category, Tags: tags, StatusLabel: statusLabel, Score: score, Heat: heat,
	}, nil
}

func (s *dramaService) fetchCategoryPage(ctx context.Context, category string, page int) ([]dramaItem, int, int, int, error) {
	def, ok := dramaCategoryByID[category]
	if !ok {
		return nil, 0, 0, 0, errors.New("未知短剧分类")
	}
	if page < 1 || page > 1000 {
		return nil, 0, 0, 0, errors.New("页码不合法")
	}
	path := def.Path
	if page > 1 {
		path += "?page=" + strconv.Itoa(page)
	}
	html, err := s.fetchHTML(ctx, path)
	if err != nil {
		return nil, 0, 0, 0, err
	}
	rawList, err := extractDramaJSON(html, "recommendList")
	if err != nil {
		return nil, 0, 0, 0, errors.New("红果短剧分类数据格式无效")
	}
	list, ok := rawList.([]any)
	if !ok {
		return nil, 0, 0, 0, errors.New("红果短剧分类数据格式无效")
	}
	items := make([]dramaItem, 0, len(list))
	seen := map[string]bool{}
	for _, raw := range list {
		item, err := s.itemFromRow(raw)
		if err != nil || seen[item.ID] {
			continue
		}
		seen[item.ID] = true
		items = append(items, item)
	}
	total := len(items)
	pageSize := dramaPageSize
	totalPages := 1
	if pag, ok := func() (map[string]any, bool) {
		v, err := extractDramaJSON(html, "pagination")
		if err != nil {
			return nil, false
		}
		m, ok := v.(map[string]any)
		return m, ok
	}(); ok {
		if n := dramaInt(pag["total"]); n > 0 {
			total = n
		}
		if n := dramaInt(pag["pageSize"]); n > 0 && n <= 100 {
			pageSize = n
		}
		if n := dramaInt(pag["totalPages"]); n > 0 {
			totalPages = n
		} else if pageSize > 0 {
			totalPages = (total + pageSize - 1) / pageSize
		}
	}
	return items, total, pageSize, totalPages, nil
}

func (s *dramaService) rawDetail(ctx context.Context, seriesID string) (*dramaDetail, error) {
	if !dramaHongguoSeriesRe.MatchString(seriesID) {
		return nil, errors.New("短剧 ID 无效")
	}
	html, err := s.fetchHTML(ctx, "/detail?series_id="+url.QueryEscape(seriesID))
	if err != nil {
		if strings.Contains(err.Error(), "未找到") {
			return nil, err
		}
		return nil, err
	}
	raw, err := extractDramaJSON(html, "seriesDetail")
	if err != nil {
		return nil, errors.New("红果短剧详情数据格式无效")
	}
	row, ok := raw.(map[string]any)
	if !ok || dramaStr(row["series_id"]) != seriesID {
		return nil, errors.New("红果短剧未返回所请求的剧集")
	}
	item, err := s.itemFromRow(row)
	if err != nil {
		return nil, err
	}
	if social, ok := func() (map[string]any, bool) {
		v, err := extractDramaJSON(html, "seriesSocialInfo")
		if err != nil {
			return nil, false
		}
		m, ok := v.(map[string]any)
		return m, ok
	}(); ok {
		if item.Score == "" {
			if rating := dramaFloat(social["rating"]); rating > 0 && rating <= 10 {
				item.Score = strconv.FormatFloat(rating, 'f', -1, 64)
			}
		}
		if item.Heat == "" {
			item.Heat = dramaCleanText(dramaMap(social["hot_score_data"])["text"], 32)
		}
	}
	detail := &dramaDetail{Drama: item, Episodes: []dramaEpisode{}, TotalEpisodes: item.Episodes}
	playable := 0
	if vids, ok := row["vid_list"].([]any); ok {
		if len(vids) > 500 {
			vids = vids[:500]
		}
		for _, raw := range vids {
			vid := strings.TrimSpace(dramaStr(raw))
			if !dramaHongguoVidRe.MatchString(vid) {
				continue
			}
			playable++
			detail.Episodes = append(detail.Episodes, dramaEpisode{
				ID: vid, No: playable, Title: fmt.Sprintf("第%d集", playable), Playable: true,
			})
		}
	}
	if detail.TotalEpisodes < playable {
		detail.TotalEpisodes = playable
	}
	detail.PlayableEpisodes = playable
	lockedTotal := detail.TotalEpisodes
	if lockedTotal > 500 {
		lockedTotal = 500
	}
	for n := playable + 1; n <= lockedTotal; n++ {
		detail.Episodes = append(detail.Episodes, dramaEpisode{
			ID: "", No: n, Title: fmt.Sprintf("第%d集", n), Playable: false,
		})
	}
	if detail.TotalEpisodes == 0 {
		detail.TotalEpisodes = len(detail.Episodes)
	}
	return detail, nil
}

func dramaSourceIDValid(source, id string) bool {
	switch source {
	case dramaSourceHongguo:
		return dramaHongguoSeriesRe.MatchString(id)
	case dramaSourceFedi:
		return fediIDValid(id)
	default:
		return false
	}
}

func (s *dramaService) safeDetail(ctx context.Context, source, id string) (*dramaDetail, error) {
	if !dramaSourceIDValid(source, id) {
		return nil, errors.New("短剧 ID 无效")
	}
	key := source + ":" + id
	s.mu.Lock()
	if entry := s.details[key]; entry != nil && time.Now().Before(entry.expires) {
		cp := *entry.detail
		cp.Episodes = append([]dramaEpisode(nil), entry.detail.Episodes...)
		s.mu.Unlock()
		return &cp, nil
	}
	s.mu.Unlock()
	var detail *dramaDetail
	var err error
	if source == dramaSourceFedi {
		detail, err = s.rawFediDetail(ctx, id)
	} else {
		detail, err = s.rawDetail(ctx, id)
	}
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	if len(s.details) >= dramaMaxDetailCache {
		now := time.Now()
		for k, v := range s.details {
			if now.After(v.expires) {
				delete(s.details, k)
			}
		}
		if len(s.details) >= dramaMaxDetailCache {
			s.details = map[string]*dramaDetailCacheEntry{}
		}
	}
	if s.details == nil {
		s.details = map[string]*dramaDetailCacheEntry{}
	}
	s.details[key] = &dramaDetailCacheEntry{detail: detail, expires: time.Now().Add(dramaDetailTTL)}
	s.mu.Unlock()
	cp := *detail
	cp.Episodes = append([]dramaEpisode(nil), detail.Episodes...)
	return &cp, nil
}

func (s *dramaService) buildSearchIndex(ctx context.Context) ([]dramaItem, error) {
	s.mu.Lock()
	if len(s.index) > 0 && time.Since(s.indexAt) < dramaSearchIndexTTL {
		out := append([]dramaItem(nil), s.index...)
		s.mu.Unlock()
		return out, nil
	}
	s.mu.Unlock()
	cats := []string{
		"real-drama", "real-drama/urban", "real-drama/romance", "real-drama/costume",
		"real-drama/suspense", "real-drama/fantasy", "real-drama/youth", "real-drama/comedy",
		"real-drama/family", "comic-drama", "ai-drama",
	}
	type indexJob struct {
		cat  string
		page int
	}
	var jobs []indexJob
	for _, cat := range cats {
		jobs = append(jobs, indexJob{cat: cat, page: 1})
	}
	for _, cat := range []string{"real-drama", "real-drama/urban", "real-drama/romance", "real-drama/costume", "real-drama/suspense", "real-drama/comedy"} {
		jobs = append(jobs, indexJob{cat: cat, page: 2})
	}
	type result struct {
		items []dramaItem
		err   error
	}
	results := make(chan result, len(jobs))
	sem := make(chan struct{}, 5)
	var wg sync.WaitGroup
	for _, job := range jobs {
		wg.Add(1)
		go func(job indexJob) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			items, _, _, _, err := s.fetchCategoryPage(ctx, job.cat, job.page)
			results <- result{items: items, err: err}
		}(job)
	}
	wg.Wait()
	close(results)
	seen := map[string]bool{}
	var merged []dramaItem
	failures := 0
	for r := range results {
		if r.err != nil {
			failures++
			continue
		}
		for _, item := range r.items {
			if seen[item.ID] {
				continue
			}
			seen[item.ID] = true
			merged = append(merged, item)
		}
	}
	if len(merged) == 0 {
		return nil, errors.New("红果短剧搜索索引暂时不可用，请稍后重试")
	}
	s.mu.Lock()
	s.index = append([]dramaItem(nil), merged...)
	s.indexAt = time.Now()
	s.mu.Unlock()
	return merged, nil
}

func dramaSearchMatch(item dramaItem, tokens []string) (bool, int) {
	title := strings.ToLower(item.Title)
	tags := strings.ToLower(strings.Join(item.Tags, " "))
	desc := strings.ToLower(item.Description)
	all := strings.ToLower(item.Title + " " + item.Description + " " + strings.Join(item.Tags, " "))
	for _, token := range tokens {
		if !strings.Contains(all, token) {
			return false, 0
		}
	}
	score := 0
	for _, token := range tokens {
		if strings.Contains(title, token) {
			score += 100
		} else if strings.Contains(tags, token) {
			score += 20
		} else if strings.Contains(desc, token) {
			score += 5
		}
	}
	return true, score
}

func validateDramaSearchQuery(query string) error {
	query = strings.TrimSpace(query)
	if query == "" {
		return errors.New("请输入搜索词")
	}
	if len([]rune(query)) > 80 {
		return errors.New("搜索词不能超过 80 个字符")
	}
	if strings.IndexFunc(query, func(r rune) bool { return r < 32 || r == 127 }) >= 0 {
		return errors.New("搜索词不合法")
	}
	return nil
}

func (s *dramaService) search(ctx context.Context, query string, page int) ([]dramaItem, int, bool, error) {
	query = strings.TrimSpace(query)
	if err := validateDramaSearchQuery(query); err != nil {
		return nil, 0, false, err
	}
	index, err := s.buildSearchIndex(ctx)
	if err != nil {
		return nil, 0, false, err
	}
	tokens := strings.Fields(strings.ToLower(query))
	if len(tokens) == 0 {
		tokens = []string{strings.ToLower(query)}
	}
	type hit struct {
		item  dramaItem
		score int
	}
	var hits []hit
	for _, item := range index {
		if ok, score := dramaSearchMatch(item, tokens); ok {
			hits = append(hits, hit{item: item, score: score})
		}
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].score > hits[j].score })
	total := len(hits)
	start := (page - 1) * dramaSearchResultLimit
	if start >= total {
		return []dramaItem{}, total, false, nil
	}
	end := start + dramaSearchResultLimit
	if end > total {
		end = total
	}
	out := make([]dramaItem, 0, end-start)
	for _, h := range hits[start:end] {
		out = append(out, h.item)
	}
	return out, total, end < total, nil
}

func (s *dramaService) list(ctx context.Context, source, category, query string, page int) (map[string]any, error) {
	if page < 1 || page > 1000 {
		return nil, errors.New("页码不合法")
	}
	query = strings.TrimSpace(query)
	if query != "" {
		if err := validateDramaSearchQuery(query); err != nil {
			return nil, err
		}
		if source == dramaSourceFedi {
			return s.fediSearchList(ctx, query, page)
		}
		items, total, hasMore, err := s.search(ctx, query, page)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"ok": true, "source": dramaSourceHongguo, "category": "", "query": query,
			"page": page, "pageSize": dramaSearchResultLimit, "total": total, "hasMore": hasMore, "items": items,
		}, nil
	}
	if source == dramaSourceFedi {
		if category == "" {
			category = fediDefaultCategory
		}
		return s.fediCategoryList(ctx, category, page)
	}
	if category == "" {
		category = dramaDefaultCategory
	}
	items, total, pageSize, totalPages, err := s.fetchCategoryPage(ctx, category, page)
	if err != nil {
		return nil, err
	}
	hasMore := page < totalPages
	if totalPages == 0 && pageSize > 0 {
		hasMore = page*pageSize < total
	}
	return map[string]any{
		"ok": true, "source": dramaSourceHongguo, "category": category, "query": "",
		"page": page, "pageSize": pageSize, "total": total, "hasMore": hasMore, "items": items,
	}, nil
}

func (s *dramaService) resolvePlay(ctx context.Context, seriesID, vid string) (string, string, error) {
	if !dramaHongguoSeriesRe.MatchString(seriesID) || !dramaHongguoVidRe.MatchString(vid) {
		return "", "", errors.New("短剧播放参数不合法")
	}
	playerPath := "/player/" + seriesID + "/" + vid
	body, _ := json.Marshal(map[string]any{"item_id": vid, "force_refresh": false})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.base+"/api/video/protected/fallback-play-info?aid=8662", bytes.NewReader(body))
	if err != nil {
		return "", "", errors.New("无法创建短剧播放请求")
	}
	req.Header.Set("User-Agent", dramaHongguoUA)
	req.Header.Set("Accept", "application/json, text/plain, */*")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", s.base)
	req.Header.Set("Referer", s.base+playerPath)
	resp, err := s.client.Do(req)
	if err != nil {
		return "", "", errors.New("红果短剧播放接口连接失败，请稍后重试")
	}
	defer resp.Body.Close()
	data, readErr := io.ReadAll(io.LimitReader(resp.Body, 512<<10))
	if readErr != nil {
		return "", "", errors.New("红果短剧播放接口读取失败")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", "", fmt.Errorf("红果短剧播放接口暂时不可用（HTTP %d）", resp.StatusCode)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var decoded any
	if err := dec.Decode(&decoded); err != nil {
		return "", "", errors.New("红果短剧播放接口返回格式无效")
	}
	row := dramaMap(decoded)
	if base := dramaMap(row["base_resp"]); base != nil {
		if code := dramaInt(base["StatusCode"]); code != 0 {
			return "", "", fmt.Errorf("红果短剧播放暂不可用（%d）", code)
		}
	}
	mediaURL := dramaStr(row["main_url"])
	if mediaURL == "" || len(mediaURL) > 4096 {
		return "", "", errors.New("红果短剧未返回可用的正片地址，请稍后重试")
	}
	u, perr := url.Parse(mediaURL)
	if perr != nil || u.Scheme != "https" || u.User != nil || u.Hostname() == "" {
		return "", "", errors.New("红果短剧播放地址无效")
	}
	if u.Port() != "" && u.Port() != "443" {
		return "", "", errors.New("红果短剧播放地址端口无效")
	}
	host := strings.ToLower(u.Hostname())
	if host != "qznovelvod.com" && !strings.HasSuffix(host, ".qznovelvod.com") {
		return "", "", errors.New("红果短剧播放地址来源不受信任")
	}
	if expire := dramaInt(row["url_expire"]); expire > 0 && int64(expire) < time.Now().Unix()-30 {
		return "", "", errors.New("红果短剧播放地址已过期，请重试")
	}
	return mediaURL, s.base + playerPath, nil
}

// ---------- HTTP handlers ----------

func dramaSourceParam(r *http.Request) (string, error) {
	source := strings.TrimSpace(r.URL.Query().Get("source"))
	switch source {
	case "", dramaSourceHongguo:
		return dramaSourceHongguo, nil
	case dramaSourceFedi:
		return dramaSourceFedi, nil
	default:
		return "", errors.New("暂不支持该短剧站源")
	}
}

func (a *App) handleDramaCategories(w http.ResponseWriter, r *http.Request) {
	source, err := dramaSourceParam(r)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	svc := a.dramaService()
	categories, defaultCategory, ok := svc.categoriesForSource(source)
	if !ok {
		writeErr(w, 400, "暂不支持该短剧站源")
		return
	}
	writeJSON(w, 200, map[string]any{
		"ok": true, "source": source, "sources": svc.sources(),
		"categories": categories, "defaultCategory": defaultCategory,
	})
}

func (a *App) handleDramaList(w http.ResponseWriter, r *http.Request) {
	source, err := dramaSourceParam(r)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	page := 1
	if raw := strings.TrimSpace(r.URL.Query().Get("page")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 1000 {
			writeErr(w, 400, "页码不合法")
			return
		}
		page = n
	}
	category := strings.TrimSpace(r.URL.Query().Get("category"))
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	out, err := a.dramaService().list(r.Context(), source, category, query, page)
	if err != nil {
		if strings.Contains(err.Error(), "未知短剧分类") || strings.Contains(err.Error(), "搜索词") || strings.Contains(err.Error(), "页码") || strings.Contains(err.Error(), "请输入搜索词") {
			writeErr(w, 400, err.Error())
			return
		}
		writeErr(w, 502, err.Error())
		return
	}
	writeJSON(w, 200, out)
}

func (a *App) handleDramaDetail(w http.ResponseWriter, r *http.Request) {
	rawID := strings.TrimSpace(r.URL.Query().Get("id"))
	source, seriesID, ok := strings.Cut(rawID, ":")
	if !ok || !dramaSourceIDValid(source, seriesID) {
		writeErr(w, 400, "短剧 ID 不合法")
		return
	}
	detail, err := a.dramaService().safeDetail(r.Context(), source, seriesID)
	if err != nil {
		if strings.Contains(err.Error(), "授权") || strings.Contains(err.Error(), "安全过滤") {
			writeErr(w, 403, err.Error())
			return
		}
		if strings.Contains(err.Error(), "未找到") || strings.Contains(err.Error(), "无效") {
			writeErr(w, 404, err.Error())
			return
		}
		writeErr(w, 502, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{
		"ok": true, "source": source, "drama": detail.Drama,
		"episodes": detail.Episodes, "totalEpisodes": detail.TotalEpisodes,
		"playableEpisodes": detail.PlayableEpisodes,
	})
}

func (a *App) handleDramaPlay(w http.ResponseWriter, r *http.Request) {
	var body struct {
		DramaID   string `json:"dramaId"`
		EpisodeID string `json:"episodeId"`
	}
	if err := decodeJSONBody(r, &body, 1<<16); err != nil {
		writeErr(w, 400, "请求格式错误")
		return
	}
	source, seriesID, ok := strings.Cut(strings.TrimSpace(body.DramaID), ":")
	vid := strings.TrimSpace(body.EpisodeID)
	if !ok || !dramaSourceIDValid(source, seriesID) || vid == "" {
		writeErr(w, 400, "短剧播放参数不合法")
		return
	}
	if source == dramaSourceHongguo && !dramaHongguoVidRe.MatchString(vid) {
		writeErr(w, 400, "短剧播放参数不合法")
		return
	}
	svc := a.dramaService()
	detail, err := svc.safeDetail(r.Context(), source, seriesID)
	if err != nil {
		if strings.Contains(err.Error(), "授权") || strings.Contains(err.Error(), "安全过滤") {
			writeErr(w, 403, err.Error())
			return
		}
		if strings.Contains(err.Error(), "未找到") || strings.Contains(err.Error(), "无效") {
			writeErr(w, 404, err.Error())
			return
		}
		writeErr(w, 502, err.Error())
		return
	}
	episode, found := dramaEpisode{}, false
	for _, ep := range detail.Episodes {
		if ep.ID == vid && ep.Playable {
			episode, found = ep, true
			break
		}
	}
	if !found {
		writeErr(w, 404, "短剧分集不存在或暂不可播放")
		return
	}
	if a.gw == nil {
		writeErr(w, 503, "播放网关尚未就绪")
		return
	}
	headers := map[string]string{"User-Agent": dramaHongguoUA}
	kind := "mp4"
	var mediaURL, referer string
	if source == dramaSourceFedi {
		mediaURL, referer, kind, err = svc.resolveFediPlay(episode)
		headers["User-Agent"] = dramaFediUA
	} else {
		mediaURL, referer, err = svc.resolvePlay(r.Context(), seriesID, vid)
	}
	if err != nil {
		if strings.Contains(err.Error(), "授权") || strings.Contains(err.Error(), "安全过滤") {
			writeErr(w, 403, err.Error())
			return
		}
		if strings.Contains(err.Error(), "未找到") {
			writeErr(w, 404, err.Error())
			return
		}
		writeErr(w, 502, err.Error())
		return
	}
	headers["Referer"] = referer
	name := detail.Drama.Title + " · " + episode.Title
	sess := a.gw.CreateTransientSession(name, mediaURL, kind, headers)
	writeJSON(w, 200, map[string]any{
		"ok": true, "name": name, "kind": kind, "dramaId": detail.Drama.ID,
		"episodeId": episode.ID, "episodeNo": episode.No, "episodeName": episode.Title,
		"quality": episode.Quality,
		"playUrl": "/g/" + sess.Token + "/start", "probeUrl": "/g/" + sess.Token + "/probe",
	})
}
