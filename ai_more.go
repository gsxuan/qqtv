package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

// ---------- shared catalog briefs ----------

// AgentTitle is a compact catalog entry returned to clients alongside AI answers/recommendations.
type AgentTitle struct {
	ID          string   `json:"id"`
	Title       string   `json:"title"`
	Year        int      `json:"year,omitempty"`
	Poster      string   `json:"poster,omitempty"`
	Rating      float64  `json:"rating,omitempty"`
	Genres      []string `json:"genres,omitempty"`
	SourceCount int      `json:"sourceCount"`
}

func (a *App) countEnabledSources(titleID string) int {
	n := 0
	for _, s := range a.db.SourcesForTitle(titleID) {
		if s.Enabled && s.InSkill {
			n++
		}
	}
	return n
}

func (a *App) agentTitleBrief(t *Title) AgentTitle {
	return AgentTitle{
		ID:          t.ID,
		Title:       t.Title,
		Year:        t.Year,
		Poster:      t.Poster,
		Rating:      t.Rating,
		Genres:      append([]string(nil), t.Genres...),
		SourceCount: a.countEnabledSources(t.ID),
	}
}

func (a *App) agentResultTitles(ids []string) []AgentTitle {
	out := make([]AgentTitle, 0, len(ids))
	for _, id := range ids {
		if t := a.db.GetTitle(id); t != nil {
			out = append(out, a.agentTitleBrief(t))
		}
	}
	return out
}

// ---------- agent tool: filter_catalog ----------

func (a *App) agentToolFilter(args map[string]any) string {
	getStr := func(k string) string {
		if v, ok := args[k].(string); ok {
			return strings.TrimSpace(v)
		}
		return ""
	}
	getNum := func(k string) float64 {
		switch v := args[k].(type) {
		case float64:
			return v
		case int:
			return float64(v)
		case string:
			var f float64
			_, _ = fmt.Sscanf(v, "%f", &f)
			return f
		}
		return 0
	}
	genre := getStr("genre")
	region := getStr("region")
	keyword := getStr("keyword")
	year := int(getNum("year"))
	minRating := getNum("minRating")
	limit := int(getNum("limit"))
	if limit <= 0 {
		limit = 8
	}
	if limit > 12 {
		limit = 12
	}
	matchList := func(items []string, want string) bool {
		want = strings.ToLower(strings.TrimSpace(want))
		if want == "" {
			return false
		}
		for _, v := range items {
			lv := strings.ToLower(strings.TrimSpace(v))
			if lv == want || strings.Contains(lv, want) || strings.Contains(want, lv) {
				return true
			}
		}
		return false
	}
	type cand struct {
		t     *Title
		score float64
	}
	var list []cand
	for _, t := range a.db.TitlesSorted() {
		if year > 0 && t.Year != year {
			continue
		}
		if minRating > 0 && t.Rating < minRating {
			continue
		}
		if genre != "" && !matchList(t.Genres, genre) && !matchList(t.Tags, genre) {
			continue
		}
		if region != "" && !matchList(t.Regions, region) {
			continue
		}
		if keyword != "" {
			kw := strings.ToLower(keyword)
			hay := strings.ToLower(t.Title + " " + t.OriginalTitle + " " + t.Description + " " + strings.Join(t.Tags, " ") + " " + strings.Join(t.Genres, " ") + " " + strings.Join(t.Regions, " "))
			if !strings.Contains(hay, kw) && !fuzzyTitleMatch(t, a.db.GetMetaInfo(t.ID), keyword) {
				continue
			}
		}
		score := t.Rating*10 + float64(a.countEnabledSources(t.ID))
		if keyword != "" {
			score += 5
		}
		list = append(list, cand{t: t, score: score})
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].score > list[j].score })
	if len(list) > limit {
		list = list[:limit]
	}
	out := make([]map[string]any, 0, len(list))
	for _, c := range list {
		t := c.t
		srcs := a.db.SourcesForTitle(t.ID)
		brief := make([]map[string]any, 0, len(srcs))
		for _, s := range srcs {
			if s.Enabled && s.InSkill {
				brief = append(brief, a.sourceBrief(s))
			}
		}
		out = append(out, map[string]any{
			"titleId": t.ID, "title": t.Title, "year": t.Year, "genres": t.Genres, "tags": t.Tags,
			"regions": t.Regions, "rating": t.Rating, "description": trimText(t.Description, 120),
			"sourceCount": len(brief), "sources": brief,
		})
	}
	b, _ := json.Marshal(map[string]any{
		"total":   len(out),
		"results": out,
		"filters": map[string]any{"genre": genre, "region": region, "year": year, "minRating": minRating, "keyword": keyword},
	})
	return string(b)
}

// ---------- AI recommendations ----------

type AIRecommendItem struct {
	TitleID     string   `json:"titleId"`
	Title       string   `json:"title"`
	Year        int      `json:"year,omitempty"`
	Poster      string   `json:"poster,omitempty"`
	Rating      float64  `json:"rating,omitempty"`
	Genres      []string `json:"genres,omitempty"`
	SourceCount int      `json:"sourceCount"`
	Reason      string   `json:"reason,omitempty"`
	MatchScore  int      `json:"matchScore,omitempty"` // 匹配度 0-100，用于海报角标
	Watched     bool     `json:"watched,omitempty"`    // 是否已看过（推荐时过滤/标注）
}

type AIRecommendResult struct {
	Mode         string            `json:"mode"` // ai | fallback
	Answer       string            `json:"answer,omitempty"`
	Note         string            `json:"note,omitempty"`
	Items        []AIRecommendItem `json:"items"`
	Model        string            `json:"model,omitempty"`
	Tokens       TokenUsage        `json:"tokens"`
	BaseTitleID  string            `json:"baseTitleId,omitempty"`
	BaseTitle    string            `json:"baseTitle,omitempty"`
	TasteProfile string            `json:"tasteProfile,omitempty"` // 品味画像摘要
}

func (a *App) recItem(t *Title, reason string) AIRecommendItem {
	it := AIRecommendItem{
		TitleID: t.ID, Title: t.Title, Year: t.Year, Poster: t.Poster, Rating: t.Rating,
		Genres: append([]string(nil), t.Genres...), SourceCount: a.countEnabledSources(t.ID),
		Reason: trimText(strings.TrimSpace(reason), 60),
	}
	return it
}

func sharedLabels(a1, b1 []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, x := range a1 {
		lx := strings.ToLower(strings.TrimSpace(x))
		if lx == "" || seen[lx] {
			continue
		}
		for _, y := range b1 {
			if strings.ToLower(strings.TrimSpace(y)) == lx {
				seen[lx] = true
				out = append(out, x)
				break
			}
		}
	}
	return out
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// aiRecommendCandidates builds the candidate pool used for recommendation.
// When base != nil it excludes base and sorts by metadata similarity; otherwise it uses keyword hits or the whole catalog.
func (a *App) aiRecommendCandidates(base *Title, query string) []*Title {
	titles := a.db.TitlesSorted()
	if len(titles) == 0 {
		return nil
	}
	const maxCand = 32
	picked := map[string]bool{}
	var out []*Title
	add := func(t *Title) {
		if t == nil || picked[t.ID] {
			return
		}
		picked[t.ID] = true
		out = append(out, t)
	}
	if base != nil {
		type sc struct {
			t *Title
			s float64
		}
		var list []sc
		for _, t := range titles {
			if t.ID == base.ID {
				continue
			}
			s := float64(len(sharedLabels(t.Genres, base.Genres))) * 3
			s += float64(len(sharedLabels(t.Tags, base.Tags))) * 2
			if len(sharedLabels(t.Genres, base.Tags)) > 0 || len(sharedLabels(t.Tags, base.Genres)) > 0 {
				s += 1.5
			}
			if len(sharedLabels(t.Regions, base.Regions)) > 0 {
				s += 0.5
			}
			if t.Year > 0 && base.Year > 0 && absInt(t.Year-base.Year) <= 3 {
				s += 0.4
			}
			s += t.Rating / 20
			s += float64(a.countEnabledSources(t.ID)) - 3
			list = append(list, sc{t: t, s: s})
		}
		sort.SliceStable(list, func(i, j int) bool { return list[i].s > list[j].s })
		for _, x := range list {
			add(x.t)
			if len(out) >= maxCand {
				break
			}
		}
		return out
	}
	if q := strings.TrimSpace(query); q != "" {
		for _, h := range a.keywordSearch(q, "") {
			add(h.Title)
			if len(out) >= maxCand {
				break
			}
		}
	}
	if len(out) < maxCand {
		type sc struct {
			t *Title
			s float64
		}
		var list []sc
		for _, t := range titles {
			if picked[t.ID] {
				continue
			}
			list = append(list, sc{t: t, s: t.Rating*10 + float64(a.countEnabledSources(t.ID))})
		}
		sort.SliceStable(list, func(i, j int) bool { return list[i].s > list[j].s })
		for _, x := range list {
			add(x.t)
			if len(out) >= maxCand {
				break
			}
		}
	}
	return out
}

func (a *App) heuristicRecommend(base *Title, query string, cands []*Title, note string) AIRecommendResult {
	res := AIRecommendResult{Mode: "fallback", Note: note, Items: []AIRecommendItem{}}
	if base != nil {
		res.BaseTitleID = base.ID
		res.BaseTitle = base.Title
	}
	// 观看历史：用于过滤已看过的候选，并生成品味画像。
	watched := a.watchedTitleSet()
	genreCount := map[string]int{}
	for _, p := range a.db.AllProgress() {
		if !p.Completed && p.PositionSec <= 0 {
			continue
		}
		if t := a.db.GetTitle(p.TitleID); t != nil {
			for _, g := range t.Genres {
				genreCount[g]++
			}
		}
	}
	res.TasteProfile = tasteProfileText(genreCount)

	// 过滤已看过的候选（除非片库太小，保留部分）。
	unseen := make([]*Title, 0, len(cands))
	for _, t := range cands {
		if !watched[t.ID] {
			unseen = append(unseen, t)
		}
	}
	// 若过滤后不足，回退到全部候选（保证有推荐可看）。
	if len(unseen) >= 2 {
		cands = unseen
	}
	limit := 4
	if len(cands) < limit {
		limit = len(cands)
	}
	for i := 0; i < limit; i++ {
		t := cands[i]
		var reason string
		var shared []string
		if base != nil {
			shared = sharedLabels(t.Genres, base.Genres)
			if len(shared) == 0 {
				shared = sharedLabels(t.Tags, base.Tags)
			}
		}
		switch {
		case base != nil && len(shared) > 0:
			if len(shared) > 2 {
				shared = shared[:2]
			}
			reason = "同为 " + strings.Join(shared, " / ") + " 题材"
			if t.Rating > 0 {
				reason += fmt.Sprintf(" · ★ %.1f", t.Rating)
			}
		case base == nil && strings.TrimSpace(query) != "":
			reason = "匹配“" + trimText(strings.TrimSpace(query), 14) + "”"
		default:
			if t.Rating > 0 {
				reason = fmt.Sprintf("片库高分推荐 · ★ %.1f", t.Rating)
			} else {
				reason = "片库热门推荐"
			}
		}
		item := a.recItem(t, reason)
		item.MatchScore = recMatchScore(base, t)
		item.Watched = watched[t.ID]
		res.Items = append(res.Items, item)
	}
	switch {
	case len(res.Items) == 0:
		res.Answer = "片库内容还不够丰富，暂时没有可推荐的影片。"
	case base != nil:
		res.Answer = fmt.Sprintf("按题材与标签相似度，为你挑了 %d 部与《%s》风格接近的影片。", len(res.Items), base.Title)
	case strings.TrimSpace(query) != "":
		res.Answer = fmt.Sprintf("根据“%s”在片库中找到 %d 部相关影片。", trimText(strings.TrimSpace(query), 20), len(res.Items))
	default:
		res.Answer = fmt.Sprintf("从片库中挑了 %d 部值得一看的影片。", len(res.Items))
	}
	return res
}

// watchedTitleSet 返回「已看过/在看的标题」集合（Completed 或播放进度 > 0）。
func (a *App) watchedTitleSet() map[string]bool {
	out := map[string]bool{}
	for _, p := range a.db.AllProgress() {
		if p.Completed || p.PositionSec > 0 {
			out[p.TitleID] = true
		}
	}
	return out
}

// recMatchScore 计算候选与基准片之间的匹配度（0-100），用于海报角标。
func recMatchScore(base, t *Title) int {
	if base == nil {
		return 0
	}
	shared := sharedLabels(t.Genres, base.Genres)
	if len(shared) == 0 {
		shared = sharedLabels(t.Tags, base.Tags)
	}
	score := 0
	if len(shared) > 0 {
		score = 40 + min(30, len(shared)*10)
	}
	if len(base.Regions) > 0 && len(t.Regions) > 0 {
		if sharedLabels(base.Regions, t.Regions) != nil {
			score += 15
		}
	}
	if base.Year > 0 && t.Year > 0 {
		d := absInt(base.Year - t.Year)
		if d <= 1 {
			score += 15
		} else if d <= 5 {
			score += 8
		}
	}
	if t.Rating > 0 && t.Rating >= 7.5 {
		score += 10
	}
	if score > 100 {
		score = 100
	}
	return score
}

// tasteProfileText 根据观看历史中的题材分布生成品味画像摘要。
func tasteProfileText(genreCount map[string]int) string {
	if len(genreCount) == 0 {
		return ""
	}
	type kv struct {
		k string
		v int
	}
	arr := make([]kv, 0, len(genreCount))
	for k, v := range genreCount {
		if k != "" {
			arr = append(arr, kv{k, v})
		}
	}
	if len(arr) == 0 {
		return ""
	}
	sort.Slice(arr, func(i, j int) bool { return arr[i].v > arr[j].v })
	top := arr
	if len(top) > 3 {
		top = top[:3]
	}
	parts := make([]string, 0, len(top))
	for _, g := range top {
		parts = append(parts, g.k)
	}
	return "你近期偏好：" + strings.Join(parts, "、")
}

func extractJSONObject(s string) string {
	s = strings.TrimSpace(s)
	if strings.Contains(s, "```") {
		s = strings.ReplaceAll(s, "```json", "")
		s = strings.ReplaceAll(s, "```JSON", "")
		s = strings.ReplaceAll(s, "```", "")
	}
	start := strings.Index(s, "{")
	end := strings.LastIndex(s, "}")
	if start >= 0 && end > start {
		return s[start : end+1]
	}
	return strings.TrimSpace(s)
}

// Recommend suggests similar titles for base or titles matching a free-form request.
// Without a configured model it falls back to metadata similarity / keyword matching.
func (a *AI) Recommend(ctx context.Context, titleID, query string) AIRecommendResult {
	titleID = strings.TrimSpace(titleID)
	query = strings.TrimSpace(query)
	base := a.app.db.GetTitle(titleID)
	cands := a.app.aiRecommendCandidates(base, query)
	if len(cands) == 0 {
		res := a.app.heuristicRecommend(base, query, cands, "")
		if base != nil {
			res.Answer = "片库里只有这一部影片，暂时没有可推荐的相似内容。"
		}
		return res
	}
	cfg := a.app.db.GetAIConfig()
	if !aiConfigured(cfg) {
		return a.app.heuristicRecommend(base, query, cands, "尚未配置 AI 模型，已按题材、标签与关键词在本地推荐。")
	}

	// Compact candidate list for the prompt.
	candBriefs := make([]map[string]any, 0, len(cands))
	candMap := make(map[string]*Title, len(cands))
	for _, t := range cands {
		candMap[t.ID] = t
		candBriefs = append(candBriefs, map[string]any{
			"id": t.ID, "title": t.Title, "year": t.Year, "genres": t.Genres, "tags": t.Tags,
			"rating": t.Rating, "desc": trimText(t.Description, 70),
		})
	}
	task := "推荐片库中值得一看的影片"
	if base != nil {
		task = "根据当前影片推荐风格相近的影片"
	} else if query != "" {
		task = "根据用户需求推荐影片：" + query
	}
	payload := map[string]any{"task": task, "candidates": candBriefs}
	if base != nil {
		payload["base"] = map[string]any{
			"title": base.Title, "year": base.Year, "genres": base.Genres, "tags": base.Tags,
			"rating": base.Rating, "desc": trimText(base.Description, 100),
		}
	}
	ub, _ := json.Marshal(payload)

	system := `你是 QQTV 片库的推荐编辑。只能从用户提供的 candidates 列表中挑选影片，绝不能编造候选之外的影片、片名或 ID。
只输出一个 JSON 对象，不要输出解释文字或代码块标记，格式：
{"answer":"一句话总述推荐思路（不超过50字）","items":[{"titleId":"候选中的id","reason":"推荐理由（不超过28字）"}]}
规则：
1. 推荐 3-5 部（候选不足则全部给出），按相关度从高到低排序。
2. 如果用户需求或当前影片带有明确条件（类型、年份、评分、地区），必须严格满足。
3. 如果当前影片 base 存在，items 中不要包含 base 自身。
4. reason 要具体，结合候选的题材、评分、年份或简介，不要空泛。`

	reqCtx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	t0 := time.Now()
	msg, usage, err := a.chat(reqCtx, cfg, []ChatMessage{
		{Role: "system", Content: system},
		{Role: "user", Content: string(ub)},
	}, nil, 700)
	rec := AICallLog{
		At: time.Now(), Kind: "recommend", Model: cfg.Model,
		PromptTokens: usage.PromptTokens, CompletionTokens: usage.CompletionTokens,
		TotalTokens: usage.TotalTokens, CachedTokens: usage.CachedTokens,
		Ms: int(time.Since(t0).Milliseconds()), OK: err == nil,
	}
	if err != nil {
		rec.Error = err.Error()
		a.app.db.RecordAICall(rec)
		return a.app.heuristicRecommend(base, query, cands, "AI 调用失败（"+trimText(err.Error(), 60)+"），已改用本地规则推荐。")
	}
	a.app.db.RecordAICall(rec)

	var parsed struct {
		Answer string `json:"answer"`
		Items  []struct {
			TitleID string `json:"titleId"`
			Reason  string `json:"reason"`
		} `json:"items"`
	}
	if jerr := json.Unmarshal([]byte(extractJSONObject(extractText(msg.Content))), &parsed); jerr != nil {
		return a.app.heuristicRecommend(base, query, cands, "AI 返回格式无法解析，已改用本地规则推荐。")
	}
	res := AIRecommendResult{Mode: "ai", Answer: trimText(strings.TrimSpace(parsed.Answer), 120), Model: cfg.Model, Tokens: usage}
	if base != nil {
		res.BaseTitleID = base.ID
		res.BaseTitle = base.Title
	}
	watched := a.app.watchedTitleSet()
	genreCount := map[string]int{}
	for _, p := range a.app.db.AllProgress() {
		if !p.Completed && p.PositionSec <= 0 {
			continue
		}
		if tt := a.app.db.GetTitle(p.TitleID); tt != nil {
			for _, g := range tt.Genres {
				genreCount[g]++
			}
		}
	}
	res.TasteProfile = tasteProfileText(genreCount)
	seen := map[string]bool{}
	for _, it := range parsed.Items {
		t := candMap[strings.TrimSpace(it.TitleID)]
		if t == nil || seen[t.ID] {
			continue
		}
		seen[t.ID] = true
		item := a.app.recItem(t, it.Reason)
		item.MatchScore = recMatchScore(base, t)
		item.Watched = watched[t.ID]
		res.Items = append(res.Items, item)
		if len(res.Items) >= 6 {
			break
		}
	}
	if len(res.Items) == 0 {
		return a.app.heuristicRecommend(base, query, cands, "AI 未返回有效推荐，已改用本地规则推荐。")
	}
	if res.Answer == "" {
		res.Answer = "为你挑选了以下影片。"
	}
	return res
}

// ---------- AI insight (看点 / 简介) ----------

type AIInsightResult struct {
	TitleID string     `json:"titleId"`
	Text    string     `json:"text"`
	Mode    string     `json:"mode"` // ai | fallback
	Note    string     `json:"note,omitempty"`
	Model   string     `json:"model,omitempty"`
	Tokens  TokenUsage `json:"tokens"`
}

type aiInsightEntry struct {
	Text string
	Mode string
	At   time.Time
}

var aiInsightCache sync.Map // key -> aiInsightEntry

func fallbackInsight(t *Title) string {
	parts := []string{}
	if desc := strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(t.Description, "\r", " "), "\n", " ")); desc != "" {
		parts = append(parts, trimText(desc, 130))
	}
	bits := []string{}
	if t.Year > 0 {
		bits = append(bits, fmt.Sprintf("%d 年", t.Year))
	}
	if len(t.Regions) > 0 {
		bits = append(bits, t.Regions[0])
	}
	if len(t.Genres) > 0 {
		gs := t.Genres
		if len(gs) > 3 {
			gs = gs[:3]
		}
		bits = append(bits, strings.Join(gs, " / "))
	}
	if t.Rating > 0 {
		bits = append(bits, fmt.Sprintf("评分 %.1f", t.Rating))
	}
	if len(bits) > 0 {
		parts = append(parts, "《"+t.Title+"》"+strings.Join(bits, " · ")+"。")
	}
	if len(parts) == 0 {
		return "暂无更多影片信息。"
	}
	return strings.Join(parts, " ")
}

// Insight generates a short spoiler-free highlight paragraph for a title.
func (a *AI) Insight(ctx context.Context, t *Title) AIInsightResult {
	if t == nil {
		return AIInsightResult{Mode: "fallback"}
	}
	cfg := a.app.db.GetAIConfig()
	if !aiConfigured(cfg) {
		return AIInsightResult{TitleID: t.ID, Text: fallbackInsight(t), Mode: "fallback", Note: "尚未配置 AI 模型，已根据片库简介生成看点。"}
	}
	cacheKey := strings.Join([]string{t.ID, cfg.BaseURL, cfg.Model, t.Title, t.Description, strings.Join(t.Genres, ",")}, "|")
	if v, ok := aiInsightCache.Load(cacheKey); ok {
		if e, ok := v.(aiInsightEntry); ok && time.Since(e.At) < 12*time.Hour && e.Text != "" {
			return AIInsightResult{TitleID: t.ID, Text: e.Text, Mode: e.Mode, Model: cfg.Model}
		}
	}
	meta := map[string]any{
		"title": t.Title, "originalTitle": t.OriginalTitle, "year": t.Year, "rating": t.Rating,
		"genres": t.Genres, "regions": t.Regions, "tags": t.Tags,
		"description": trimText(t.Description, 400), "sourceCount": a.app.countEnabledSources(t.ID),
	}
	mb, _ := json.Marshal(meta)
	reqCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	t0 := time.Now()
	msg, usage, err := a.chat(reqCtx, cfg, []ChatMessage{
		{Role: "system", Content: "你是影视编辑。根据给定影片信息，用简体中文写一段 60-100 字的看点介绍：说明类型气质、适合什么样的观众、以及一个不剧透的亮点。不要编造给定信息之外的情节、演员或奖项，不要使用列表符号或标题，只输出正文。"},
		{Role: "user", Content: string(mb)},
	}, nil, 240)
	rec := AICallLog{
		At: time.Now(), Kind: "insight", Model: cfg.Model,
		PromptTokens: usage.PromptTokens, CompletionTokens: usage.CompletionTokens,
		TotalTokens: usage.TotalTokens, CachedTokens: usage.CachedTokens,
		Ms: int(time.Since(t0).Milliseconds()), OK: err == nil,
	}
	if err != nil {
		rec.Error = err.Error()
		a.app.db.RecordAICall(rec)
		return AIInsightResult{TitleID: t.ID, Text: fallbackInsight(t), Mode: "fallback", Note: "AI 生成失败（" + trimText(err.Error(), 60) + "），已显示片库简介。", Model: cfg.Model, Tokens: usage}
	}
	a.app.db.RecordAICall(rec)
	text := strings.TrimSpace(extractText(msg.Content))
	text = strings.Trim(text, "\"“”")
	text = trimText(text, 260)
	if text == "" {
		return AIInsightResult{TitleID: t.ID, Text: fallbackInsight(t), Mode: "fallback", Note: "AI 未返回内容，已显示片库简介。", Model: cfg.Model, Tokens: usage}
	}
	aiInsightCache.Store(cacheKey, aiInsightEntry{Text: text, Mode: "ai", At: time.Now()})
	return AIInsightResult{TitleID: t.ID, Text: text, Mode: "ai", Model: cfg.Model, Tokens: usage}
}

// ---------- HTTP handlers ----------

func (a *App) handleAIRecommend(w http.ResponseWriter, r *http.Request) {
	var body struct {
		TitleID  string `json:"titleId"`
		Query    string `json:"query"`
		DeviceID string `json:"deviceId"`
	}
	if err := readJSON(r, &body, 1<<20); err != nil {
		writeErr(w, 400, "请求格式错误")
		return
	}
	res := a.ai.Recommend(r.Context(), body.TitleID, body.Query)
	writeJSON(w, 200, res)
}

func (a *App) handleAIInsight(w http.ResponseWriter, r *http.Request) {
	var body struct {
		TitleID string `json:"titleId"`
	}
	if err := readJSON(r, &body, 1<<20); err != nil {
		writeErr(w, 400, "请求格式错误")
		return
	}
	t := a.db.GetTitle(strings.TrimSpace(body.TitleID))
	if t == nil {
		writeErr(w, 404, "影片不存在")
		return
	}
	res := a.ai.Insight(r.Context(), t)
	writeJSON(w, 200, res)
}
