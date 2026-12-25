package app

// NFO 元数据回写：把刮削到的元数据写成 Kodi / Jellyfin 兼容的 NFO（XML），
// 使 NAS 上本地媒体（local: 源）能被外部媒体库直接识别。借鉴 myBox 的 NFO 回写能力。

import (
	"encoding/xml"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// nfoMovie 与 nfoEpisode 是 Kodi/Jellyfin 兼容的 NFO 结构（电影/剧集）。
type nfoMovie struct {
	XMLName      xml.Name `xml:"movie"`
	Title        string   `xml:"title"`
	OriginalTitle string  `xml:"originaltitle,omitempty"`
	Plot         string   `xml:"plot,omitempty"`
	Rating       float64  `xml:"rating,omitempty"`
	Votes        int      `xml:"votes,omitempty"`
	Year         string   `xml:"year,omitempty"`
	Premiered    string   `xml:"premiered,omitempty"`
	Genre        []string `xml:"genre,omitempty"`
	Country      []string `xml:"country,omitempty"`
	TMDBID       int      `xml:"tmdbid,omitempty"`
	Poster       string   `xml:"-"`
}

type nfoEpisode struct {
	XMLName  xml.Name `xml:"episodedetails"`
	Title    string   `xml:"title"`
	Plot     string   `xml:"plot,omitempty"`
	Rating   float64  `xml:"rating,omitempty"`
	Season   int      `xml:"season,omitempty"`
	Episode  int      `xml:"episode,omitempty"`
}

// buildMovieNFO 根据标题与元数据生成电影 NFO。
func buildMovieNFO(t *Title, m *MetaInfo) []byte {
	n := nfoMovie{
		Title: t.Title, OriginalTitle: t.OriginalTitle,
		Plot: t.Description, Rating: t.Rating, Year: yearStr(t.Year),
		Genre: append([]string(nil), t.Genres...), Country: append([]string(nil), t.Regions...),
	}
	if m != nil {
		if m.Overview != "" {
			n.Plot = m.Overview
		}
		if m.Rating > 0 {
			n.Rating = m.Rating
		}
		if m.Votes > 0 {
			n.Votes = m.Votes
		}
		if m.ReleaseDate != "" {
			n.Premiered = m.ReleaseDate
		}
		if m.OriginalTitle != "" {
			n.OriginalTitle = m.OriginalTitle
		}
		if len(m.Genres) > 0 {
			n.Genre = append([]string(nil), m.Genres...)
		}
		if len(m.Regions) > 0 {
			n.Country = append([]string(nil), m.Regions...)
		}
		if m.TMDBID > 0 {
			n.TMDBID = m.TMDBID
		}
	}
	out, _ := xml.MarshalIndent(n, "", "  ")
	return append([]byte(xml.Header), out...)
}

// itoa 把 int 转字符串，0 或负数返回空。
func yearStr(n int) string {
	if n <= 0 {
		return ""
	}
	return strconv.Itoa(n)
}

// writeTitleNFO 为某标题的本地媒体文件生成 NFO（同名 .nfo 写在媒体文件旁）。
func (a *App) writeTitleNFO(titleID string) (written []string, err error) {
	t := a.db.GetTitle(titleID)
	if t == nil {
		return nil, os.ErrNotExist
	}
	m := a.db.GetMetaInfo(titleID)
	for _, s := range a.db.SourcesForTitle(titleID) {
		if s.Kind != "local" || !strings.HasPrefix(s.URL, "local:") {
			continue
		}
		p, ok := mediaPath(a.mediaDir, s.URL)
		if !ok {
			continue
		}
		// 仅当媒体文件存在时才写 NFO（避免为已删文件生成孤儿 NFO）。
		if _, serr := os.Stat(p); serr != nil {
			continue
		}
		nfoPath := strings.TrimSuffix(p, filepath.Ext(p)) + ".nfo"
		if ferr := os.WriteFile(nfoPath, buildMovieNFO(t, m), 0644); ferr != nil {
			return written, ferr
		}
		written = append(written, nfoPath)
	}
	return written, nil
}

// handleNFOExport 手动触发 NFO 回写（POST /api/meta/nfo）。
func (a *App) handleNFOExport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	var body struct {
		TitleID string `json:"titleId"`
		All     bool   `json:"all"`
	}
	if err := decodeJSONBody(r, &body, 1<<16); err != nil {
		writeErr(w, 400, "请求格式错误")
		return
	}
	var written []string
	if body.All {
		for _, t := range a.db.TitlesSorted() {
			ws, err := a.writeTitleNFO(t.ID)
			if err != nil {
				writeErr(w, 500, "NFO 回写失败："+err.Error())
				return
			}
			written = append(written, ws...)
		}
	} else {
		if strings.TrimSpace(body.TitleID) == "" {
			writeErr(w, 400, "缺少 titleId")
			return
		}
		ws, err := a.writeTitleNFO(strings.TrimSpace(body.TitleID))
		if err != nil {
			writeErr(w, 500, "NFO 回写失败："+err.Error())
			return
		}
		written = ws
	}
	writeJSON(w, 200, map[string]any{"ok": true, "written": written, "count": len(written)})
}
