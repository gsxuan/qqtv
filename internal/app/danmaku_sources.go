package app

// 弹幕多源聚合：除用户自配模板接口 / 粘贴内容外，内置「弹弹play 开放平台」
// 作为可选公开弹幕源，按片名 + 集数模糊匹配，聚合返回（按点赞数降序已由
// parseDanmakuBody 处理）。借鉴 DecoTV / 小幕 的弹弹play 接入思路。

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// dandanplay 开放平台基础地址，可用环境变量 QQTV_DANDAN_API 覆盖（自建节点）。
const dandanPlayDefaultAPI = "https://api.dandanplay.net"

type dandanEpisode struct {
	EpisodeID int    `json:"episodeId"`
	AnimeID   int    `json:"animeId"`
	AnimeTitle string `json:"animeTitle"`
	EpisodeTitle string `json:"episodeTitle"`
}

type dandanSearchResp struct {
	Animes []struct {
		AnimeID   int             `json:"animeId"`
		AnimeTitle string         `json:"animeTitle"`
		Episodes  []dandanEpisode `json:"episodes"`
	} `json:"animes"`
}

type dandanCommentResp struct {
	Count    int `json:"count"`
	Comments []struct {
		Cid     int     `json:"cid"`
		Time    float64 `json:"time"`
		Message string  `json:"message"`
		Color   int     `json:"color"`
		Mode    int     `json:"mode"`
		Like    int     `json:"likeCount"`
	} `json:"comments"`
}

// dandanPlayFetch 从弹弹play 拉取指定片名 + 集数的弹幕，返回 DanmakuItem 列表。
func (a *App) dandanPlayFetch(ctx context.Context, title, episode string) ([]DanmakuItem, error) {
	api := strings.TrimSpace(getenv("QQTV_DANDAN_API", dandanPlayDefaultAPI))
	api = strings.TrimRight(api, "/")
	if title == "" {
		return nil, fmt.Errorf("缺少片名")
	}
	// 1) 搜索剧集，得到 episodeId。
	searchURL := api + "/api/v2/search/episodes?anime=" + urlQueryEscape(title)
	raw, err := a.xptxHTTPGet(ctx, searchURL, nil, 12*time.Second, 2<<20)
	if err != nil {
		return nil, fmt.Errorf("弹弹play 搜索失败：%v", err)
	}
	var sr dandanSearchResp
	if err := json.Unmarshal(raw, &sr); err != nil {
		return nil, fmt.Errorf("弹弹play 搜索解析失败：%v", err)
	}
	// 模糊匹配：优先精确集数，其次同名任意集。
	var best *dandanEpisode
	epNum := parseEpisodeNumber(episode)
	for _, anime := range sr.Animes {
		for i := range anime.Episodes {
			ep := &anime.Episodes[i]
			if epNum > 0 && parseEpisodeNumber(ep.EpisodeTitle) == epNum {
				best = ep
				break
			}
		}
		if best != nil {
			break
		}
	}
	if best == nil {
		// 回退：取第一个片名匹配的剧集的最后一集/第一集。
		for _, anime := range sr.Animes {
			if len(anime.Episodes) > 0 {
				best = &anime.Episodes[0]
				break
			}
		}
	}
	if best == nil || best.EpisodeID == 0 {
		return nil, fmt.Errorf("弹弹play 未匹配到剧集")
	}
	// 2) 拉取该集弹幕。
	commentURL := api + "/api/v2/comment/" + strconv.Itoa(best.EpisodeID) + "?withRelated=false"
	raw, err = a.xptxHTTPGet(ctx, commentURL, nil, 12*time.Second, 8<<20)
	if err != nil {
		return nil, fmt.Errorf("弹弹play 弹幕拉取失败：%v", err)
	}
	var cr dandanCommentResp
	if err := json.Unmarshal(raw, &cr); err != nil {
		return nil, fmt.Errorf("弹弹play 弹幕解析失败：%v", err)
	}
	items := make([]DanmakuItem, 0, len(cr.Comments))
	for _, c := range cr.Comments {
		if strings.TrimSpace(c.Message) == "" {
			continue
		}
		color := fmt.Sprintf("#%06x", c.Color&0xffffff)
		items = append(items, DanmakuItem{
			Time: round1(c.Time), Text: trimText(c.Message, 80),
			Mode: c.Mode, Color: color, Like: c.Like,
		})
	}
	if len(items) == 0 {
		return nil, fmt.Errorf("弹弹play 该集暂无弹幕")
	}
	return items, nil
}

// parseEpisodeNumber 从集数字符串中提取数字（如「第3集」「03」「第 3 话」→ 3）。
func parseEpisodeNumber(s string) int {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	var digits strings.Builder
	started := false
	for _, r := range s {
		if r >= '0' && r <= '9' {
			digits.WriteRune(r)
			started = true
		} else if started {
			break
		}
	}
	if digits.Len() == 0 {
		return 0
	}
	n, _ := strconv.Atoi(digits.String())
	return n
}

// getenv 兼容 helper：读取环境变量（空则返回默认值）。
func getenv(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}
