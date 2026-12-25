package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"time"
)

// ---------- live preferences ----------

func (a *App) handleLivePreferences(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, 405, "不支持的方法")
		return
	}
	dev := a.scopedDeviceID(r, "")
	if dev == "" {
		writeErr(w, 400, "缺少 deviceId")
		return
	}
	writeJSON(w, 200, map[string]any{
		"favorites": a.db.LiveFavoritesFor(dev),
		"recent":    a.db.LiveHistoryFor(dev),
	})
}

// Decode with a hard body bound even if a complete JSON object precedes excess data.
func (a *App) decodeLiveVisit(w http.ResponseWriter, r *http.Request) (dev, channelID string, ok bool) {
	var body struct {
		DeviceID  string `json:"deviceId"`
		ChannelID string `json:"channelId"`
	}
	const limit = 1 << 16
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	if err := decodeJSONBody(r, &body, limit+1); err != nil {
		writeErr(w, 400, "请求格式错误")
		return
	}
	dev, channelID = a.scopedDeviceIDFromBody(r, body.DeviceID), strings.TrimSpace(body.ChannelID)
	if dev == "" || channelID == "" {
		writeErr(w, 400, "缺少 deviceId 或 channelId")
		return
	}
	found := false
	if a.live != nil {
		a.live.mu.RLock()
		for _, ch := range a.live.channels {
			if ch != nil && ch.ID == channelID {
				found = true
				break
			}
		}
		a.live.mu.RUnlock()
	}
	if !found {
		writeErr(w, 404, "频道不存在")
		return
	}
	return dev, channelID, true
}

func (a *App) flushLivePreferences(w http.ResponseWriter) bool {
	if err := a.db.FlushPersistence(); err != nil {
		writeErr(w, 500, "数据保存失败，请检查存储空间和目录权限")
		return false
	}
	return true
}

func (a *App) handleLiveFavorites(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost:
		dev, channelID, ok := a.decodeLiveVisit(w, r)
		if !ok {
			return
		}
		if err := a.db.AddLiveFavorite(dev, channelID); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		if a.flushLivePreferences(w) {
			writeJSON(w, 200, map[string]any{"ok": true, "added": true})
		}
	case http.MethodDelete:
		dev := a.scopedQueryDeviceID(r)
		channelID := strings.TrimSpace(r.URL.Query().Get("channelId"))
		if dev == "" || channelID == "" {
			writeErr(w, 400, "缺少 deviceId 或 channelId")
			return
		}
		a.db.RemoveLiveFavorite(dev, channelID)
		if a.flushLivePreferences(w) {
			writeJSON(w, 200, map[string]any{"ok": true})
		}
	default:
		writeErr(w, 405, "不支持的方法")
	}
}

func (a *App) handleLiveHistory(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost:
		dev, channelID, ok := a.decodeLiveVisit(w, r)
		if !ok {
			return
		}
		a.db.RecordLiveHistory(dev, channelID)
		if a.flushLivePreferences(w) {
			writeJSON(w, 200, map[string]any{"ok": true})
		}
	case http.MethodDelete:
		dev := a.scopedQueryDeviceID(r)
		if dev == "" {
			writeErr(w, 400, "缺少 deviceId")
			return
		}
		if channelID := strings.TrimSpace(r.URL.Query().Get("channelId")); channelID != "" {
			a.db.RemoveLiveHistory(dev, channelID)
		} else {
			a.db.ClearLiveHistory(dev)
		}
		if a.flushLivePreferences(w) {
			writeJSON(w, 200, map[string]any{"ok": true})
		}
	default:
		writeErr(w, 405, "不支持的方法")
	}
}

// ---------- favorites ----------

func (a *App) handleFavorites(w http.ResponseWriter, r *http.Request) {
	dev := a.scopedDeviceID(r, "")
	switch r.Method {
	case http.MethodGet:
		if dev == "" {
			writeErr(w, 400, "缺少 deviceId")
			return
		}
		favs := a.db.FavoritesFor(dev)
		type item struct {
			Favorite
			Title       string    `json:"title"`
			Year        int       `json:"year,omitempty"`
			Poster      string    `json:"poster,omitempty"`
			Rating      float64   `json:"rating,omitempty"`
			Dynamic     bool      `json:"dynamic,omitempty"`
			SourceCount int       `json:"sourceCount"`
			Missing     bool      `json:"missing,omitempty"`
			Progress    *Progress `json:"progress,omitempty"`
		}
		out := make([]item, 0, len(favs))
		for _, f := range favs {
			it := item{Favorite: f, Missing: true}
			if t := a.db.GetTitle(f.TitleID); t != nil {
				it.Missing = false
				it.Title = t.Title
				it.Year = t.Year
				it.Poster = t.Poster
				it.Rating = t.Rating
				it.Dynamic = t.Dynamic
				for _, s := range a.db.SourcesForTitle(f.TitleID) {
					if s.Enabled && s.InSkill {
						it.SourceCount++
					}
				}
				it.Progress = a.db.GetProgress(dev, f.TitleID)
			}
			out = append(out, it)
		}
		writeJSON(w, 200, map[string]any{"items": out})
	case http.MethodPost:
		var body struct {
			DeviceID string `json:"deviceId"`
			TitleID  string `json:"titleId"`
		}
		if err := decodeJSONBody(r, &body, 1<<16); err != nil {
			writeErr(w, 400, "请求格式错误")
			return
		}
		body.DeviceID = a.scopedDeviceIDFromBody(r, body.DeviceID)
		if body.DeviceID == "" || strings.TrimSpace(body.TitleID) == "" {
			writeErr(w, 400, "缺少 deviceId 或 titleId")
			return
		}
		if a.db.GetTitle(body.TitleID) == nil {
			writeErr(w, 404, "影片不存在")
			return
		}
		added := a.db.AddFavorite(body.DeviceID, body.TitleID)
		writeJSON(w, 200, map[string]any{"ok": true, "added": added})
	case http.MethodDelete:
		titleID := r.PathValue("titleId")
		if titleID == "" {
			titleID = r.URL.Query().Get("titleId")
		}
		if dev == "" || titleID == "" {
			writeErr(w, 400, "缺少 deviceId 或 titleId")
			return
		}
		ok := a.db.RemoveFavorite(dev, titleID)
		writeJSON(w, 200, map[string]any{"ok": ok})
	default:
		writeErr(w, 405, "不支持的方法")
	}
}

func (a *App) isFavorite(dev, titleID string) bool {
	if dev == "" || titleID == "" {
		return false
	}
	for _, f := range a.db.FavoritesFor(dev) {
		if f.TitleID == titleID {
			return true
		}
	}
	return false
}

// ---------- follows ----------

func (a *App) handleFollows(w http.ResponseWriter, r *http.Request) {
	dev := a.scopedDeviceID(r, "")
	switch r.Method {
	case http.MethodGet:
		if dev == "" {
			writeErr(w, 400, "缺少 deviceId")
			return
		}
		list := a.db.FollowsFor(dev)
		type item struct {
			*Follow
			Year        int    `json:"year,omitempty"`
			Poster      string `json:"poster,omitempty"`
			SourceCount int    `json:"sourceCount"`
			CurrentName string `json:"currentEpisodeName,omitempty"`
			CurrentCnt  int    `json:"currentEpisodeCount,omitempty"`
			Missing     bool   `json:"missing,omitempty"`
		}
		out := make([]item, 0, len(list))
		for _, f := range list {
			it := item{Follow: f, Missing: true}
			if t := a.db.GetTitle(f.TitleID); t != nil {
				it.Missing = false
				it.Year = t.Year
				it.Poster = t.Poster
				it.SourceCount, it.CurrentCnt, it.CurrentName = a.titleEpisodeSummary(f.TitleID)
			}
			out = append(out, it)
		}
		writeJSON(w, 200, map[string]any{"items": out})
	case http.MethodPost:
		var body struct {
			DeviceID  string `json:"deviceId"`
			TitleID   string `json:"titleId"`
			Read      bool   `json:"read"`
			AutoCache *bool  `json:"autoCache"`
		}
		if err := decodeJSONBody(r, &body, 1<<16); err != nil {
			writeErr(w, 400, "请求格式错误")
			return
		}
		body.DeviceID = a.scopedDeviceIDFromBody(r, body.DeviceID)
		if body.DeviceID == "" || strings.TrimSpace(body.TitleID) == "" {
			writeErr(w, 400, "缺少 deviceId 或 titleId")
			return
		}
		isAdmin := a.requesterIsAdmin(r)
		if body.AutoCache != nil && *body.AutoCache && !isAdmin {
			writeErr(w, 403, "仅管理员可开启自动缓存")
			return
		}
		if body.Read {
			a.db.UpdateFollowByTitle(body.TitleID, func(f *Follow) {
				if f.DeviceID == body.DeviceID {
					f.Unread = 0
					if body.AutoCache != nil {
						f.AutoCache = *body.AutoCache
					}
				}
			})
			writeJSON(w, 200, map[string]any{"ok": true})
			return
		}
		t := a.db.GetTitle(body.TitleID)
		if t == nil {
			writeErr(w, 404, "影片不存在")
			return
		}
		old := a.db.GetFollow(body.DeviceID, body.TitleID)
		if old != nil && body.AutoCache != nil {
			old.AutoCache = *body.AutoCache
			a.db.SaveFollow(old)
			a.db.SetFollowOptOut(body.DeviceID, body.TitleID, false)
			writeJSON(w, 200, map[string]any{"ok": true, "follow": old})
			return
		}
		_, cnt, epName := a.titleEpisodeSummary(body.TitleID)
		autoCache := isAdmin
		if body.AutoCache != nil {
			autoCache = *body.AutoCache && isAdmin
		}
		f := &Follow{
			TitleID: body.TitleID, DeviceID: body.DeviceID, Title: t.Title,
			CreatedAt: time.Now(), LastEpisodeCount: cnt, LastEpisodeName: epName,
			LastCheckedAt: time.Now(), AutoCache: autoCache,
		}
		if old != nil {
			f.CreatedAt = old.CreatedAt
			f.LastUpdateAt = old.LastUpdateAt
			f.Unread = old.Unread
			f.LastMessage = old.LastMessage
			f.AutoSubscribed = old.AutoSubscribed
			if body.AutoCache == nil {
				f.AutoCache = old.AutoCache && isAdmin
			}
		}
		a.db.SaveFollow(f)
		a.db.SetFollowOptOut(body.DeviceID, body.TitleID, false)
		writeJSON(w, 200, map[string]any{"ok": true, "follow": f})
	case http.MethodDelete:
		titleID := r.PathValue("titleId")
		if titleID == "" {
			titleID = r.URL.Query().Get("titleId")
		}
		if dev == "" || titleID == "" {
			writeErr(w, 400, "缺少 deviceId 或 titleId")
			return
		}
		ok := a.db.DeleteFollow(dev, titleID)
		a.db.SetFollowOptOut(dev, titleID, true)
		writeJSON(w, 200, map[string]any{"ok": ok})
	default:
		writeErr(w, 405, "不支持的方法")
	}
}

// titleEpisodeSummary returns visible source count and the max episode count/name.
func (a *App) titleEpisodeSummary(titleID string) (sourceCount, epCount int, latestName string) {
	for _, s := range a.db.SourcesForTitle(titleID) {
		if !s.Enabled || !s.InSkill {
			continue
		}
		sourceCount++
		n := len(s.Episodes)
		if n == 0 && s.URL != "" {
			n = 1
		}
		if n >= epCount {
			epCount = n
			if len(s.Episodes) > 0 {
				latestName = s.Episodes[len(s.Episodes)-1].Name
			}
		}
	}
	return
}

// ensureWatchFollows auto-subscribes series that already have watch progress.
func (a *App) ensureWatchFollows() int {
	if !a.db.FeatureOn("follows") {
		return 0
	}
	now := time.Now()
	created := 0
	for _, p := range a.db.AllProgress() {
		if p == nil || p.DeviceID == "" || p.TitleID == "" {
			continue
		}
		if a.db.GetFollow(p.DeviceID, p.TitleID) != nil || a.db.FollowOptedOut(p.DeviceID, p.TitleID) {
			continue
		}
		t := a.db.GetTitle(p.TitleID)
		if t == nil {
			continue
		}
		srcCount, epCount, latestName := a.titleEpisodeSummary(p.TitleID)
		if epCount <= 1 {
			continue
		}
		baseCount := p.EpisodeCount
		if baseCount <= 0 || baseCount > epCount {
			baseCount = epCount
		}
		baselineName := ""
		if baseCount == epCount {
			baselineName = latestName
		} else if src := a.db.GetSource(p.SourceID); src != nil && baseCount > 0 && baseCount <= len(src.Episodes) {
			baselineName = src.Episodes[baseCount-1].Name
		}
		f := &Follow{
			TitleID: p.TitleID, DeviceID: p.DeviceID, Title: t.Title, CreatedAt: now,
			LastEpisodeCount: baseCount, LastEpisodeName: baselineName, LastSourceCount: srcCount,
			LastCheckedAt: now, LastMessage: "已从观看记录自动订阅更新",
			AutoCache: true, AutoSubscribed: true,
		}
		a.db.SaveFollow(f)
		created++
	}
	return created
}

const maxAutoCachePerCheck = 8

func autoCacheEpisodeKey(name string, index int) string {
	name = strings.TrimSpace(name)
	if name != "" {
		return name
	}
	return "#" + itoa(index)
}

func (a *App) pickAutoCacheSource(titleID, deviceID string) *Source {
	preferID := ""
	if deviceID != "" {
		if p := a.db.GetProgress(deviceID, titleID); p != nil {
			preferID = p.SourceID
		}
	}
	var best *Source
	bestN, bestPref, bestDirect := 0, false, -1
	for _, src := range a.db.SourcesForTitle(titleID) {
		if src == nil || !src.Enabled || !src.InSkill || len(src.Episodes) == 0 {
			continue
		}
		n := len(src.Episodes)
		direct := 0
		for _, ep := range src.Episodes {
			if strings.TrimSpace(ep.URL) != "" {
				direct++
			}
		}
		isPref := src.ID == preferID
		if n > bestN || (n == bestN && isPref && !bestPref) || (n == bestN && isPref == bestPref && direct > bestDirect) {
			best, bestN, bestPref, bestDirect = src, n, isPref, direct
		}
	}
	return best
}

// autoCacheNewEpisodes downloads newly detected episodes via the existing download queue.
func (a *App) autoCacheNewEpisodes(ctx context.Context, f *Follow, epCount int, latestName string) int {
	if a.dl == nil || a.db == nil || !a.db.FeatureOn("downloads") {
		return 0
	}
	src := a.pickAutoCacheSource(f.TitleID, f.DeviceID)
	if src == nil || len(src.Episodes) == 0 {
		return 0
	}
	eps := src.Episodes
	idxs := make([]int, 0, 4)
	if epCount > f.LastEpisodeCount {
		start := f.LastEpisodeCount
		if start < 0 {
			start = 0
		}
		for i := start; i < epCount && i < len(eps); i++ {
			idxs = append(idxs, i)
		}
	} else if epCount > 0 && epCount-1 < len(eps) && latestName != "" && latestName != f.LastEpisodeName {
		idxs = append(idxs, epCount-1)
	}
	if len(idxs) > maxAutoCachePerCheck {
		idxs = idxs[len(idxs)-maxAutoCachePerCheck:]
	}
	if len(idxs) == 0 {
		return 0
	}
	seen := map[string]bool{}
	for _, d := range a.db.ListDownloads() {
		if d != nil && d.TitleID == f.TitleID {
			seen[autoCacheEpisodeKey(d.EpisodeName, d.EpisodeIndex)] = true
		}
	}
	titleName := f.Title
	if t := a.db.GetTitle(f.TitleID); t != nil && strings.TrimSpace(t.Title) != "" {
		titleName = t.Title
	}
	cached := 0
	for _, idx := range idxs {
		if ctx != nil && ctx.Err() != nil {
			break
		}
		if idx < 0 || idx >= len(eps) {
			continue
		}
		key := autoCacheEpisodeKey(eps[idx].Name, idx)
		if seen[key] {
			continue
		}
		target, kind, headers, epName, err := a.resolveEpisodeTarget(ctx, src, idx)
		if err != nil {
			continue
		}
		target = strings.TrimSpace(target)
		if target == "" || (!strings.HasPrefix(target, "http://") && !strings.HasPrefix(target, "https://") && !strings.HasPrefix(target, "local:")) {
			continue
		}
		tid := src.TitleID
		if tid == "" {
			tid = f.TitleID
		}
		task := &DownloadTask{
			ID: "dl-" + randomHex(4), TitleID: tid, TitleName: titleName, SourceID: src.ID, SourceLabel: src.Label,
			EpisodeIndex: idx, EpisodeName: epName, Kind: kind, URL: target, Headers: headers,
			Status: "queued", CreatedAt: time.Now(), Auto: true,
		}
		if err := a.dl.enqueue(task); err != nil {
			break
		}
		seen[key] = true
		cached++
	}
	return cached
}

// checkFollows pulls fresh data for followed titles and records updates.
func (a *App) checkFollows(ctx context.Context) (updated int, checked int) {
	a.ensureWatchFollows()
	follows := a.db.AllFollows()
	seenTitle := map[string]bool{}
	for _, f := range follows {
		checked++
		ttl := a.db.GetTitle(f.TitleID)
		if ttl == nil {
			continue
		}
		if ttl.Dynamic && !seenTitle[f.TitleID] {
			seenTitle[f.TitleID] = true
			a.refreshDynamicTitleInProcess(ctx, f.TitleID, f.Title)
			ttl = a.db.GetTitle(f.TitleID)
		}
		srcCount, epCount, latestName := a.titleEpisodeSummary(f.TitleID)
		// First run seeds the baseline without notifying.
		if f.LastEpisodeCount == 0 && f.LastEpisodeName == "" && f.LastUpdateAt.IsZero() {
			a.db.UpdateFollowByTitle(f.TitleID, func(x *Follow) {
				x.LastEpisodeCount = epCount
				x.LastEpisodeName = latestName
				x.LastSourceCount = srcCount
				x.LastCheckedAt = time.Now()
				x.LastMessage = "已开始追更监测"
			})
			continue
		}
		isNew := epCount > f.LastEpisodeCount ||
			(epCount == f.LastEpisodeCount && latestName != "" && latestName != f.LastEpisodeName)
		if isNew {
			updated++
			autoCached := 0
			if f.AutoCache {
				autoCached = a.autoCacheNewEpisodes(ctx, f, epCount, latestName)
			}
			lastMsg := "发现更新：" + latestName
			if latestName == "" {
				lastMsg = "发现更新：集数有变化"
			}
			if autoCached > 0 {
				lastMsg += " · 已自动缓存 " + itoa(autoCached) + " 集"
			}
			a.db.UpdateFollowByTitle(f.TitleID, func(x *Follow) {
				x.LastEpisodeCount = epCount
				x.LastEpisodeName = latestName
				x.LastSourceCount = srcCount
				x.LastCheckedAt = time.Now()
				x.LastUpdateAt = time.Now()
				x.Unread++
				x.LastMessage = lastMsg
			})
			msg := "更新至 " + latestName
			if latestName == "" {
				msg = "集数有更新"
			}
			if autoCached > 0 {
				msg += "，已自动缓存 " + itoa(autoCached) + " 集"
			}
			a.notify("追更更新："+f.Title, msg+"（当前 "+latestNameOrCount(latestName, epCount)+"）")
		} else {
			a.db.UpdateFollowByTitle(f.TitleID, func(x *Follow) {
				if epCount > x.LastEpisodeCount {
					x.LastEpisodeCount = epCount
				}
				if latestName != "" {
					x.LastEpisodeName = latestName
				}
				x.LastSourceCount = srcCount
				x.LastCheckedAt = time.Now()
			})
		}
	}
	return
}

func latestNameOrCount(latest string, count int) string {
	if latest != "" {
		return latest
	}
	return "第 " + itoa(count) + " 集"
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}

// refreshDynamicTitleInProcess re-runs the search + open pipeline in-process
// for a dynamic aggregated title, without relying on external HTTP calls.
func (a *App) refreshDynamicTitleInProcess(ctx context.Context, titleID, titleName string) {
	if strings.TrimSpace(titleName) == "" {
		return
	}
	// 1) search
	sreq := httptest.NewRequest(http.MethodGet, "/api/search?q="+url.QueryEscape(titleName), nil).WithContext(ctx)
	srec := httptest.NewRecorder()
	a.handleSearch(srec, sreq)
	if srec.Code != 200 {
		return
	}
	var sres struct {
		Groups []XptxGroup `json:"groups"`
	}
	if json.Unmarshal(srec.Body.Bytes(), &sres) != nil || len(sres.Groups) == 0 {
		return
	}
	want := canonTitle(titleName)
	var pick *XptxGroup
	for i := range sres.Groups {
		if canonTitle(sres.Groups[i].Title) == want {
			pick = &sres.Groups[i]
			break
		}
	}
	if pick == nil {
		return
	}
	cands := make([]xptxOpenCandidate, 0, 8)
	for _, s := range pick.Sources {
		if len(cands) >= 8 {
			break
		}
		c := xptxOpenCandidate{
			SiteKey: s.SiteKey, VodID: s.VodID, Title: s.Title,
			Year: s.Year, Remarks: s.Remarks, Pic: s.Pic, Ext: s.Ext,
		}
		cands = append(cands, c)
	}
	if len(cands) == 0 {
		return
	}
	body, _ := json.Marshal(map[string]any{"title": pick.Title, "year": pick.Year, "typeName": pick.TypeName, "candidates": cands})
	oreq := httptest.NewRequest(http.MethodPost, "/api/search/open", bytes.NewReader(body)).WithContext(ctx)
	orec := httptest.NewRecorder()
	a.handleSearchOpen(orec, oreq)
	if orec.Code != 200 {
		return
	}
	_ = titleID
}

// ---------- skip marks ----------

func (a *App) handleMarks(w http.ResponseWriter, r *http.Request) {
	dev := a.scopedDeviceID(r, "")
	switch r.Method {
	case http.MethodGet:
		titleID := strings.TrimSpace(r.URL.Query().Get("titleId"))
		if dev == "" {
			writeErr(w, 400, "缺少 deviceId")
			return
		}
		if titleID != "" {
			writeJSON(w, 200, map[string]any{"mark": a.db.GetMark(dev, titleID)})
			return
		}
		writeJSON(w, 200, map[string]any{"mark": nil})
	case http.MethodPost:
		var body struct {
			DeviceID string  `json:"deviceId"`
			TitleID  string  `json:"titleId"`
			IntroSec float64 `json:"introSec"`
			OutroSec float64 `json:"outroSec"`
			Clear    bool    `json:"clear"`
		}
		if err := decodeJSONBody(r, &body, 1<<16); err != nil {
			writeErr(w, 400, "请求格式错误")
			return
		}
		body.DeviceID = a.scopedDeviceIDFromBody(r, body.DeviceID)
		if body.DeviceID == "" || strings.TrimSpace(body.TitleID) == "" {
			writeErr(w, 400, "缺少 deviceId 或 titleId")
			return
		}
		if body.Clear {
			a.db.DeleteMark(body.DeviceID, body.TitleID)
			writeJSON(w, 200, map[string]any{"ok": true})
			return
		}
		if body.IntroSec < 0 {
			body.IntroSec = 0
		}
		if body.OutroSec < 0 {
			body.OutroSec = 0
		}
		if body.IntroSec > 3600 {
			body.IntroSec = 3600
		}
		if body.OutroSec > 3600 {
			body.OutroSec = 3600
		}
		m := SkipMark{DeviceID: body.DeviceID, TitleID: body.TitleID, IntroSec: round1(body.IntroSec), OutroSec: round1(body.OutroSec)}
		a.db.SaveMark(m)
		saved := a.db.GetMark(body.DeviceID, body.TitleID)
		writeJSON(w, 200, map[string]any{"ok": true, "mark": saved})
	default:
		writeErr(w, 405, "不支持的方法")
	}
}

func round1(v float64) float64 {
	return float64(int(v*10+0.5)) / 10
}
