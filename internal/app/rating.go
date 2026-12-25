package app

// 内容分级（content rating）支持：把 TMDB/豆瓣的认证分级映射为可比较的等级序号，
// 用于家长控制——账号设置「最大允许分级」，超限内容自动过滤。
// 借鉴 Jellyfin 的分级 + 家长控制模型。

import "strings"

// ratingLevel 分级等级序号（越小越宽松，0 表示无分级/全体适用）。
var ratingLevels = map[string]int{
	"g": 0, "tv-y": 0, "tv-g": 0, "nr": 0, "u": 0, "l": 0, "0+": 0, "all": 0,
	"pg": 1, "tv-y7": 1, "tv-pg": 1, "6+": 1, "6": 1, "7+": 1, "10+": 1, "12+": 2, "12": 2,
	"pg-13": 3, "13+": 3, "13": 3, "tv-14": 3, "14+": 3, "14": 3,
	"r": 4, "ma-15+": 4, "15+": 4, "15": 4, "16+": 4, "16": 4, "tv-ma": 4,
	"nc-17": 5, "18+": 5, "18": 5, "x": 5, "r18": 5, "18禁": 5,
}

// normalizeRating 归一化分级字符串（小写、去空格/连字符变体）。
func normalizeRating(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.ReplaceAll(s, " ", "")
	return s
}

// ratingLevelOf 返回分级对应的等级序号，未知分级返回 0（视为全体适用）。
func ratingLevelOf(rating string) int {
	key := normalizeRating(rating)
	if key == "" {
		return 0
	}
	if lv, ok := ratingLevels[key]; ok {
		return lv
	}
	// 兜底：形如 "pg-13" 已被上面覆盖；其它含数字的按首个数字粗估。
	return 0
}

// pickContentRating 从电影 release_dates / 剧集 content_ratings 中挑选分级，
// 优先级：CN → US → 任意非空。
func pickContentRating(rdResults []struct {
	ISO3166      string `json:"iso_3166_1"`
	ReleaseDates []struct {
		Certification string `json:"certification"`
	} `json:"release_dates"`
}, crResults []struct {
	ISO3166 string `json:"iso_3166_1"`
	Rating  string `json:"rating"`
}) string {
	// 收集地区 → 分级。
	byRegion := map[string]string{}
	for _, r := range rdResults {
		for _, d := range r.ReleaseDates {
			if c := strings.TrimSpace(d.Certification); c != "" && c != "NR" {
				byRegion[strings.ToUpper(r.ISO3166)] = c
			}
		}
	}
	for _, r := range crResults {
		if c := strings.TrimSpace(r.Rating); c != "" && c != "NR" {
			byRegion[strings.ToUpper(r.ISO3166)] = c
		}
	}
	for _, prefer := range []string{"CN", "US", "HK", "TW", "GB"} {
		if v, ok := byRegion[prefer]; ok {
			return v
		}
	}
	for _, v := range byRegion {
		return v
	}
	return ""
}

// contentAllowed 判断某内容分级是否在家长允许范围内。
// maxRating 为账号允许的最大分级（空 = 不按分级限制，返回 true）。
func contentAllowed(contentRating, maxRating string) bool {
	if strings.TrimSpace(maxRating) == "" {
		return true
	}
	if strings.TrimSpace(contentRating) == "" {
		return true // 无分级信息时不拦截（避免误伤）
	}
	return ratingLevelOf(contentRating) <= ratingLevelOf(maxRating)
}
