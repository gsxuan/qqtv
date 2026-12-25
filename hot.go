package main

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	hotSkillID           = "xptx-hot"
	hotTitlePrefix       = "hot-"
	hotMaxTitles         = 240
	hotBaseTitles        = 120
	hotCategoryTarget    = 20
	hotCategorySiteLimit = 6
	hotCategoryPageMax   = 2
	hotMaxSources        = 12
	hotSiteItemCap       = 40
	hotCacheTTL          = 12 * time.Minute
	hotErrorRetry        = time.Minute
	hotRefreshBudget     = 40 * time.Second
	hotSiteTimeout       = 4 * time.Second
)

type hotItem struct {
	*Title
	SourceCount   int       `json:"sourceCount"`
	SiteCount     int       `json:"siteCount"`
	EpisodeCount  int       `json:"episodeCount,omitempty"`
	LatestEpisode string    `json:"latestEpisode,omitempty"`
	Progress      *Progress `json:"progress"`
	Reason        string    `json:"reason,omitempty"`
}

type hotCacheState struct {
	ids         []string
	updatedAt   time.Time
	attemptedAt time.Time
	lastErr     string
}

type hotCandidate struct {
	identity  mediaIdentity
	title     string
	year      string
	typeName  string
	remarks   string
	pic       string
	updatedAt time.Time
	site      *XptxSite
	skill     *XptxSkill
	lines     []xptLine
}

type hotGroupSite struct {
	site    *XptxSite
	skill   *XptxSkill
	lines   []xptLine
	poster  string
	remarks string
	updated time.Time
}

type hotGroup struct {
	key      string
	identity mediaIdentity
	title    string
	typeName string
	poster   string
	updated  time.Time
	sites    map[string]*hotGroupSite
}

type hotClass struct {
	ID   string
	Name string
}

var hotPriorityCategories = []string{"电视剧", "电影", "综艺", "动漫", "国漫", "纪录片"}

var defaultHotCategories = []string{"电视剧", "电影", "综艺", "动漫", "国漫", "纪录片"}

var hotPrioritySet = map[string]bool{
	"电视剧": true, "电影": true, "综艺": true, "动漫": true, "国漫": true, "纪录片": true,
}

var hotClassPreferred = map[string][]string{
	"电视剧": {"国产剧", "欧美剧", "日本剧", "韩国剧", "港台剧", "台湾剧", "泰国剧", "国产电视剧"},
	"电影":  {"动作片", "喜剧片", "剧情片", "科幻片", "悬疑片", "爱情片", "战争片", "犯罪片", "恐怖片", "奇幻片", "冒险片", "武侠片", "古装片", "电影"},
	"综艺":  {"大陆综艺", "日韩综艺", "港台综艺", "欧美综艺", "真人秀", "脱口秀", "综艺"},
	"动漫":  {"日韩动漫", "日本动漫", "欧美动漫", "港台动漫", "动画片", "动漫"},
	"国漫":  {"国产动漫", "国产动画", "大陆动漫", "国漫"},
	"纪录片": {"纪录片", "记录片"},
}

func hotCategoryOfTypeName(typeName, kind string) string {
	raw := strings.TrimSpace(typeName)
	if raw == "" {
		raw = strings.TrimSpace(kind)
	}
	if raw == "" {
		return ""
	}
	s := strings.ToLower(raw)
	has := func(words ...string) bool {
		for _, w := range words {
			if strings.Contains(s, w) {
				return true
			}
		}
		return false
	}
	switch {
	case has("国漫", "国产动漫", "国产动画", "大陆动漫", "内地动漫", "中国动漫"):
		return "国漫"
	case has("动漫", "动画", "anime", "animation", "cartoon"):
		return "动漫"
	case has("综艺", "真人秀", "脱口秀", "variety", "reality"):
		return "综艺"
	case has("纪录", "记录片", "documentary"):
		return "纪录片"
	case has("电影", "动作片", "喜剧片", "爱情片", "科幻片", "恐怖片", "惊悚片", "剧情片", "战争片", "犯罪片", "悬疑片", "冒险片", "奇幻片", "武侠片", "古装片", "伦理片", "movie", "film") || strings.HasSuffix(raw, "片"):
		return "电影"
	case has("电视剧", "剧集", "连续剧", "短剧", "国产剧", "大陆剧", "内地剧", "港台剧", "港剧", "台剧", "欧美剧", "美剧", "英剧", "日韩剧", "日剧", "韩剧", "日本剧", "韩国剧", "泰剧", "海外剧", "电视连续", "tvseries", "televisionseries", "series") || strings.Contains(raw, "剧"):
		return "电视剧"
	}
	return ""
}

func normalizeHotCategoryOrder(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(defaultHotCategories))
	for _, raw := range in {
		cat := strings.TrimSpace(raw)
		if !hotPrioritySet[cat] || seen[cat] {
			continue
		}
		seen[cat] = true
		out = append(out, cat)
	}
	for _, cat := range defaultHotCategories {
		if !seen[cat] {
			out = append(out, cat)
		}
	}
	return out
}

func (a *App) handleHomeConfig(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, 200, map[string]any{
			"categories":        a.db.GetHotCategories(),
			"defaultCategories": defaultHotCategories,
		})
	case http.MethodPost:
		var body struct {
			Categories []string `json:"categories"`
		}
		if err := readJSON(r, &body, 1<<20); err != nil {
			writeErr(w, 400, "请求格式错误")
			return
		}
		if len(body.Categories) == 0 {
			writeErr(w, 400, "缺少分类排序")
			return
		}
		seen := map[string]bool{}
		for _, raw := range body.Categories {
			cat := strings.TrimSpace(raw)
			if !hotPrioritySet[cat] {
				writeErr(w, 400, "未知分类："+cat)
				return
			}
			if seen[cat] {
				writeErr(w, 400, "分类重复："+cat)
				return
			}
			seen[cat] = true
		}
		order := a.db.SetHotCategories(body.Categories)
		writeJSON(w, 200, map[string]any{
			"ok":                true,
			"categories":        order,
			"defaultCategories": defaultHotCategories,
		})
	default:
		writeErr(w, 405, "方法不支持")
	}
}

func hotDeficitCategories(groups map[string]*hotGroup) map[string]bool {
	counts := map[string]int{}
	for _, g := range groups {
		if cat := hotCategoryOfTypeName(g.typeName, g.identity.Kind); cat != "" {
			counts[cat]++
		}
	}
	out := map[string]bool{}
	for _, cat := range hotPriorityCategories {
		if counts[cat] < hotCategoryTarget {
			out[cat] = true
		}
	}
	return out
}

func hotPickClassID(classes []hotClass, wanted string) string {
	for _, want := range hotClassPreferred[wanted] {
		for _, c := range classes {
			if strings.TrimSpace(c.Name) == want && strings.TrimSpace(c.ID) != "" {
				return strings.TrimSpace(c.ID)
			}
		}
	}
	for _, c := range classes {
		if strings.TrimSpace(c.ID) != "" && hotCategoryOfTypeName(c.Name, "") == wanted {
			return strings.TrimSpace(c.ID)
		}
	}
	return ""
}

func mergeHotGroups(results [][]hotCandidate) map[string]*hotGroup {
	groups := map[string]*hotGroup{}
	for _, cands := range results {
		for _, c := range cands {
			gkey := c.identity.Title + "\x00" + c.identity.Year + "\x00" + c.identity.Kind
			g := groups[gkey]
			if g == nil {
				g = &hotGroup{
					key: gkey, identity: c.identity, title: c.title, typeName: c.typeName,
					poster: c.pic, updated: c.updatedAt, sites: map[string]*hotGroupSite{},
				}
				groups[gkey] = g
			}
			if g.poster == "" && c.pic != "" {
				g.poster = c.pic
			}
			g.typeName = preferHotTypeName(g.typeName, c.typeName)
			if c.updatedAt.After(g.updated) {
				g.updated = c.updatedAt
			}
			gs := g.sites[c.site.Key]
			if gs == nil {
				gs = &hotGroupSite{site: c.site, skill: c.skill, poster: c.pic, remarks: c.remarks, updated: c.updatedAt}
				g.sites[c.site.Key] = gs
			}
			if gs.poster == "" && c.pic != "" {
				gs.poster = c.pic
			}
			if gs.remarks == "" && c.remarks != "" {
				gs.remarks = c.remarks
			}
			if c.updatedAt.After(gs.updated) {
				gs.updated = c.updatedAt
			}
			gs.lines = append(gs.lines, c.lines...)
		}
	}
	return groups
}

func hotReason(siteCount int) string {
	switch {
	case siteCount >= 5:
		return "多站热播"
	case siteCount >= 2:
		return "网络热播"
	default:
		return "在线新片"
	}
}

func parseHotTime(s string) time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}
	}
	for _, layout := range []string{"2006-01-02 15:04:05", time.RFC3339, "2006-01-02"} {
		if t, err := time.ParseInLocation(layout, s, time.Local); err == nil {
			return t
		}
	}
	return time.Time{}
}

// maybeHotRefresh starts one background refresh when the in-memory snapshot is
// missing or stale. HTTP requests with a live snapshot never wait for upstreams.
func (a *App) maybeHotRefresh() {
	now := time.Now()
	a.hotMu.Lock()
	if a.hotRefreshing {
		a.hotMu.Unlock()
		return
	}
	need := a.hotCache == nil || a.hotCache.updatedAt.IsZero()
	if !need {
		ttl := hotCacheTTL
		if a.hotCache.lastErr != "" {
			ttl = hotErrorRetry
		}
		if now.Sub(a.hotCache.attemptedAt) >= ttl {
			need = true
		}
	}
	if !need {
		a.hotMu.Unlock()
		return
	}
	if !a.beginBackground() {
		a.hotMu.Unlock()
		return
	}
	a.hotRefreshing = true
	gen := a.hotGen
	a.hotMu.Unlock()
	go func() {
		defer a.background.Done()
		a.runHotRefresh(gen)
	}()
}

func (a *App) runHotRefresh(gen uint64) {
	ctx, cancel := context.WithTimeout(a.lifecycleContext(), hotRefreshBudget)
	defer cancel()
	titles, srcs, ids, err := a.loadHot(ctx)
	now := time.Now()
	if err == nil {
		a.db.ReplaceHotTitles(titles, srcs)
	}
	a.hotMu.Lock()
	if a.hotGen == gen {
		if err == nil {
			a.hotCache = &hotCacheState{ids: ids, updatedAt: now, attemptedAt: now}
		} else {
			if a.hotCache == nil {
				a.hotCache = &hotCacheState{}
			}
			a.hotCache.attemptedAt = now
			a.hotCache.lastErr = trimText(err.Error(), 160)
			if !errors.Is(err, context.Canceled) {
				log.Printf("hot refresh: %v", err)
			}
		}
		a.hotRefreshing = false
	}
	a.hotMu.Unlock()
}

func (a *App) invalidateHot() {
	a.hotMu.Lock()
	a.hotGen++
	a.hotCache = nil
	a.hotRefreshing = false
	a.hotMu.Unlock()
}

// refreshHotSync is used by tests to refresh without waiting on background state.
func (a *App) refreshHotSync(ctx context.Context) error {
	titles, srcs, ids, err := a.loadHot(ctx)
	if err != nil {
		return err
	}
	a.db.ReplaceHotTitles(titles, srcs)
	now := time.Now()
	a.hotMu.Lock()
	a.hotCache = &hotCacheState{ids: ids, updatedAt: now, attemptedAt: now}
	a.hotMu.Unlock()
	return nil
}

func (a *App) loadHot(ctx context.Context) ([]*Title, map[string][]*Source, []string, error) {
	snap := a.xptxSnapshot()
	skillIDs := make([]string, 0, len(snap))
	for id := range snap {
		skillIDs = append(skillIDs, id)
	}
	sort.Strings(skillIDs)

	type target struct {
		skill *XptxSkill
		site  *XptxSite
	}
	var targets []target
	for _, sid := range skillIDs {
		sk := snap[sid]
		if sk == nil || sk.Disabled {
			continue
		}
		for _, site := range sk.Sites {
			if site == nil || site.Type != 1 || !site.Enabled || !site.Supported {
				continue
			}
			if site.Adult && !sk.IncludeAdult {
				continue
			}
			if strings.TrimSpace(site.API) == "" {
				continue
			}
			targets = append(targets, target{skill: sk, site: site})
		}
	}
	if len(targets) == 0 {
		return nil, nil, nil, fmt.Errorf("未配置可用的在线热播源站")
	}

	results := make([][]hotCandidate, len(targets))
	errs := make([]error, len(targets))
	workers := min(len(targets), xptxCMSConcurrency)
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := w; i < len(targets); i += workers {
				if ctx.Err() != nil {
					errs[i] = ctx.Err()
					return
				}
				results[i], errs[i] = a.fetchHotSite(ctx, targets[i].skill, targets[i].site)
			}
		}(w)
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, nil, nil, err
	}

	groups := mergeHotGroups(results)
	succeeded := 0
	var healthy []int
	for i := range targets {
		if errs[i] != nil {
			continue
		}
		succeeded++
		if len(results[i]) > 0 {
			healthy = append(healthy, i)
		}
	}
	if succeeded == 0 {
		return nil, nil, nil, fmt.Errorf("在线源站暂时不可用（%d 个站点请求失败）", len(targets))
	}
	if len(groups) == 0 {
		return nil, nil, nil, fmt.Errorf("在线源站未返回可播放内容")
	}

	// The first page of each CMS only carries its newest 20 items, which leaves
	// niche categories under-filled. Use healthy sites' class maps to top up
	// priority categories with dedicated category pages.
	needed := hotDeficitCategories(groups)
	if len(needed) > 0 && len(healthy) > 0 {
		if len(healthy) > hotCategorySiteLimit {
			healthy = healthy[:hotCategorySiteLimit]
		}
		classes := make([][]hotClass, len(healthy))
		classErrs := make([]error, len(healthy))
		classWorkers := min(len(healthy), xptxCMSConcurrency)
		var classWG sync.WaitGroup
		for w := 0; w < classWorkers; w++ {
			classWG.Add(1)
			go func(w int) {
				defer classWG.Done()
				for j := w; j < len(healthy); j += classWorkers {
					if ctx.Err() != nil {
						classErrs[j] = ctx.Err()
						return
					}
					idx := healthy[j]
					classes[j], classErrs[j] = a.fetchHotSiteClasses(ctx, targets[idx].skill, targets[idx].site)
				}
			}(w)
		}
		classWG.Wait()
		if ctx.Err() == nil {
			classIDs := make([]map[string]string, len(healthy))
			for j := range healthy {
				if classErrs[j] != nil || len(classes[j]) == 0 {
					continue
				}
				m := map[string]string{}
				for _, cat := range hotPriorityCategories {
					if id := hotPickClassID(classes[j], cat); id != "" {
						m[cat] = id
					}
				}
				classIDs[j] = m
			}
			type catReq struct {
				targetIdx int
				typeID    string
			}
			for page := 1; page <= hotCategoryPageMax && len(needed) > 0 && ctx.Err() == nil; page++ {
				var reqs []catReq
				for j := range healthy {
					m := classIDs[j]
					if len(m) == 0 {
						continue
					}
					for _, cat := range hotPriorityCategories {
						if !needed[cat] {
							continue
						}
						if id := m[cat]; id != "" {
							reqs = append(reqs, catReq{targetIdx: healthy[j], typeID: id})
						}
					}
				}
				if len(reqs) == 0 {
					break
				}
				cres := make([][]hotCandidate, len(reqs))
				cerrs := make([]error, len(reqs))
				cworkers := min(len(reqs), xptxCMSConcurrency)
				var fwg sync.WaitGroup
				for w := 0; w < cworkers; w++ {
					fwg.Add(1)
					go func(w int) {
						defer fwg.Done()
						for r := w; r < len(reqs); r += cworkers {
							if ctx.Err() != nil {
								cerrs[r] = ctx.Err()
								return
							}
							idx := reqs[r].targetIdx
							cres[r], cerrs[r] = a.fetchHotCategory(ctx, targets[idx].skill, targets[idx].site, reqs[r].typeID, page)
						}
					}(w)
				}
				fwg.Wait()
				if ctx.Err() != nil {
					break
				}
				added := false
				for r := range reqs {
					if cerrs[r] == nil && len(cres[r]) > 0 {
						results[reqs[r].targetIdx] = append(results[reqs[r].targetIdx], cres[r]...)
						added = true
					}
				}
				if !added {
					break
				}
				groups = mergeHotGroups(results)
				needed = hotDeficitCategories(groups)
			}
		}
	}

	list := make([]*hotGroup, 0, len(groups))
	for _, g := range groups {
		list = append(list, g)
	}
	sort.Slice(list, func(i, j int) bool {
		si, sj := len(list[i].sites), len(list[j].sites)
		if si != sj {
			return si > sj
		}
		if !list[i].updated.Equal(list[j].updated) {
			return list[i].updated.After(list[j].updated)
		}
		ci, cj := hotGroupLineCount(list[i]), hotGroupLineCount(list[j])
		if ci != cj {
			return ci > cj
		}
		return list[i].key < list[j].key
	})

	now := time.Now()
	titles := make([]*Title, 0, min(len(list), hotMaxTitles))
	srcs := map[string][]*Source{}
	ids := make([]string, 0, hotMaxTitles)
	chosen := map[string]bool{}
	catCounts := map[string]int{}
	addGroup := func(g *hotGroup) bool {
		if g == nil || chosen[g.key] || len(titles) >= hotMaxTitles {
			return false
		}
		titleID := hotTitleID(g.identity)
		built := buildHotSources(titleID, g)
		if len(built) == 0 {
			return false
		}
		chosen[g.key] = true
		yearInt, _ := strconv.Atoi(g.identity.Year)
		typeName := strings.TrimSpace(g.typeName)
		if typeName == "" {
			typeName = g.identity.Kind
		}
		title := &Title{
			ID: titleID, Title: g.title, Year: yearInt,
			Description: fmt.Sprintf("在线热播聚合：来自 %d 个已配置源站的 %d 个播放源。", len(g.sites), len(built)),
			License:     "在线热播",
			Tags:        []string{"网络热播", "多源聚合"},
			Poster:      g.poster, TypeName: typeName,
			SkillID: hotSkillID, SkillName: "网络热播", Dynamic: true, UpdatedAt: now,
		}
		if g.identity.Kind != "" {
			title.Genres = []string{g.identity.Kind}
		}
		titles = append(titles, title)
		srcs[titleID] = built
		ids = append(ids, titleID)
		if cat := hotCategoryOfTypeName(g.typeName, g.identity.Kind); cat != "" {
			catCounts[cat]++
		}
		return true
	}
	for _, g := range list {
		if len(titles) >= hotBaseTitles {
			break
		}
		addGroup(g)
	}
	for _, g := range list {
		if len(titles) >= hotMaxTitles {
			break
		}
		cat := hotCategoryOfTypeName(g.typeName, g.identity.Kind)
		if !hotPrioritySet[cat] || catCounts[cat] >= hotCategoryTarget {
			continue
		}
		addGroup(g)
	}
	if len(titles) == 0 {
		return nil, nil, nil, fmt.Errorf("在线源站未返回可播放内容")
	}
	return titles, srcs, ids, nil
}

// preferHotTypeName keeps the most specific CMS type label while grouping a
// work across sites, so domestic animation stays distinguishable in category rows.
func preferHotTypeName(current, candidate string) string {
	current = strings.TrimSpace(current)
	candidate = strings.TrimSpace(candidate)
	if candidate == "" {
		return current
	}
	if current == "" {
		return candidate
	}
	if hotTypeIsGuoman(candidate) && !hotTypeIsGuoman(current) {
		return candidate
	}
	return current
}

func hotTypeIsGuoman(s string) bool {
	s = canonTitle(s)
	for _, word := range []string{"国漫", "国产动漫", "国产动画", "大陆动漫", "内地动漫", "中国动漫"} {
		if strings.Contains(s, word) {
			return true
		}
	}
	return false
}

func hotGroupLineCount(g *hotGroup) int {
	n := 0
	for _, gs := range g.sites {
		n += len(gs.lines)
	}
	return n
}

func hotTitleID(identity mediaIdentity) string {
	h := sha1.Sum([]byte(identity.key("hot")))
	return hotTitlePrefix + hex.EncodeToString(h[:6])
}

func buildHotSources(titleID string, g *hotGroup) []*Source {
	keys := make([]string, 0, len(g.sites))
	for k := range g.sites {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		gs := g.sites[k]
		sort.SliceStable(gs.lines, func(i, j int) bool {
			return len(gs.lines[i].Episodes) > len(gs.lines[j].Episodes)
		})
	}
	out := make([]*Source, 0, hotMaxSources)
	seenURL := map[string]bool{}
	seenID := map[string]bool{}
	for pass := 0; pass < 3 && len(out) < hotMaxSources; pass++ {
		for _, k := range keys {
			if len(out) >= hotMaxSources {
				break
			}
			gs := g.sites[k]
			if pass >= len(gs.lines) {
				continue
			}
			line := gs.lines[pass]
			if len(line.Episodes) == 0 {
				continue
			}
			eps := make([]Episode, 0, len(line.Episodes))
			for _, e := range line.Episodes {
				u := strings.TrimSpace(e.URL)
				if u == "" || !looksLikeDirectMedia(u) {
					continue
				}
				eps = append(eps, Episode{Name: strings.TrimSpace(e.Name), URL: u})
				if len(eps) >= 240 {
					break
				}
			}
			if len(eps) == 0 || seenURL[eps[0].URL] {
				continue
			}
			lineName := strings.TrimSpace(line.Name)
			if lineName == "" {
				lineName = fmt.Sprintf("线路 %d", pass+1)
			}
			label := gs.site.Name + " · " + lineName
			h := sha1.Sum([]byte(gs.site.Key + "|" + label + "|" + eps[0].URL))
			sid := titleID + "#" + hex.EncodeToString(h[:5])
			if seenID[sid] {
				continue
			}
			seenID[sid] = true
			seenURL[eps[0].URL] = true
			skillName := gs.skill.Name
			if skillName == "" {
				skillName = "在线源站"
			}
			notes := fmt.Sprintf("来源：%s（在线热播聚合）", skillName)
			if len(eps) > 1 {
				notes += fmt.Sprintf(" · 共 %d 集", len(eps))
			} else if gs.remarks != "" {
				notes += " · " + gs.remarks
			}
			out = append(out, &Source{
				ID: sid, TitleID: titleID, SkillID: hotSkillID, Label: label,
				Kind: detectKind(eps[0].URL), URL: eps[0].URL,
				Quality: detectQualityHint(lineName + " " + gs.remarks + " " + eps[0].Name),
				Notes:   notes, Headers: sanitizeSourceHeaders(gs.site.Headers),
				Enabled: true, InSkill: true, SiteKey: gs.site.Key, Episodes: eps,
			})
		}
	}
	return out
}

func hotSiteTimeoutFor(site *XptxSite) time.Duration {
	timeout := time.Duration(site.TimeoutSec) * time.Second
	if timeout <= 0 || timeout > hotSiteTimeout {
		timeout = hotSiteTimeout
	}
	return timeout
}

func hotSiteURL(site *XptxSite, ac, pg, typeID string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(site.API))
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("源站地址无效")
	}
	q := u.Query()
	q.Del("wd")
	q.Del("ids")
	q.Set("ac", ac)
	if pg != "" {
		q.Set("pg", pg)
	}
	if typeID != "" {
		q.Set("t", typeID)
	} else {
		q.Del("t")
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func (a *App) fetchHotCandidates(ctx context.Context, skill *XptxSkill, site *XptxSite, rawURL string, limit int) ([]hotCandidate, error) {
	if limit <= 0 {
		limit = hotSiteItemCap
	}
	body, err := a.xptxHTTPGet(ctx, rawURL, site.Headers, hotSiteTimeoutFor(site), 8<<20)
	if err != nil {
		return nil, err
	}
	root, err := decodeJSONMap(body)
	if err != nil {
		return nil, fmt.Errorf("源站返回非 JSON 数据")
	}
	list, _ := root["list"].([]any)
	out := make([]hotCandidate, 0, min(len(list), limit))
	for _, raw := range list {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		title := strings.TrimSpace(pickField(m, "vod_name", "title", "name"))
		if title == "" {
			continue
		}
		year := normalizeYear(pickField(m, "vod_year", "vod_pubdate", "year"))
		typeName := strings.TrimSpace(pickField(m, "type_name", "typeName", "type"))
		remarks := strings.TrimSpace(pickField(m, "vod_remarks", "vodRemarks", "remarks", "note"))
		pic := strings.TrimSpace(pickField(m, "vod_pic", "vodPic", "pic"))
		rawLines := parseCMSPlay(pickField(m, "vod_play_from", "play_from"), pickField(m, "vod_play_url", "play_url"))
		var lines []xptLine
		for _, l := range rawLines {
			eps := make([]xptEpisode, 0, len(l.Episodes))
			for _, e := range l.Episodes {
				link := strings.TrimSpace(e.URL)
				if link == "" || !looksLikeDirectMedia(link) {
					continue
				}
				eps = append(eps, xptEpisode{Name: strings.TrimSpace(e.Name), URL: link})
				if len(eps) >= 240 {
					break
				}
			}
			if len(eps) > 0 {
				lines = append(lines, xptLine{Name: strings.TrimSpace(l.Name), Episodes: eps})
			}
		}
		if len(lines) == 0 {
			continue
		}
		identity := newMediaIdentity(title, year, typeName)
		if identity.Title == "" {
			continue
		}
		out = append(out, hotCandidate{
			identity: identity, title: title, year: year, typeName: typeName,
			remarks: remarks, pic: pic,
			updatedAt: parseHotTime(pickField(m, "vod_time", "vodTime", "time")),
			site:      site, skill: skill, lines: lines,
		})
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (a *App) fetchHotSite(ctx context.Context, skill *XptxSkill, site *XptxSite) ([]hotCandidate, error) {
	rawURL, err := hotSiteURL(site, "videolist", "1", "")
	if err != nil {
		return nil, err
	}
	return a.fetchHotCandidates(ctx, skill, site, rawURL, hotSiteItemCap)
}

func (a *App) fetchHotSiteClasses(ctx context.Context, skill *XptxSkill, site *XptxSite) ([]hotClass, error) {
	rawURL, err := hotSiteURL(site, "list", "1", "")
	if err != nil {
		return nil, err
	}
	body, err := a.xptxHTTPGet(ctx, rawURL, site.Headers, hotSiteTimeoutFor(site), 8<<20)
	if err != nil {
		return nil, err
	}
	root, err := decodeJSONMap(body)
	if err != nil {
		return nil, fmt.Errorf("源站返回非 JSON 数据")
	}
	rawClasses, _ := root["class"].([]any)
	out := make([]hotClass, 0, len(rawClasses))
	for _, raw := range rawClasses {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		id := strings.TrimSpace(pickField(m, "type_id", "typeId", "id"))
		name := strings.TrimSpace(pickField(m, "type_name", "typeName", "name"))
		if id == "" || name == "" {
			continue
		}
		lower := strings.ToLower(name)
		if strings.Contains(lower, "伦理") || strings.Contains(lower, "福利") || strings.Contains(lower, "写真") || strings.Contains(lower, "情色") || strings.Contains(lower, "成人") {
			continue
		}
		out = append(out, hotClass{ID: id, Name: name})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("源站未返回分类列表")
	}
	return out, nil
}

func (a *App) fetchHotCategory(ctx context.Context, skill *XptxSkill, site *XptxSite, typeID string, page int) ([]hotCandidate, error) {
	if page <= 0 {
		page = 1
	}
	rawURL, err := hotSiteURL(site, "videolist", strconv.Itoa(page), typeID)
	if err != nil {
		return nil, err
	}
	return a.fetchHotCandidates(ctx, skill, site, rawURL, hotSiteItemCap)
}

// handleHot serves the online trending list derived from configured CMS sites,
// never from local watch history.
func (a *App) handleHot(w http.ResponseWriter, r *http.Request) {
	dev := a.scopedDeviceID(r, "")
	limit := 12
	if s := strings.TrimSpace(r.URL.Query().Get("limit")); s != "" {
		if n, err := strconv.Atoi(s); err == nil && n > 0 && n <= hotMaxTitles {
			limit = n
		}
	}
	a.maybeHotRefresh()

	a.hotMu.Lock()
	var ids []string
	var updatedAt time.Time
	var refreshing bool
	var lastErr string
	if a.hotCache != nil {
		ids = append([]string(nil), a.hotCache.ids...)
		updatedAt = a.hotCache.updatedAt
		lastErr = a.hotCache.lastErr
	}
	refreshing = a.hotRefreshing
	a.hotMu.Unlock()
	if len(ids) == 0 {
		ids = a.db.HotTitleIDs()
	}

	items := make([]hotItem, 0, limit)
	seen := map[string]bool{}
	for _, id := range ids {
		if len(items) >= limit {
			break
		}
		if seen[id] {
			continue
		}
		t := a.db.GetTitle(id)
		if t == nil {
			continue
		}
		seen[id] = true
		srcs := a.db.SourcesForTitle(id)
		visible := 0
		sites := map[string]struct{}{}
		maxEp, latestEp := 0, ""
		for _, s := range srcs {
			if !s.Enabled || !s.InSkill {
				continue
			}
			visible++
			key := strings.TrimSpace(s.SiteKey)
			if key == "" {
				key = s.ID
			}
			sites[key] = struct{}{}
			if n := len(s.Episodes); n >= maxEp {
				maxEp = n
				if n > 0 {
					latestEp = s.Episodes[n-1].Name
				}
			}
		}
		if visible == 0 {
			continue
		}
		var p *Progress
		if dev != "" {
			p = a.db.GetProgress(dev, id)
		}
		items = append(items, hotItem{
			Title: t, SourceCount: visible, SiteCount: len(sites),
			EpisodeCount: maxEp, LatestEpisode: latestEp,
			Progress: p, Reason: hotReason(len(sites)),
		})
	}

	out := map[string]any{
		"items":      items,
		"refreshing": refreshing,
	}
	if !updatedAt.IsZero() {
		out["updatedAt"] = updatedAt.Format(time.RFC3339)
	}
	if lastErr != "" && len(items) == 0 {
		out["error"] = lastErr
	}
	writeJSON(w, 200, out)
}
