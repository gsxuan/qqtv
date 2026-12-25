package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	dramaSourceFedi     = "fedi"
	dramaFediBase       = "https://fedi.video"
	dramaFediUA         = "QQTV/self-hosted (https://qqtv.smtm.com.cn)"
	fediDefaultCategory = "featured"
	fediMaxBodyBytes    = 12 << 20
)

type fediChannelDef struct {
	Base         string
	Channel      string
	Label        string
	RequireTitle *regexp.Regexp
	ExcludeTitle *regexp.Regexp
}

type fediCategoryDef struct {
	ID   string
	Name string
}

var (
	fediWebSeriesRe = regexp.MustCompile(`(?i)(webs[ée]rie|web\s*s[ée]rie)`)
	fediLiveTitleRe = regexp.MustCompile(`(?i)(^ao vivo\b|transmiss[ãa]o ao vivo)`)
)

var fediChannelDefs = []fediChannelDef{
	{Channel: "films", Label: "经典影片"},
	{Channel: "historical", Label: "历史短片"},
	{Channel: "animation", Label: "动画短片"},
	{Channel: "documentaries", Label: "纪录片"},
	{
		Base: "https://tvculturaviva.org.br", Channel: "culturaviva", Label: "网络剧集",
		RequireTitle: fediWebSeriesRe, ExcludeTitle: fediLiveTitleRe,
	},
}

var fediCategoryDefs = []fediCategoryDef{
	{"featured", "精选"},
	{"short", "短片"},
	{"series", "网络剧集"},
	{"documentary", "纪录片"},
	{"history", "历史短片"},
	{"comedy", "喜剧"},
	{"silent", "默片"},
	{"mystery", "悬疑"},
	{"drama", "剧情"},
	{"animation", "动画"},
}

var fediCategoryByID = func() map[string]fediCategoryDef {
	m := map[string]fediCategoryDef{}
	for _, def := range fediCategoryDefs {
		m[def.ID] = def
	}
	return m
}()

var (
	fediUUIDRe      = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	fediHostRe      = regexp.MustCompile(`^[A-Za-z0-9.-]+(?::[0-9]{1,5})?$`)
	fediSkipTitleRe = regexp.MustCompile(`(?i)(^trailer\b|\btrailer for\b|\bteaser\b|\bmaking of\b)`)
	fediYearRe      = regexp.MustCompile(`\b(19[0-9]{2}|20[0-9]{2})\b`)
	fediHTMLTagRe   = regexp.MustCompile(`(?s)<[^>]*>`)
	fediSpaceRe     = regexp.MustCompile(`\s+`)
	fediGenres      = map[string]*regexp.Regexp{
		"comedy":  regexp.MustCompile(`(?i)(comedy|comedies|funny|laurel|hardy|marx|cocoanuts|animal crackers|little shop|horrors)`),
		"silent":  regexp.MustCompile(`(?i)(silent|wings \(1927\)|phantom of the opera|house of usher|7th heaven|lights of new york|steamboat willie|skeleton dance|fantasmagorie|mechanical monsters|broadway melody)`),
		"mystery": regexp.MustCompile(`(?i)(horror|thriller|noir|mystery|sherlock|terror|carnival of souls|plan 9|living dead|dementia|most dangerous|hitch-hiker|suddenly|kansas city|phantom|usher|mechanical monsters)`),
		"drama":   regexp.MustCompile(`(?i)(drama|noir|war|western|romance|anti-war|kubrick|first film)`),
	}
)

type fediEntry struct {
	item     dramaItem
	channel  string
	duration int
	views    int
	comedy   bool
	silent   bool
	mystery  bool
	drama    bool
}

type fediMedia struct {
	URL     string
	Kind    string
	Quality string
	Height  int
}

func fediParseSourceID(sourceID string) (host, uuid string, hasHost bool) {
	if fediUUIDRe.MatchString(sourceID) {
		return "", sourceID, false
	}
	if h, u, ok := strings.Cut(sourceID, "|"); ok {
		return h, u, true
	}
	return "", "", false
}

func fediIDValid(sourceID string) bool {
	host, uuid, hasHost := fediParseSourceID(sourceID)
	if !fediUUIDRe.MatchString(uuid) {
		return false
	}
	if !hasHost {
		return true
	}
	return host != "" && fediHostRe.MatchString(host)
}

func (s *dramaService) fediRoot() string {
	if root := strings.TrimRight(strings.TrimSpace(s.fediBase), "/"); root != "" {
		return root
	}
	return dramaFediBase
}

func (s *dramaService) fediChannelRoot(def fediChannelDef) string {
	if base := strings.TrimRight(strings.TrimSpace(def.Base), "/"); base != "" {
		return base
	}
	return s.fediRoot()
}

func (s *dramaService) fediChannelDefFor(baseRoot, channelName string) (fediChannelDef, bool) {
	root := strings.TrimRight(strings.TrimSpace(baseRoot), "/")
	for _, def := range s.fediChannels {
		if def.Channel == channelName && s.fediChannelRoot(def) == root {
			return def, true
		}
	}
	return fediChannelDef{}, false
}

func (s *dramaService) fediBaseForHost(host string) (string, bool) {
	for _, def := range s.fediChannels {
		root := s.fediChannelRoot(def)
		u, err := url.Parse(root)
		if err != nil || u.Host == "" {
			continue
		}
		if strings.EqualFold(u.Host, host) {
			return root, true
		}
	}
	return "", false
}

func fediTrustedURLFor(baseRoot, raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || u.User != nil {
		return false
	}
	base, err := url.Parse(strings.TrimRight(strings.TrimSpace(baseRoot), "/"))
	if err != nil || base.Host == "" {
		return false
	}
	if u.Scheme != "https" && !(base.Scheme == "http" && u.Scheme == "http") {
		return false
	}
	host := strings.ToLower(u.Hostname())
	baseHost := strings.ToLower(base.Hostname())
	if host != baseHost && !strings.HasSuffix(host, "."+baseHost) {
		return false
	}
	if u.Port() != "" && u.Port() != "443" && u.Port() != base.Port() {
		return false
	}
	return true
}

func (s *dramaService) fediURLTrustedAny(raw string) bool {
	if len(s.fediChannels) == 0 {
		return fediTrustedURLFor(s.fediRoot(), raw)
	}
	for _, def := range s.fediChannels {
		if fediTrustedURLFor(s.fediChannelRoot(def), raw) {
			return true
		}
	}
	return false
}

func fediAssetURLFor(baseRoot, raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if strings.HasPrefix(raw, "/") && !strings.HasPrefix(raw, "//") {
		raw = strings.TrimRight(baseRoot, "/") + raw
	}
	if !fediTrustedURLFor(baseRoot, raw) {
		return ""
	}
	return raw
}

func fediSourceURLFor(baseRoot, uuid string) string {
	return strings.TrimRight(baseRoot, "/") + "/videos/watch/" + url.PathEscape(uuid)
}

func fediLicenseAllowed(id int) bool {
	switch id {
	case 1, 2, 4, 5, 7, 8:
		return true
	default:
		return false
	}
}

func fediLicenseLabel(id int, raw string) string {
	switch id {
	case 1:
		return "CC BY"
	case 2:
		return "CC BY-SA"
	case 4:
		return "CC BY-NC"
	case 5:
		return "CC BY-NC-SA"
	case 7:
		return "公共领域"
	case 8:
		return "无已知版权限制"
	}
	if raw != "" {
		return raw
	}
	return "开放授权"
}

func fediBool(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case string:
		return strings.EqualFold(strings.TrimSpace(x), "true")
	case float64:
		return x != 0
	case json.Number:
		n, _ := strconv.ParseInt(x.String(), 10, 64)
		return n != 0
	}
	return false
}

func fediPlainText(v any) string {
	s := dramaStr(v)
	if s == "" {
		return ""
	}
	s = html.UnescapeString(fediHTMLTagRe.ReplaceAllString(s, " "))
	s = fediSpaceRe.ReplaceAllString(s, " ")
	return strings.TrimSpace(s)
}

func fediCategoryList() []dramaCategory {
	out := make([]dramaCategory, 0, len(fediCategoryDefs))
	for _, def := range fediCategoryDefs {
		out = append(out, dramaCategory{ID: def.ID, Name: def.Name})
	}
	return out
}

func (s *dramaService) fetchFediJSON(ctx context.Context, baseRoot, requestPath string, dst any) error {
	if !strings.HasPrefix(requestPath, "/api/v1/") || strings.ContainsAny(requestPath, "\r\n") {
		return errors.New("开放剧库请求路径无效")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(baseRoot, "/")+requestPath, nil)
	if err != nil {
		return errors.New("无法创建开放剧库请求")
	}
	req.Header.Set("User-Agent", dramaFediUA)
	req.Header.Set("Accept", "application/json")
	resp, err := s.client.Do(req)
	if err != nil {
		return errors.New("开放剧库连接失败，请稍后重试")
	}
	defer resp.Body.Close()
	data, readErr := io.ReadAll(io.LimitReader(resp.Body, fediMaxBodyBytes+1))
	if readErr != nil || int64(len(data)) > fediMaxBodyBytes {
		return errors.New("开放剧库返回内容过大或读取失败")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if resp.StatusCode == http.StatusNotFound {
			return errors.New("开放剧库未找到该内容")
		}
		return fmt.Errorf("开放剧库暂时不可用（HTTP %d）", resp.StatusCode)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(dst); err != nil {
		return errors.New("开放剧库返回格式无效")
	}
	return nil
}

func (s *dramaService) fediItemFromDoc(doc map[string]any, baseRoot string) (dramaItem, fediEntry, bool) {
	uuid := dramaStr(doc["uuid"])
	title := dramaCleanText(fediPlainText(doc["name"]), 180)
	if !fediUUIDRe.MatchString(uuid) || title == "" || !dramaTitleAllowed(title) || fediSkipTitleRe.MatchString(title) {
		return dramaItem{}, fediEntry{}, false
	}
	if fediBool(doc["nsfw"]) || fediBool(doc["isLive"]) {
		return dramaItem{}, fediEntry{}, false
	}
	if privacy := dramaInt(doc["privacy"]); privacy != 0 && privacy != 1 {
		return dramaItem{}, fediEntry{}, false
	}
	lic := dramaMap(doc["licence"])
	licenseID := dramaInt(lic["id"])
	if !fediLicenseAllowed(licenseID) {
		return dramaItem{}, fediEntry{}, false
	}
	channelName := dramaStr(dramaMap(doc["channel"])["name"])
	channelDef, ok := s.fediChannelDefFor(baseRoot, channelName)
	if !ok {
		return dramaItem{}, fediEntry{}, false
	}
	if channelDef.RequireTitle != nil && !channelDef.RequireTitle.MatchString(title) {
		return dramaItem{}, fediEntry{}, false
	}
	if channelDef.ExcludeTitle != nil && channelDef.ExcludeTitle.MatchString(title) {
		return dramaItem{}, fediEntry{}, false
	}
	desc := dramaCleanText(fediPlainText(doc["description"]), 4000)
	duration := dramaInt(doc["duration"])
	if duration < 0 {
		duration = 0
	}
	views := dramaInt(doc["views"])
	heat := ""
	if views > 0 {
		if views >= 10000 {
			heat = fmt.Sprintf("%.1f万次观看", float64(views)/10000)
		} else {
			heat = fmt.Sprintf("%d 次观看", views)
		}
	}
	thumb := fediAssetURLFor(baseRoot, dramaStr(doc["thumbnailUrl"]))
	if thumb == "" {
		thumb = fediAssetURLFor(baseRoot, dramaStr(doc["thumbnailPath"]))
	}
	searchText := title + " " + desc
	entry := fediEntry{
		channel: channelName, duration: duration, views: views,
		comedy:  fediGenres["comedy"].MatchString(searchText),
		silent:  fediGenres["silent"].MatchString(searchText),
		mystery: fediGenres["mystery"].MatchString(searchText),
		drama:   fediGenres["drama"].MatchString(searchText),
	}
	tags := make([]string, 0, 6)
	if channelName == "animation" {
		tags = append(tags, "动画")
	}
	if duration > 0 && duration <= 1800 {
		tags = append(tags, "短片")
	}
	if entry.comedy {
		tags = append(tags, "喜剧")
	}
	if entry.silent {
		tags = append(tags, "默片")
	}
	if entry.mystery {
		tags = append(tags, "悬疑")
	}
	if entry.drama {
		tags = append(tags, "剧情")
	}
	if len(tags) == 0 {
		tags = append(tags, channelDef.Label)
	}
	year := ""
	if m := fediYearRe.FindStringSubmatch(title); len(m) == 2 {
		year = m[1]
	}
	credit := dramaCleanText(fediPlainText(dramaMap(doc["account"])["displayName"]), 80)
	if credit == "" {
		credit = "Fedi.Video"
	}
	sourceID := uuid
	if !strings.EqualFold(strings.TrimRight(baseRoot, "/"), s.fediRoot()) {
		if u, err := url.Parse(baseRoot); err == nil && u.Host != "" {
			sourceID = u.Host + "|" + uuid
		}
	}
	item := dramaItem{
		ID: dramaSourceFedi + ":" + sourceID, Source: dramaSourceFedi, SourceName: "开放剧库", SourceID: sourceID,
		Title: title, Description: desc, Cover: thumb, Episodes: 1, FreeCount: 1,
		Category: channelDef.Label, Tags: tags, StatusLabel: "完整正片", Heat: heat, Year: year,
		License: fediLicenseLabel(licenseID, dramaStr(lic["label"])), Credit: credit,
		SourceURL: fediSourceURLFor(baseRoot, uuid),
	}
	entry.item = item
	return item, entry, true
}

func (s *dramaService) fediCatalog(ctx context.Context) ([]fediEntry, error) {
	s.mu.Lock()
	if len(s.fediIndex) > 0 && time.Since(s.fediIndexAt) < dramaSearchIndexTTL {
		out := append([]fediEntry(nil), s.fediIndex...)
		s.mu.Unlock()
		return out, nil
	}
	s.mu.Unlock()
	seen := map[string]bool{}
	var all []fediEntry
	successes := 0
	for _, def := range s.fediChannels {
		baseRoot := s.fediChannelRoot(def)
		var out struct {
			Data []map[string]any `json:"data"`
		}
		requestPath := "/api/v1/video-channels/" + url.PathEscape(def.Channel) + "/videos?count=100&sort=-views"
		if err := s.fetchFediJSON(ctx, baseRoot, requestPath, &out); err != nil {
			continue
		}
		successes++
		for _, doc := range out.Data {
			_, entry, ok := s.fediItemFromDoc(doc, baseRoot)
			if !ok || seen[entry.item.ID] {
				continue
			}
			seen[entry.item.ID] = true
			all = append(all, entry)
		}
	}
	if len(all) == 0 {
		if successes == 0 {
			return nil, errors.New("开放剧库暂时不可用，请稍后重试")
		}
		return nil, errors.New("开放剧库暂时没有可播放内容")
	}
	order := map[string]int{}
	for i, def := range s.fediChannels {
		if _, exists := order[def.Channel]; !exists {
			order[def.Channel] = i
		}
	}
	sort.SliceStable(all, func(i, j int) bool {
		pi, pj := order[all[i].channel], order[all[j].channel]
		if pi != pj {
			return pi < pj
		}
		if all[i].views != all[j].views {
			return all[i].views > all[j].views
		}
		return all[i].item.Title < all[j].item.Title
	})
	s.mu.Lock()
	s.fediIndex = append([]fediEntry(nil), all...)
	s.fediIndexAt = time.Now()
	s.mu.Unlock()
	return all, nil
}

func fediPaginate(items []dramaItem, page int) ([]dramaItem, int, bool) {
	total := len(items)
	start := (page - 1) * dramaPageSize
	if start >= total {
		return []dramaItem{}, total, false
	}
	end := start + dramaPageSize
	if end > total {
		end = total
	}
	out := make([]dramaItem, 0, end-start)
	out = append(out, items[start:end]...)
	return out, total, end < total
}

func (s *dramaService) fediCategoryList(ctx context.Context, category string, page int) (map[string]any, error) {
	if _, ok := fediCategoryByID[category]; !ok {
		return nil, errors.New("未知短剧分类")
	}
	catalog, err := s.fediCatalog(ctx)
	if err != nil {
		return nil, err
	}
	matched := make([]fediEntry, 0, len(catalog))
	for _, entry := range catalog {
		include := false
		switch category {
		case "featured":
			include = true
		case "animation":
			include = entry.channel == "animation"
		case "series":
			include = entry.channel == "culturaviva"
		case "documentary":
			include = entry.channel == "documentaries"
		case "history":
			include = entry.channel == "historical"
		case "short":
			include = entry.duration > 0 && entry.duration <= 1800
		case "comedy":
			include = entry.comedy
		case "silent":
			include = entry.silent
		case "mystery":
			include = entry.mystery
		case "drama":
			include = entry.drama
		}
		if include {
			matched = append(matched, entry)
		}
	}
	if category != "featured" {
		sort.SliceStable(matched, func(i, j int) bool {
			if matched[i].views != matched[j].views {
				return matched[i].views > matched[j].views
			}
			return matched[i].item.Title < matched[j].item.Title
		})
	}
	filtered := make([]dramaItem, 0, len(matched))
	for _, entry := range matched {
		filtered = append(filtered, entry.item)
	}
	items, total, hasMore := fediPaginate(filtered, page)
	return map[string]any{
		"ok": true, "source": dramaSourceFedi, "category": category, "query": "",
		"page": page, "pageSize": dramaPageSize, "total": total, "hasMore": hasMore, "items": items,
	}, nil
}

func (s *dramaService) fediSearchList(ctx context.Context, query string, page int) (map[string]any, error) {
	query = strings.TrimSpace(query)
	catalog, err := s.fediCatalog(ctx)
	if err != nil {
		return nil, err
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
	for _, entry := range catalog {
		if ok, score := dramaSearchMatch(entry.item, tokens); ok {
			hits = append(hits, hit{item: entry.item, score: score})
		}
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].score > hits[j].score })
	itemsAll := make([]dramaItem, 0, len(hits))
	for _, h := range hits {
		itemsAll = append(itemsAll, h.item)
	}
	items, total, hasMore := fediPaginate(itemsAll, page)
	return map[string]any{
		"ok": true, "source": dramaSourceFedi, "category": "", "query": query,
		"page": page, "pageSize": dramaSearchResultLimit, "total": total, "hasMore": hasMore, "items": items,
	}, nil
}

func fediResolution(v any) (int, string) {
	m := dramaMap(v)
	height := dramaInt(m["id"])
	label := dramaCleanText(m["label"], 24)
	if height <= 0 {
		return 0, ""
	}
	if label == "" {
		label = fmt.Sprintf("%dp", height)
	}
	return height, label
}

func fediQualityLabel(height int, label string) string {
	switch {
	case height >= 4320:
		return "8K"
	case height >= 2160:
		return "4K"
	case height > 0:
		return fmt.Sprintf("%dp", height)
	case label != "":
		return label
	default:
		return "最高画质"
	}
}

func (s *dramaService) fediBestMedia(baseRoot string, doc map[string]any) (fediMedia, bool) {
	var best fediMedia
	if playlists, ok := doc["streamingPlaylists"].([]any); ok {
		for _, raw := range playlists {
			playlist := dramaMap(raw)
			playlistURL := dramaStr(playlist["playlistUrl"])
			if !fediTrustedURLFor(baseRoot, playlistURL) {
				continue
			}
			height, label := 0, ""
			files, _ := playlist["files"].([]any)
			for _, rawFile := range files {
				file := dramaMap(rawFile)
				if !fediTrustedURLFor(baseRoot, dramaStr(file["fileUrl"])) {
					continue
				}
				h, l := fediResolution(file["resolution"])
				if h > height || (h == height && l > label) {
					height, label = h, l
				}
			}
			if height > best.Height {
				best = fediMedia{URL: playlistURL, Kind: "hls", Quality: fediQualityLabel(height, label), Height: height}
			}
		}
	}
	if best.URL != "" {
		return best, true
	}
	if files, ok := doc["files"].([]any); ok {
		for _, rawFile := range files {
			file := dramaMap(rawFile)
			fileURL := dramaStr(file["fileUrl"])
			if !fediTrustedURLFor(baseRoot, fileURL) {
				continue
			}
			height, label := fediResolution(file["resolution"])
			if height <= 0 {
				continue
			}
			if height > best.Height || best.URL == "" {
				lowerURL := strings.ToLower(fileURL)
				kind := "mp4"
				if strings.Contains(lowerURL, ".webm") {
					kind = "webm"
				} else if strings.Contains(lowerURL, ".ogv") {
					kind = "ogv"
				}
				best = fediMedia{URL: fileURL, Kind: kind, Quality: fediQualityLabel(height, label), Height: height}
			}
		}
	}
	return best, best.URL != ""
}

func (s *dramaService) rawFediDetail(ctx context.Context, sourceID string) (*dramaDetail, error) {
	host, uuid, hasHost := fediParseSourceID(sourceID)
	if !fediIDValid(sourceID) {
		return nil, errors.New("短剧 ID 无效")
	}
	baseRoot := s.fediRoot()
	if hasHost {
		root, ok := s.fediBaseForHost(host)
		if !ok {
			return nil, errors.New("短剧 ID 无效")
		}
		baseRoot = root
	}
	var doc map[string]any
	if err := s.fetchFediJSON(ctx, baseRoot, "/api/v1/videos/"+url.PathEscape(uuid), &doc); err != nil {
		return nil, err
	}
	if len(doc) == 0 {
		return nil, errors.New("开放剧库未找到该内容")
	}
	item, entry, ok := s.fediItemFromDoc(doc, baseRoot)
	if !ok {
		return nil, errors.New("该条目未声明合规开放授权或不符合内容要求")
	}
	media, ok := s.fediBestMedia(baseRoot, doc)
	if !ok {
		return nil, errors.New("该条目未提供可播放的公开视频文件")
	}
	detail := &dramaDetail{
		Drama: item, TotalEpisodes: 1, PlayableEpisodes: 1,
		Episodes: []dramaEpisode{{
			ID: "full", No: 1, Title: "完整正片", Playable: true,
			DurationSec: entry.duration, Quality: media.Quality, Kind: media.Kind, MediaURL: media.URL,
		}},
	}
	return detail, nil
}

func (s *dramaService) resolveFediPlay(episode dramaEpisode) (string, string, string, error) {
	raw := strings.TrimSpace(episode.MediaURL)
	if raw == "" || !s.fediURLTrustedAny(raw) {
		return "", "", "", errors.New("开放剧库播放地址无效")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "", "", "", errors.New("开放剧库播放地址无效")
	}
	kind := episode.Kind
	if kind == "" {
		kind = "mp4"
	}
	return raw, u.Scheme + "://" + u.Host + "/", kind, nil
}
