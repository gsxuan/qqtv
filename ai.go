package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"
	"unicode"
)

type ToolCall struct {
	ID       string       `json:"id"`
	Type     string       `json:"type"`
	Function ToolFunction `json:"function"`
}

type ToolFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type ChatMessage struct {
	Role       string     `json:"role"`
	Content    any        `json:"content"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
}

type TokenUsage struct {
	PromptTokens     int `json:"promptTokens"`
	CompletionTokens int `json:"completionTokens"`
	TotalTokens      int `json:"totalTokens"`
	CachedTokens     int `json:"cachedTokens,omitempty"`
}

func (u *TokenUsage) add(v TokenUsage) {
	u.PromptTokens += v.PromptTokens
	u.CompletionTokens += v.CompletionTokens
	u.TotalTokens += v.TotalTokens
	u.CachedTokens += v.CachedTokens
}

func newChatSessionID() string {
	var b [6]byte
	if _, err := rand.Read(b[:]); err == nil {
		return "chat-" + hex.EncodeToString(b[:])
	}
	return fmt.Sprintf("chat-%d", time.Now().UnixNano())
}

type AI struct {
	app    *App
	client *http.Client
}

func NewAI(app *App) *AI {
	tr := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 90 * time.Second,
		ForceAttemptHTTP2:     true,
	}
	return &AI{app: app, client: &http.Client{Transport: tr}}
}

func aiConfigured(cfg AIConfig) bool {
	return strings.TrimSpace(cfg.BaseURL) != "" && strings.TrimSpace(cfg.Model) != ""
}

func chatEndpoint(baseURL string) string {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if strings.HasSuffix(base, "/chat/completions") {
		return base
	}
	return base + "/chat/completions"
}

func extractText(c any) string {
	switch v := c.(type) {
	case string:
		return v
	case []any:
		var sb strings.Builder
		for _, part := range v {
			if m, ok := part.(map[string]any); ok {
				if t, ok := m["text"].(string); ok {
					sb.WriteString(t)
				}
			}
		}
		return sb.String()
	case nil:
		return ""
	default:
		return fmt.Sprint(v)
	}
}

func (a *AI) chatRaw(ctx context.Context, cfg AIConfig, body map[string]any) (*ChatMessage, TokenUsage, error) {
	body["model"] = cfg.Model
	body["stream"] = false
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, TokenUsage{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, chatEndpoint(cfg.BaseURL), bytes.NewReader(payload))
	if err != nil {
		return nil, TokenUsage{}, fmt.Errorf("无效的 Base URL: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if cfg.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+cfg.APIKey)
	}
	resp, err := a.client.Do(req)
	if err != nil {
		return nil, TokenUsage{}, fmt.Errorf("请求 AI 接口失败: %v", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, TokenUsage{}, fmt.Errorf("读取 AI 响应失败: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		msg := strings.TrimSpace(string(raw))
		if json.Unmarshal(raw, &e) == nil && e.Error.Message != "" {
			msg = e.Error.Message
		}
		if len(msg) > 300 {
			msg = msg[:300]
		}
		return nil, TokenUsage{}, fmt.Errorf("AI 接口返回 HTTP %d: %s", resp.StatusCode, msg)
	}
	var out struct {
		Choices []struct {
			Message ChatMessage `json:"message"`
		} `json:"choices"`
		Usage struct {
			PromptTokens        int `json:"prompt_tokens"`
			CompletionTokens    int `json:"completion_tokens"`
			TotalTokens         int `json:"total_tokens"`
			PromptTokensDetails struct {
				CachedTokens int `json:"cached_tokens"`
			} `json:"prompt_tokens_details"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, TokenUsage{}, fmt.Errorf("AI 响应解析失败: %v", err)
	}
	if len(out.Choices) == 0 {
		return nil, TokenUsage{}, fmt.Errorf("AI 响应中没有 choices")
	}
	usage := TokenUsage{
		PromptTokens:     out.Usage.PromptTokens,
		CompletionTokens: out.Usage.CompletionTokens,
		TotalTokens:      out.Usage.TotalTokens,
		CachedTokens:     out.Usage.PromptTokensDetails.CachedTokens,
	}
	if usage.TotalTokens == 0 && (usage.PromptTokens > 0 || usage.CompletionTokens > 0) {
		usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens
	}
	return &out.Choices[0].Message, usage, nil
}

func (a *AI) chat(ctx context.Context, cfg AIConfig, messages []ChatMessage, tools []any, maxTokens int) (*ChatMessage, TokenUsage, error) {
	body := map[string]any{
		"messages":    messages,
		"temperature": 0.2,
		"max_tokens":  maxTokens,
	}
	if len(tools) > 0 {
		body["tools"] = tools
		body["tool_choice"] = "auto"
	}
	return a.chatRaw(ctx, cfg, body)
}

func (a *AI) Test(ctx context.Context, cfg AIConfig) (string, time.Duration, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	t0 := time.Now()
	msg, usage, err := a.chat(ctx, cfg, []ChatMessage{{Role: "user", Content: "请只回复两个字母：OK"}}, nil, 16)
	elapsed := time.Since(t0)
	rec := AICallLog{
		At: time.Now(), Kind: "test", Model: cfg.Model,
		PromptTokens: usage.PromptTokens, CompletionTokens: usage.CompletionTokens,
		TotalTokens: usage.TotalTokens, CachedTokens: usage.CachedTokens,
		Ms: int(elapsed.Milliseconds()), OK: err == nil,
	}
	if err != nil {
		rec.Error = err.Error()
		a.app.db.RecordAICall(rec)
		return "", elapsed, err
	}
	a.app.db.RecordAICall(rec)
	return strings.TrimSpace(extractText(msg.Content)), elapsed, nil
}

// ---- keyword search ----

func tokenize(q string) []string {
	q = strings.ToLower(q)
	var tokens []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			tokens = append(tokens, cur.String())
			cur.Reset()
		}
	}
	for _, r := range q {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			cur.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	return tokens
}

type SearchHit struct {
	Title  *Title
	Score  int
	Detail bool
}

func (a *App) keywordSearch(query, tag string) []SearchHit {
	titles := a.db.TitlesSorted()
	q := strings.ToLower(strings.TrimSpace(query))
	tag = strings.ToLower(strings.TrimSpace(tag))
	if q == "" && tag == "" {
		hits := make([]SearchHit, 0, len(titles))
		for _, t := range titles {
			hits = append(hits, SearchHit{Title: t, Score: 1})
		}
		return hits
	}
	tokens := tokenize(q)
	var hits []SearchHit
	for _, t := range titles {
		hay := strings.ToLower(t.Title + " " + t.Description + " " + strings.Join(t.Tags, " ") + " " + fmt.Sprint(t.Year))
		score := 0
		if q != "" && strings.Contains(hay, q) {
			score += 4
		}
		for _, tok := range tokens {
			if len([]rune(tok)) < 2 && len(tokens) > 1 {
				continue
			}
			if strings.Contains(hay, tok) {
				score += 2
			}
		}
		if tag != "" && strings.Contains(strings.ToLower(strings.Join(t.Tags, " ")), tag) {
			score += 3
		}
		if score > 0 {
			hits = append(hits, SearchHit{Title: t, Score: score})
		}
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].Score > hits[j].Score })
	return hits
}

func (a *App) sourceBrief(src *Source) map[string]any {
	return map[string]any{
		"id": src.ID, "label": src.Label, "kind": src.Kind, "quality": src.Quality,
		"bitrateKbps": src.BitrateKbps, "notes": src.Notes,
	}
}

func (a *App) agentToolSearch(query, tag string) string {
	hits := a.keywordSearch(query, tag)
	if len(hits) > 8 {
		hits = hits[:8]
	}
	out := make([]map[string]any, 0, len(hits))
	for _, h := range hits {
		t := h.Title
		srcs := a.db.SourcesForTitle(t.ID)
		brief := make([]map[string]any, 0, len(srcs))
		for _, s := range srcs {
			if s.Enabled && s.InSkill {
				brief = append(brief, a.sourceBrief(s))
			}
		}
		out = append(out, map[string]any{
			"titleId": t.ID, "title": t.Title, "year": t.Year, "tags": t.Tags,
			"description": t.Description, "license": t.License, "sources": brief,
		})
	}
	b, _ := json.Marshal(map[string]any{"results": out})
	return string(b)
}

func (a *App) agentToolListSources(titleID string) string {
	t := a.db.GetTitle(titleID)
	if t == nil {
		return `{"error":"titleId 不存在"}`
	}
	srcs := a.db.SourcesForTitle(titleID)
	brief := make([]map[string]any, 0, len(srcs))
	for _, s := range srcs {
		if s.Enabled && s.InSkill {
			brief = append(brief, a.sourceBrief(s))
		}
	}
	b, _ := json.Marshal(map[string]any{"titleId": t.ID, "title": t.Title, "sources": brief})
	return string(b)
}

func (a *App) agentTools() []any {
	return []any{
		map[string]any{
			"type": "function",
			"function": map[string]any{
				"name":        "search_catalog",
				"description": "按关键词或题材搜索片库中的影片，返回匹配的影片列表及各自可用资源。",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"query": map[string]any{"type": "string", "description": "搜索关键词：片名、译名、类型、年份或主题描述"},
						"tags":  map[string]any{"type": "string", "description": "可选，题材标签，如 动画、科幻"},
					},
					"required": []string{"query"},
				},
			},
		},
		map[string]any{
			"type": "function",
			"function": map[string]any{
				"name":        "list_sources",
				"description": "列出指定影片在片库中的所有可用播放资源（清晰度、类型、码率）。",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"titleId": map[string]any{"type": "string", "description": "search_catalog 或 filter_catalog 返回的 titleId"},
					},
					"required": []string{"titleId"},
				},
			},
		},
		map[string]any{
			"type": "function",
			"function": map[string]any{
				"name":        "filter_catalog",
				"description": "按题材类型、地区、年份、最低评分、关键词等条件筛选片库，适合条件型找片需求；多个条件可同时传入（AND 关系）。",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"genre":     map[string]any{"type": "string", "description": "题材/类型，如 科幻、动作、动画、悬疑、喜剧"},
						"region":    map[string]any{"type": "string", "description": "地区，如 中国大陆、美国、日本"},
						"year":      map[string]any{"type": "integer", "description": "上映年份，如 2024"},
						"minRating": map[string]any{"type": "number", "description": "最低评分（0-10），如 8 表示 8 分以上"},
						"keyword":   map[string]any{"type": "string", "description": "可选，片名/简介/标签中的关键词"},
						"limit":     map[string]any{"type": "integer", "description": "最多返回条数，默认 8，最大 12"},
					},
				},
			},
		},
	}
}

type AgentResult struct {
	Mode      string       `json:"mode"` // ai | fallback
	Answer    string       `json:"answer"`
	TitleIDs  []string     `json:"titleIds"`
	Titles    []AgentTitle `json:"titles,omitempty"`
	Note      string       `json:"note,omitempty"`
	SessionID string       `json:"sessionId,omitempty"`
	Model     string       `json:"model,omitempty"`
	Tokens    TokenUsage   `json:"tokens"`
}

const agentSystemPrompt = `你是 QQTV 片库的找片助理。
规则：
1. 先用工具 search_catalog 按关键词查找片库；遇到“2024 年 8 分以上的科幻片”“有哪些动画”“中国大陆的悬疑片”这类条件筛选时用 filter_catalog；必要时用 list_sources 查看某部影片的资源。
2. 如果第一次搜索结果太少，可以换关键词、放宽或调整条件再查一次。
3. 只能推荐工具返回的影片和资源，绝不能编造片名、链接或片库里没有的内容。
4. 如果片库里确实没有用户要找的内容，如实说明并建议用户换个说法或先去「设置 → 资源与源站」添加更多源。
5. 用简体中文回答，不超过 120 字：先直接回应需求，再点出推荐的 1-3 部片名以及推荐理由（类型、评分或资源概况）。`

func dedupeIDs(ids []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if id != "" && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

// Ask runs the AI agent (tool calling) and records the conversation session plus token usage.
// Falls back to keyword search when AI is not configured or fails.
func (a *AI) Ask(ctx context.Context, query, sessionID, deviceID string) AgentResult {
	query = strings.TrimSpace(query)
	if query == "" {
		return AgentResult{Mode: "fallback", Answer: "请输入你想看的内容。"}
	}
	db := a.app.db
	now := time.Now()
	sess := db.GetAISession(strings.TrimSpace(sessionID))
	if sess == nil {
		sess = &AIChatSession{ID: newChatSessionID(), DeviceID: sanitizeDevice(deviceID), CreatedAt: now}
	}
	if strings.TrimSpace(sess.Title) == "" {
		sess.Title = trimText(query, 40)
	}
	cfg := db.GetAIConfig()
	if cfg.Model != "" {
		sess.Model = cfg.Model
	}

	// Rebuild lightweight conversation context from stored messages.
	var history []ChatMessage
	for _, m := range sess.Messages {
		if (m.Role == "user" || m.Role == "assistant") && strings.TrimSpace(m.Content) != "" {
			history = append(history, ChatMessage{Role: m.Role, Content: m.Content})
		}
	}
	if len(history) > 20 {
		history = history[len(history)-20:]
	}
	sess.Messages = append(sess.Messages, AISessionMessage{Role: "user", Content: query, At: now})

	calls := 0
	saveSession := func(result AgentResult, usedTools []string) AgentResult {
		result.TitleIDs = dedupeIDs(result.TitleIDs)
		result.Titles = a.app.agentResultTitles(result.TitleIDs)
		sess.UpdatedAt = time.Now()
		sess.Mode = result.Mode
		sess.TotalTokens += result.Tokens.TotalTokens
		sess.PromptTokens += result.Tokens.PromptTokens
		sess.CompletionTokens += result.Tokens.CompletionTokens
		sess.Calls += calls
		if result.Answer != "" {
			sess.Messages = append(sess.Messages, AISessionMessage{Role: "assistant", Content: result.Answer, ToolCalls: usedTools, At: time.Now()})
		}
		db.SaveAISession(sess)
		result.SessionID = sess.ID
		if result.Model == "" {
			result.Model = cfg.Model
		}
		return result
	}

	if !aiConfigured(cfg) {
		res := a.app.fallbackAnswer(query, "尚未配置 AI 模型，已按关键词检索。")
		res.Model = ""
		return saveSession(res, nil)
	}
	reqCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()

	messages := []ChatMessage{
		{Role: "system", Content: agentSystemPrompt},
	}
	messages = append(messages, history...)
	messages = append(messages, ChatMessage{Role: "user", Content: query})
	tools := a.app.agentTools()
	var foundIDs []string
	var usedTools []string
	totalUsage := TokenUsage{}

	for round := 0; round < 5; round++ {
		t0 := time.Now()
		msg, usage, err := a.chat(reqCtx, cfg, messages, tools, 500)
		calls++
		totalUsage.add(usage)
		rec := AICallLog{
			At: time.Now(), Kind: "ask", Model: cfg.Model, SessionID: sess.ID,
			PromptTokens: usage.PromptTokens, CompletionTokens: usage.CompletionTokens,
			TotalTokens: usage.TotalTokens, CachedTokens: usage.CachedTokens,
			Ms: int(time.Since(t0).Milliseconds()), OK: err == nil,
		}
		if err != nil {
			rec.Error = err.Error()
			db.RecordAICall(rec)
			res := a.app.fallbackAnswer(query, "AI 调用失败（"+err.Error()+"），已改用关键词检索。")
			res.Tokens = totalUsage
			res.Model = cfg.Model
			return saveSession(res, usedTools)
		}
		db.RecordAICall(rec)
		if len(msg.ToolCalls) == 0 {
			ans := strings.TrimSpace(extractText(msg.Content))
			if ans == "" {
				res := a.app.fallbackAnswer(query, "AI 未返回内容，已改用关键词检索。")
				res.Tokens = totalUsage
				res.Model = cfg.Model
				return saveSession(res, usedTools)
			}
			if len(foundIDs) == 0 {
				hits := a.app.keywordSearch(query, "")
				for i, h := range hits {
					if i >= 6 {
						break
					}
					foundIDs = append(foundIDs, h.Title.ID)
				}
			}
			res := AgentResult{Mode: "ai", Answer: ans, TitleIDs: dedupeIDs(foundIDs), Tokens: totalUsage, Model: cfg.Model}
			return saveSession(res, usedTools)
		}
		messages = append(messages, ChatMessage{Role: "assistant", Content: msg.Content, ToolCalls: msg.ToolCalls})
		for _, tc := range msg.ToolCalls {
			var args map[string]any
			_ = json.Unmarshal([]byte(tc.Function.Arguments), &args)
			getStr := func(k string) string {
				if v, ok := args[k].(string); ok {
					return v
				}
				return ""
			}
			argHint := getStr("query")
			if argHint == "" {
				argHint = getStr("titleId")
			}
			if argHint != "" {
				usedTools = append(usedTools, tc.Function.Name+"("+trimText(argHint, 24)+")")
			} else {
				usedTools = append(usedTools, tc.Function.Name)
			}
			var result string
			switch tc.Function.Name {
			case "search_catalog":
				result = a.app.agentToolSearch(getStr("query"), getStr("tags"))
				var parsed struct {
					Results []struct {
						TitleID string `json:"titleId"`
					} `json:"results"`
				}
				if json.Unmarshal([]byte(result), &parsed) == nil {
					for _, r := range parsed.Results {
						foundIDs = append(foundIDs, r.TitleID)
					}
				}
			case "list_sources":
				tid := getStr("titleId")
				result = a.app.agentToolListSources(tid)
				if a.app.db.GetTitle(tid) != nil {
					foundIDs = append(foundIDs, tid)
				}
			case "filter_catalog":
				result = a.app.agentToolFilter(args)
				var parsed struct {
					Results []struct {
						TitleID string `json:"titleId"`
					} `json:"results"`
				}
				if json.Unmarshal([]byte(result), &parsed) == nil {
					for _, r := range parsed.Results {
						foundIDs = append(foundIDs, r.TitleID)
					}
				}
			default:
				result = `{"error":"unknown tool"}`
			}
			messages = append(messages, ChatMessage{Role: "tool", ToolCallID: tc.ID, Content: result})
		}
	}
	res := a.app.fallbackAnswer(query, "AI 多轮调用未得出结论，已改用关键词检索。")
	res.Tokens = totalUsage
	res.Model = cfg.Model
	return saveSession(res, usedTools)
}

func (a *App) fallbackAnswer(query, note string) AgentResult {
	hits := a.keywordSearch(query, "")
	ids := []string{}
	for i, h := range hits {
		if i >= 8 {
			break
		}
		ids = append(ids, h.Title.ID)
	}
	answer := "片库里没有找到匹配的内容。"
	if len(ids) > 0 {
		names := make([]string, 0, len(ids))
		for _, h := range hits {
			if len(names) >= 3 {
				break
			}
			names = append(names, "《"+h.Title.Title+"》")
		}
		answer = "找到 " + strings.Join(names, "、") + " 等 " + fmt.Sprint(len(ids)) + " 部相关内容。"
	}
	return AgentResult{Mode: "fallback", Answer: answer, TitleIDs: ids, Note: note}
}

// ExplainRanking asks the LLM for a short Chinese recommendation based on measured probe results.
func (a *AI) ExplainRanking(ctx context.Context, title string, ranking []RankItem) string {
	cfg := a.app.db.GetAIConfig()
	if !aiConfigured(cfg) || len(ranking) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("影片《" + title + "》各资源在当前网络下的实测数据：\n")
	for i, r := range ranking {
		if r.Score == 0 {
			sb.WriteString(fmt.Sprintf("%d. %s：不可用（%s）\n", i+1, r.Label, r.Reason))
			continue
		}
		sb.WriteString(fmt.Sprintf("%d. %s：综合分 %d，%s\n", i+1, r.Label, r.Score, r.Reason))
	}
	sb.WriteString("请用简体中文写 1-2 句话（不超过 80 字），告诉用户推荐哪个源以及原因，重点对比速度和稳定性。不要编造数据中没有的信息。")
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	t0 := time.Now()
	msg, usage, err := a.chat(ctx, cfg, []ChatMessage{
		{Role: "system", Content: "你是视频播放器里的选源助手，回答简洁、基于给定实测数据。"},
		{Role: "user", Content: sb.String()},
	}, nil, 200)
	rec := AICallLog{
		At: time.Now(), Kind: "explain", Model: cfg.Model,
		PromptTokens: usage.PromptTokens, CompletionTokens: usage.CompletionTokens,
		TotalTokens: usage.TotalTokens, CachedTokens: usage.CachedTokens,
		Ms: int(time.Since(t0).Milliseconds()), OK: err == nil,
	}
	if err != nil {
		rec.Error = err.Error()
		a.app.db.RecordAICall(rec)
		return ""
	}
	a.app.db.RecordAICall(rec)
	return strings.TrimSpace(extractText(msg.Content))
}
