package main

import (
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"
)

// FeatureDef describes one user-facing module switch shown on the settings page.
type FeatureDef struct {
	Key     string `json:"key"`
	Group   string `json:"group"`
	Label   string `json:"label"`
	Desc    string `json:"desc"`
	Parent  string `json:"parent,omitempty"`
	Default bool   `json:"default"`
}

var featureDefs = []FeatureDef{
	{Key: "ai", Group: "ai", Label: "AI 功能总开关", Desc: "关闭后隐藏全部 AI 入口并拒绝 AI 请求；模型配置仍保留，重新开启即可恢复。", Default: true},
	{Key: "aiRecommend", Group: "ai", Parent: "ai", Label: "AI 相似推荐", Desc: "详情页「AI 推荐」：按题材、标签与简介推荐相似影片，并给出推荐理由。", Default: true},
	{Key: "aiInsight", Group: "ai", Parent: "ai", Label: "AI 影片看点", Desc: "详情页「AI 看点」：根据简介与元数据生成不剧透的看点介绍。", Default: true},
	{Key: "aiExplain", Group: "ai", Parent: "ai", Label: "AI 选源建议", Desc: "测速对比后由 AI 给出推荐播放源与理由。", Default: true},

	{Key: "live", Group: "content", Label: "直播频道", Desc: "直播 IPTV 频道列表、节目单与回看。", Default: true},
	{Key: "drama", Group: "content", Label: "短剧", Desc: "短剧浏览、分类、搜索、选集与在线播放。", Default: true},
	{Key: "vip", Group: "content", Label: "VIP 解析与导航", Desc: "站点导航与第三方 VIP 解析线路（集成 VipVideo 内置列表），支持自定义线路与解析播放。", Default: true},
	{Key: "quark", Group: "content", Label: "夸克网盘", Desc: "夸克扫码/Cookie 登录、PanSou 资源搜索、转存与在线播放。", Default: true},
	{Key: "favorites", Group: "content", Label: "收藏", Desc: "详情页收藏按钮与「收藏」页。", Default: true},
	{Key: "follows", Group: "content", Label: "追更", Desc: "追更列表、更新检查、未读角标与 Webhook 推送。", Default: true},
	{Key: "downloads", Group: "content", Label: "视频缓存与离线下载", Desc: "多集缓存、直链与 HLS 离线下载、进度管理、分片缓存清理。", Default: true},
	{Key: "subtitles", Group: "content", Label: "外挂字幕", Desc: "上传或外链字幕，并在播放器中挂载。", Default: true},
	{Key: "danmaku", Group: "content", Label: "弹幕", Desc: "弹幕缓存、拉取、发送与播放器弹幕层。", Default: true},
	{Key: "cast", Group: "content", Label: "DLNA 投屏", Desc: "发现局域网 DLNA 设备并投屏播放。", Default: true},
	{Key: "tv", Group: "content", Label: "TV 模式与遥控", Desc: "电视端配对码、长轮询遥控与手机遥控面板。", Default: true},
	{Key: "meta", Group: "content", Label: "TMDB 元数据刮削", Desc: "自动或手动刮削简介、海报、评分、类型与地区。", Default: true},
	{Key: "adblock", Group: "content", Label: "HLS 广告净化", Desc: "过滤 HLS 播放列表中的广告分片（仍受「广告净化」里的详细配置约束）。", Default: true},
	{Key: "searchStream", Group: "content", Label: "渐进式搜索", Desc: "按源站流式返回搜索结果（SSE）；关闭后改为一次性搜索。", Default: true},
	{Key: "sharpen", Group: "content", Label: "画质增强（锐化）", Desc: "用 WebGL 对低画质画面做实时锐化增强（FSR 思路），不挑显卡；需支持 WebGL 的浏览器。", Default: false},
	{Key: "thumbnails", Group: "content", Label: "进度条缩略图", Desc: "拖动进度条时预览时间点画面缩略图（需浏览器支持）。", Default: false},
}

var featureIndex = func() map[string]FeatureDef {
	m := make(map[string]FeatureDef, len(featureDefs))
	for _, d := range featureDefs {
		m[d.Key] = d
	}
	return m
}()

func featureValueRaw(stored map[string]bool, key string) bool {
	def, ok := featureIndex[key]
	if !ok {
		return true
	}
	if stored != nil {
		if v, ok := stored[key]; ok {
			return v
		}
	}
	return def.Default
}

// featureValueOn resolves a key against stored overrides, taking the parent switch into account.
func featureValueOn(stored map[string]bool, key string) bool {
	def, ok := featureIndex[key]
	if !ok {
		return true
	}
	if def.Parent != "" && !featureValueRaw(stored, def.Parent) {
		return false
	}
	return featureValueRaw(stored, key)
}

func mergeFeatureValues(stored map[string]bool) map[string]bool {
	out := make(map[string]bool, len(featureDefs))
	for _, d := range featureDefs {
		out[d.Key] = d.Default
		if stored != nil {
			if v, ok := stored[d.Key]; ok {
				out[d.Key] = v
			}
		}
	}
	return out
}

// ---------- DB accessors ----------

// GetFeatures returns every switch with defaults applied (stored overrides win).
func (db *DB) GetFeatures() map[string]bool {
	db.mu.RLock()
	defer db.mu.RUnlock()
	return mergeFeatureValues(db.data.Settings.Features)
}

// FeatureOn reports whether a feature is currently enabled (parent switches included).
func (db *DB) FeatureOn(key string) bool {
	db.mu.RLock()
	defer db.mu.RUnlock()
	return featureValueOn(db.data.Settings.Features, key)
}

// UpdateFeatures persists a patch of switches and returns the merged result.
func (db *DB) UpdateFeatures(patch map[string]bool) (map[string]bool, error) {
	db.mu.Lock()
	defer db.mu.Unlock()
	for k := range patch {
		if _, ok := featureIndex[k]; !ok {
			return nil, fmt.Errorf("未知功能开关：%s", k)
		}
	}
	if db.data.Settings.Features == nil {
		db.data.Settings.Features = map[string]bool{}
	}
	for k, v := range patch {
		db.data.Settings.Features[k] = v
	}
	db.saveCoreLocked()
	return mergeFeatureValues(db.data.Settings.Features), nil
}

// ---------- HTTP ----------

func (a *App) featuresView() map[string]any {
	return map[string]any{
		"features":   a.db.GetFeatures(),
		"defs":       featureDefs,
		"groups":     []map[string]string{{"id": "ai", "label": "AI 功能"}, {"id": "content", "label": "内容与播放"}},
		"serverTime": time.Now().Format(time.RFC3339),
	}
}

func (a *App) handleFeatures(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		writeJSON(w, 200, a.featuresView())
		return
	}
	var body struct {
		Key      string          `json:"key"`
		Value    *bool           `json:"value"`
		Features map[string]bool `json:"features"`
	}
	if err := readJSON(r, &body, 1<<20); err != nil {
		writeErr(w, 400, "请求格式错误")
		return
	}
	patch := map[string]bool{}
	if body.Key != "" {
		if body.Value == nil {
			writeErr(w, 400, "缺少开关值")
			return
		}
		patch[body.Key] = *body.Value
	} else {
		for k, v := range body.Features {
			patch[k] = v
		}
	}
	if len(patch) == 0 {
		writeErr(w, 400, "没有需要更新的开关")
		return
	}
	merged, err := a.db.UpdateFeatures(patch)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	parts := make([]string, 0, len(patch))
	for k, v := range patch {
		parts = append(parts, fmt.Sprintf("%s=%v", k, v))
	}
	log.Printf("features updated: %s", strings.Join(parts, ","))
	writeJSON(w, 200, map[string]any{
		"ok":         true,
		"features":   merged,
		"defs":       featureDefs,
		"groups":     []map[string]string{{"id": "ai", "label": "AI 功能"}, {"id": "content", "label": "内容与播放"}},
		"serverTime": time.Now().Format(time.RFC3339),
	})
}

type featureRule struct {
	prefix string
	keys   []string
}

var featureRules = []featureRule{
	{"/api/live/", []string{"live"}},
	{"/api/drama", []string{"drama"}},
	{"/api/vip", []string{"vip"}},
	{"/api/quark", []string{"quark"}},
	{"/api/favorites", []string{"favorites"}},
	{"/api/follows", []string{"follows"}},
	{"/api/downloads", []string{"downloads"}},
	{"/api/cache", []string{"downloads"}},
	{"/api/subtitles", []string{"subtitles"}},
	{"/api/danmaku", []string{"danmaku"}},
	{"/api/cast/", []string{"cast"}},
	{"/api/tv/", []string{"tv"}},
	{"/api/meta/enrich", []string{"meta"}},
	{"/api/search/stream", []string{"searchStream"}},
	{"/api/ai/recommend", []string{"ai", "aiRecommend"}},
	{"/api/ai/insight", []string{"ai", "aiInsight"}},
	{"/api/health/sites", []string{"searchStream"}},
	{"/api/speedtest", []string{"searchStream"}},
	{"/api/stats/playback", []string{"favorites"}},
	{"/api/thumbnails", []string{"thumbnails"}},
}

// featureMiddleware rejects requests to modules that have been switched off.
// Config endpoints (/api/*/config, /api/tv/devices included only when enabled) stay reachable
// where noted; /api/features itself is never gated.
func (a *App) featureMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodOptions {
			next.ServeHTTP(w, r)
			return
		}
		p := r.URL.Path
		for _, rule := range featureRules {
			if p != rule.prefix && !strings.HasPrefix(p, rule.prefix) {
				continue
			}
			for _, key := range rule.keys {
				if !a.db.FeatureOn(key) {
					label := featureIndex[key].Label
					if label == "" {
						label = key
					}
					writeJSON(w, http.StatusForbidden, map[string]any{
						"error":           "功能已关闭：" + label,
						"featureDisabled": key,
					})
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}
