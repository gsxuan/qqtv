package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

const tmdbBase = "https://api.themoviedb.org/3"
const tmdbImageBase = "https://image.tmdb.org/t/p/"

func (a *App) tmdbGet(ctx context.Context, path string, params url.Values, out any) error {
	cfg := a.db.GetMetaConfig()
	key := strings.TrimSpace(cfg.TMDBKey)
	if key == "" {
		return fmt.Errorf("未配置 TMDB API Key")
	}
	q := url.Values{}
	for k, v := range params {
		q[k] = v
	}
	q.Set("api_key", key)
	if _, ok := q["language"]; !ok {
		lang := strings.TrimSpace(cfg.Language)
		if lang == "" {
			lang = "zh-CN"
		}
		q.Set("language", lang)
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, tmdbBase+path+"?"+q.Encode(), nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := a.gw.client.Do(req)
	if err != nil {
		return fmt.Errorf("TMDB 请求失败: %v", trimText(err.Error(), 100))
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("TMDB 返回 HTTP %d", resp.StatusCode)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func tmdbNorm(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || (r >= 0x4e00 && r <= 0x9fff) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

type tmdbSearchResp struct {
	Results []struct {
		ID            int     `json:"id"`
		MediaType     string  `json:"media_type"`
		Title         string  `json:"title"`
		Name          string  `json:"name"`
		OriginalTitle string  `json:"original_title"`
		OriginalName  string  `json:"original_name"`
		ReleaseDate   string  `json:"release_date"`
		FirstAirDate  string  `json:"first_air_date"`
		PosterPath    string  `json:"poster_path"`
		Overview      string  `json:"overview"`
		VoteAverage   float64 `json:"vote_average"`
		VoteCount     int     `json:"vote_count"`
		Popularity    float64 `json:"popularity"`
	} `json:"results"`
}

// enrichTitle fetches TMDB metadata for a title (cached in DB).
func (a *App) enrichTitle(ctx context.Context, titleID string, force bool) (*MetaInfo, bool, error) {
	cfg := a.db.GetMetaConfig()
	if strings.TrimSpace(cfg.TMDBKey) == "" {
		return nil, false, fmt.Errorf("未配置 TMDB API Key")
	}
	t := a.db.GetTitle(titleID)
	if t == nil {
		return nil, false, fmt.Errorf("影片不存在")
	}
	existing := a.db.GetMetaInfo(titleID)
	if !force && existing != nil {
		if existing.TMDBID > 0 && time.Since(existing.UpdatedAt) < 30*24*time.Hour {
			return existing, false, nil
		}
		if existing.TMDBID == 0 && !existing.MissAt.IsZero() && time.Since(existing.MissAt) < 24*time.Hour {
			return nil, false, nil
		}
	}
	query := t.Title
	params := url.Values{}
	params.Set("query", query)
	params.Set("include_adult", "false")
	if t.Year > 0 {
		params.Set("year", strconv.Itoa(t.Year))
	}
	var sr tmdbSearchResp
	if err := a.tmdbGet(ctx, "/search/multi", params, &sr); err != nil {
		return nil, false, err
	}
	if len(sr.Results) == 0 && t.Year > 0 {
		// Retry without year restriction.
		p2 := url.Values{}
		p2.Set("query", query)
		p2.Set("include_adult", "false")
		if err := a.tmdbGet(ctx, "/search/multi", p2, &sr); err != nil {
			return nil, false, err
		}
	}
	want := tmdbNorm(query)
	type cand struct {
		idx   int
		score int
	}
	var cands []cand
	for i, r := range sr.Results {
		if r.MediaType != "movie" && r.MediaType != "tv" {
			continue
		}
		name := r.Title
		if name == "" {
			name = r.Name
		}
		orig := r.OriginalTitle
		if orig == "" {
			orig = r.OriginalName
		}
		score := 0
		if tmdbNorm(name) == want {
			score += 100
		} else if strings.Contains(tmdbNorm(name), want) || strings.Contains(want, tmdbNorm(name)) {
			score += 50
		}
		if orig != "" && tmdbNorm(orig) == want {
			score += 80
		}
		date := r.ReleaseDate
		if date == "" {
			date = r.FirstAirDate
		}
		if t.Year > 0 && len(date) >= 4 && date[:4] == strconv.Itoa(t.Year) {
			score += 20
		}
		if r.Popularity > 5 {
			score += 2
		}
		if score > 0 {
			cands = append(cands, cand{idx: i, score: score})
		}
	}
	if len(cands) == 0 {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		a.db.SaveMetaInfo(titleID, &MetaInfo{MissAt: time.Now(), UpdatedAt: time.Now(), Source: "tmdb"})
		return nil, true, nil
	}
	sort.SliceStable(cands, func(i, j int) bool { return cands[i].score > cands[j].score })
	pick := sr.Results[cands[0].idx]
	mediaType := pick.MediaType
	info := &MetaInfo{TMDBID: pick.ID, MediaType: mediaType, Source: "tmdb", UpdatedAt: time.Now()}

	var detail struct {
		PosterPath    string   `json:"poster_path"`
		BackdropPath  string   `json:"backdrop_path"`
		Overview      string   `json:"overview"`
		VoteAverage   float64  `json:"vote_average"`
		VoteCount     int      `json:"vote_count"`
		ReleaseDate   string   `json:"release_date"`
		FirstAirDate  string   `json:"first_air_date"`
		OriginalTitle string   `json:"original_title"`
		OriginalName  string   `json:"original_name"`
		OriginCountry []string `json:"origin_country"`
		Genres        []struct {
			Name string `json:"name"`
		} `json:"genres"`
		ProductionCountries []struct {
			ISO string `json:"iso_3166_1"`
		} `json:"production_countries"`
		AlternativeTitles struct {
			Titles []struct {
				Title string `json:"title"`
			} `json:"titles"`
			Results []struct {
				Title string `json:"title"`
			} `json:"results"`
		} `json:"alternative_titles"`
		// 电影：release_dates 按地区返回分级；剧集：content_ratings 返回分级。
		ReleaseDates struct {
			Results []struct {
				ISO3166  string `json:"iso_3166_1"`
				ReleaseDates []struct {
					Certification string `json:"certification"`
				} `json:"release_dates"`
			} `json:"results"`
		} `json:"release_dates"`
		ContentRatings struct {
			Results []struct {
				ISO3166 string `json:"iso_3166_1"`
				Rating  string `json:"rating"`
			} `json:"results"`
		} `json:"content_ratings"`
	}
	detailPath := "/movie/" + strconv.Itoa(pick.ID)
	if mediaType == "tv" {
		detailPath = "/tv/" + strconv.Itoa(pick.ID)
	}
	dp := url.Values{}
	dp.Set("append_to_response", "alternative_titles,release_dates,content_ratings")
	if err := a.tmdbGet(ctx, detailPath, dp, &detail); err != nil {
		// Fall back to search result fields.
		detail.Overview = pick.Overview
		detail.VoteAverage = pick.VoteAverage
		detail.VoteCount = pick.VoteCount
		detail.PosterPath = pick.PosterPath
		detail.ReleaseDate = pick.ReleaseDate
		detail.FirstAirDate = pick.FirstAirDate
		detail.OriginalTitle = pick.OriginalTitle
		detail.OriginalName = pick.OriginalName
	}
	if detail.PosterPath != "" {
		info.Poster = tmdbImageBase + "w500" + detail.PosterPath
	}
	if detail.BackdropPath != "" {
		info.Backdrop = tmdbImageBase + "w780" + detail.BackdropPath
	}
	info.Overview = detail.Overview
	if info.Overview == "" {
		info.Overview = pick.Overview
	}
	info.Rating = detail.VoteAverage
	if info.Rating == 0 {
		info.Rating = pick.VoteAverage
	}
	info.Votes = detail.VoteCount
	if info.Votes == 0 {
		info.Votes = pick.VoteCount
	}
	info.ReleaseDate = detail.ReleaseDate
	if info.ReleaseDate == "" {
		info.ReleaseDate = detail.FirstAirDate
	}
	if info.ReleaseDate == "" {
		info.ReleaseDate = pick.ReleaseDate
		if info.ReleaseDate == "" {
			info.ReleaseDate = pick.FirstAirDate
		}
	}
	info.OriginalTitle = detail.OriginalTitle
	if mediaType == "tv" {
		info.OriginalTitle = detail.OriginalName
	}
	if info.OriginalTitle == "" {
		info.OriginalTitle = pick.OriginalTitle
		if info.OriginalTitle == "" {
			info.OriginalTitle = pick.OriginalName
		}
	}
	for _, g := range detail.Genres {
		if g.Name != "" {
			info.Genres = append(info.Genres, g.Name)
		}
	}
	seenRegion := map[string]bool{}
	addRegion := func(r string) {
		r = strings.ToUpper(strings.TrimSpace(r))
		if r != "" && !seenRegion[r] {
			seenRegion[r] = true
			info.Regions = append(info.Regions, r)
		}
	}
	for _, c := range detail.OriginCountry {
		addRegion(c)
	}
	if len(info.Regions) == 0 {
		for _, c := range detail.ProductionCountries {
			addRegion(c.ISO)
		}
	}
	seenAlias := map[string]bool{}
	tmdbNorm(titleID) // no-op to keep imports tidy
	addAlias := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" || strings.EqualFold(s, t.Title) || seenAlias[strings.ToLower(s)] {
			return
		}
		seenAlias[strings.ToLower(s)] = true
		if len(info.Aliases) < 10 {
			info.Aliases = append(info.Aliases, s)
		}
	}
	for _, a1 := range detail.AlternativeTitles.Titles {
		addAlias(a1.Title)
	}
	for _, a1 := range detail.AlternativeTitles.Results {
		addAlias(a1.Title)
	}
	if info.OriginalTitle != "" {
		addAlias(info.OriginalTitle)
	}
	// 内容分级：电影取 release_dates，剧集取 content_ratings，优先中国（CN）再美国（US）再任意。
	info.ContentRating = pickContentRating(detail.ReleaseDates.Results, detail.ContentRatings.Results)
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	a.db.SaveMetaInfo(titleID, info)
	return info, false, nil
}

func (a *App) handleMetaConfig(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		cfg := a.db.GetMetaConfig()
		hasKey := strings.TrimSpace(cfg.TMDBKey) != ""
		hint := ""
		if hasKey && len(cfg.TMDBKey) > 4 {
			hint = "••••" + cfg.TMDBKey[len(cfg.TMDBKey)-4:]
		}
		auto := cfg.AutoEnrich == nil || *cfg.AutoEnrich
		writeJSON(w, 200, map[string]any{
			"hasKey": hasKey, "keyHint": hint, "language": cfg.Language, "autoEnrich": auto,
			"updatedAt": cfg.UpdatedAt,
		})
		return
	}
	var body struct {
		TMDBKey    string `json:"tmdbKey"`
		Language   string `json:"language"`
		AutoEnrich *bool  `json:"autoEnrich"`
		ClearKey   bool   `json:"clearKey"`
	}
	if err := decodeJSONBody(r, &body, 1<<16); err != nil {
		writeErr(w, 400, "请求格式错误")
		return
	}
	cfg := a.db.UpdateMetaConfig(func(c *MetaConfig) {
		if body.ClearKey {
			c.TMDBKey = ""
		} else if k := strings.TrimSpace(body.TMDBKey); k != "" {
			c.TMDBKey = k
		}
		if lang := strings.TrimSpace(body.Language); lang != "" {
			c.Language = lang
		}
		if body.AutoEnrich != nil {
			v := *body.AutoEnrich
			c.AutoEnrich = &v
		}
	})
	hasKey := strings.TrimSpace(cfg.TMDBKey) != ""
	hint := ""
	if hasKey && len(cfg.TMDBKey) > 4 {
		hint = "••••" + cfg.TMDBKey[len(cfg.TMDBKey)-4:]
	}
	auto := cfg.AutoEnrich == nil || *cfg.AutoEnrich
	writeJSON(w, 200, map[string]any{"ok": true, "hasKey": hasKey, "keyHint": hint, "language": cfg.Language, "autoEnrich": auto, "updatedAt": cfg.UpdatedAt})
}

func (a *App) handleMetaEnrich(w http.ResponseWriter, r *http.Request) {
	var body struct {
		TitleID string `json:"titleId"`
		Force   bool   `json:"force"`
	}
	if err := decodeJSONBody(r, &body, 1<<16); err != nil {
		writeErr(w, 400, "请求格式错误")
		return
	}
	if strings.TrimSpace(body.TitleID) == "" {
		writeErr(w, 400, "缺少 titleId")
		return
	}
	meta, _, err := a.enrichTitle(r.Context(), body.TitleID, body.Force)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "meta": meta, "found": meta != nil})
}

// ---------- fuzzy title matching ----------

// editDistanceAtMost1 reports whether a and b differ by at most one edit.
func editDistanceAtMost1(a, b string) bool {
	ar, br := []rune(a), []rune(b)
	la, lb := len(ar), len(br)
	if la > lb {
		ar, br = br, ar
		la, lb = lb, la
	}
	if lb-la > 1 {
		return false
	}
	i, j, diff := 0, 0, 0
	for i < la && j < lb {
		if ar[i] == br[j] {
			i++
			j++
			continue
		}
		diff++
		if diff > 1 {
			return false
		}
		if la == lb {
			i++
			j++
		} else {
			j++
		}
	}
	if j < lb {
		diff++
	}
	return diff <= 1
}

// fuzzyTitleMatch checks a query against title title/aliases/original title/
// metadata aliases with normalization, pinyin/initial matching, containment
// and one-edit tolerance.
func fuzzyTitleMatch(t *Title, meta *MetaInfo, query string) bool {
	if canonTitle(query) == "" {
		return true
	}
	score, _ := fuzzyTitleScore(t, meta, query)
	return score > 0
}

func wordWindows(r []rune, minLen, maxLen int) [][]rune {
	var out [][]rune
	if minLen < 1 {
		minLen = 1
	}
	for n := minLen; n <= maxLen; n++ {
		if n > len(r) {
			break
		}
		for i := 0; i+n <= len(r); i++ {
			out = append(out, r[i:i+n])
		}
	}
	return out
}
