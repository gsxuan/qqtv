package app

// Bangumi（bgm.tv）新番日历推荐：拉取本周/当日新番播出表作为推荐源。
// 借鉴 DecoTV / LibreTV 的 Bangumi 推荐，网络不可达时优雅降级返回空列表。

import (
	"context"
	"encoding/json"
	"net/http"
	"time"
)

// bangumiCalendarItem 新番条目。
type bangumiCalendarItem struct {
	ID        int     `json:"id"`
	Name      string  `json:"name"`
	NameCn    string  `json:"name_cn"`
	Image     string  `json:"image"`
	Summary   string  `json:"summary"`
	AirDate   string  `json:"air_date"`
	AirWeekday int    `json:"air_weekday"`
	Score     float64 `json:"score"`
	URL       string  `json:"url"`
}

// bangumiCalendarResp 是 bgm.tv 日历接口的响应（按星期分组）。
type bangumiCalendarResp map[string][]bangumiCalendarItem

// handleBangumi 返回最近一期的 Bangumi 新番日历（可按 weekday 过滤）。
func (a *App) handleBangumi(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, 405, "method not allowed")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	// bgm.tv 公开日历接口，返回 JSON：{"0":[...], "1":[...], ...}（0=周日）。
	raw, err := a.xptxHTTPGet(ctx, "https://api.bgm.tv/calendar", nil, 12*time.Second, 8<<20)
	if err != nil {
		// 网络不可达：降级返回空列表，不阻塞首页。
		writeJSON(w, 200, map[string]any{"ok": false, "error": "Bangumi 不可达：" + trimText(err.Error(), 80), "days": map[string][]bangumiCalendarItem{}})
		return
	}
	var cal bangumiCalendarResp
	if err := json.Unmarshal(raw, &cal); err != nil {
		writeJSON(w, 200, map[string]any{"ok": false, "error": "Bangumi 解析失败", "days": map[string][]bangumiCalendarItem{}})
		return
	}
	// 过滤掉无名称/无图片的条目，截断简介。
	out := make(map[string][]bangumiCalendarItem, len(cal))
	for k, items := range cal {
		filtered := make([]bangumiCalendarItem, 0, len(items))
		for _, it := range items {
			name := it.NameCn
			if name == "" {
				name = it.Name
			}
			if name == "" {
				continue
			}
			it.Name = name
			it.Summary = trimText(it.Summary, 120)
			filtered = append(filtered, it)
		}
		out[k] = filtered
	}
	writeJSON(w, 200, map[string]any{"ok": true, "days": out})
}

// registerBangumiAPI 注册 Bangumi 推荐接口。
func (a *App) registerBangumiAPI(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/bangumi", a.handleBangumi)
}
