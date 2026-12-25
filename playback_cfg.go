package main

import (
	"fmt"
	"net/http"
	"regexp"
	"strings"
)

func (c PlaybackConfig) adBlockOn() bool {
	return c.AdBlock == nil || *c.AdBlock
}

func (c PlaybackConfig) segmentCacheMB() int {
	if c.SegmentCacheOff {
		return 0
	}
	if c.SegmentCacheMB <= 0 {
		return 128
	}
	if c.SegmentCacheMB > 8192 {
		return 8192
	}
	return c.SegmentCacheMB
}

func (c PlaybackConfig) autoSkipIntroOn() bool {
	return c.AutoSkipIntro == nil || *c.AutoSkipIntro
}

func (a *App) playbackView() map[string]any {
	c := a.db.GetPlayback()
	return map[string]any{
		"adBlock":          c.adBlockOn(),
		"adBlockStrict":    c.AdBlockStrict,
		"adBlockGroups":    c.AdBlockGroups,
		"adBlockMinKeep":   c.AdBlockMinKeep,
		"adBlockRules":     c.AdBlockRules,
		"adBlockWhitelist": c.AdBlockWhitelist,
		"segmentCacheMB":   c.segmentCacheMB(),
		"autoSkipIntro":    c.autoSkipIntroOn(),
		"danmakuApi":       c.DanmakuAPI,
		"updatedAt":        c.UpdatedAt,
	}
}

func (a *App) handlePlaybackConfig(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		writeJSON(w, 200, a.playbackView())
		return
	}
	var body struct {
		AdBlock          *bool     `json:"adBlock"`
		AdBlockStrict    *bool     `json:"adBlockStrict"`
		AdBlockGroups    *int      `json:"adBlockGroups"`
		AdBlockMinKeep   *float64  `json:"adBlockMinKeep"`
		AdBlockRules     *[]string `json:"adBlockRules"`
		AdBlockWhitelist *[]string `json:"adBlockWhitelist"`
		SegmentCacheMB   *int      `json:"segmentCacheMB"`
		AutoSkipIntro    *bool     `json:"autoSkipIntro"`
		DanmakuAPI       *string   `json:"danmakuApi"`
	}
	if err := decodeJSONBody(r, &body, 1<<20); err != nil {
		writeErr(w, 400, "请求格式错误")
		return
	}
	if body.AdBlockRules != nil {
		for _, rule := range *body.AdBlockRules {
			rule = strings.TrimSpace(rule)
			if rule == "" {
				continue
			}
			if _, err := regexp.Compile("(?i)" + rule); err != nil {
				writeErr(w, 400, fmt.Sprintf("广告过滤规则不是合法正则：%s", rule))
				return
			}
		}
	}
	a.db.UpdatePlayback(func(c *PlaybackConfig) {
		if body.AdBlock != nil {
			v := *body.AdBlock
			c.AdBlock = &v
		}
		if body.AdBlockStrict != nil {
			c.AdBlockStrict = *body.AdBlockStrict
		}
		if body.AdBlockGroups != nil {
			v := *body.AdBlockGroups
			if v < 2 {
				v = 2
			}
			if v > 20 {
				v = 20
			}
			c.AdBlockGroups = v
		}
		if body.AdBlockMinKeep != nil {
			v := *body.AdBlockMinKeep
			if v < 0.5 {
				v = 0.5
			}
			if v > 1 {
				v = 1
			}
			c.AdBlockMinKeep = v
		}
		if body.AdBlockRules != nil {
			c.AdBlockRules = nil
			for _, rule := range *body.AdBlockRules {
				if rule = strings.TrimSpace(rule); rule != "" {
					c.AdBlockRules = append(c.AdBlockRules, rule)
				}
			}
		}
		if body.AdBlockWhitelist != nil {
			c.AdBlockWhitelist = nil
			for _, host := range *body.AdBlockWhitelist {
				if host = strings.TrimSpace(host); host != "" {
					c.AdBlockWhitelist = append(c.AdBlockWhitelist, host)
				}
			}
		}
		if body.SegmentCacheMB != nil {
			v := *body.SegmentCacheMB
			if v < 0 {
				v = 0
			}
			if v > 8192 {
				v = 8192
			}
			c.SegmentCacheMB = v
			c.SegmentCacheOff = v == 0
		}
		if body.AutoSkipIntro != nil {
			v := *body.AutoSkipIntro
			c.AutoSkipIntro = &v
		}
		if body.DanmakuAPI != nil {
			c.DanmakuAPI = strings.TrimSpace(*body.DanmakuAPI)
		}
	})
	writeJSON(w, 200, a.playbackView())
}
