package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

type searchEmit struct {
	done          int
	total         int
	groups        []*XptxGroup
	statuses      []XptxSiteStatus
	resultsTotal  int
	sitesTotal    int
	sitesQueried  int
	sitesOK       int
	sitesFailed   int
	sitesSkipped  int
	adultFiltered int
	tookMs        int64
	final         bool
}

type searchMsg struct {
	kind  string
	idx   int
	site  *XptxSite
	items []XptxSearchItem
	jsRes map[string]*xptxRunnerSearchResult
	err   error
	ms    int
}

func sortGroupSources(g *XptxGroup) {
	sort.SliceStable(g.Sources, func(i, j int) bool {
		a, b := g.Sources[i], g.Sources[j]
		if a.SitePinned != b.SitePinned {
			return a.SitePinned
		}
		if a.SiteWeight != b.SiteWeight {
			return a.SiteWeight > b.SiteWeight
		}
		if a.LineCount != b.LineCount {
			return a.LineCount > b.LineCount
		}
		if a.SiteType != b.SiteType {
			return a.SiteType < b.SiteType
		}
		if a.LatencyMs != b.LatencyMs {
			return a.LatencyMs < b.LatencyMs
		}
		return a.SiteName < b.SiteName
	})
}

// buildGroups produces sorted groups with at most 15 sources each.
// When clone is true the maps' group objects are left untouched (for snapshots).
func buildGroups(groupsMap map[string]*XptxGroup, order []string, clone bool) []*XptxGroup {
	groups := make([]*XptxGroup, 0, len(order))
	for _, key := range order {
		src := groupsMap[key]
		if src == nil {
			continue
		}
		var g *XptxGroup
		if clone {
			cp := *src
			cp.Sources = append([]XptxSearchItem(nil), src.Sources...)
			g = &cp
		} else {
			g = src
		}
		sortGroupSources(g)
		if len(g.Sources) > 15 {
			g.Sources = g.Sources[:15]
		}
		g.SourceCount = len(g.Sources)
		groups = append(groups, g)
	}
	sort.SliceStable(groups, func(i, j int) bool {
		if groups[i].SourceCount != groups[j].SourceCount {
			return groups[i].SourceCount > groups[j].SourceCount
		}
		if groups[i].MaxLineCount != groups[j].MaxLineCount {
			return groups[i].MaxLineCount > groups[j].MaxLineCount
		}
		return groups[i].Title < groups[j].Title
	})
	if len(groups) > 80 {
		groups = groups[:80]
	}
	return groups
}

// runSearch executes the multi-site XPTX aggregation and optionally emits
// throttled progressive snapshots as sites finish.
var errSearchBusy = errors.New("搜索繁忙，请稍后重试")

func (a *App) admitSearch(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case a.xptx.searchSlots <- struct{}{}:
		return nil
	default:
		return errSearchBusy
	}
}

func (a *App) runSearch(workCtx context.Context, q string, emit func(searchEmit)) (map[string]any, error) {
	if err := a.admitSearch(workCtx); err != nil {
		return nil, err
	}
	defer func() { <-a.xptx.searchSlots }()
	return a.runSearchWork(workCtx, q, emit)
}

// The caller holds a search slot before any workers are started.
func (a *App) runSearchWork(workCtx context.Context, q string, emit func(searchEmit)) (map[string]any, error) {
	if err := workCtx.Err(); err != nil {
		return nil, err
	}
	t0 := time.Now()
	metrics.searchTotal.Add(1)
	skillsMap := a.xptxSnapshot()
	skillIDs := make([]string, 0, len(skillsMap))
	for id := range skillsMap {
		skillIDs = append(skillIDs, id)
	}
	sort.Strings(skillIDs)

	var active []*XptxSite
	totalSites := 0
	adultFiltered := 0
	for _, id := range skillIDs {
		sk := skillsMap[id]
		if sk.Disabled {
			continue
		}
		totalSites += len(sk.Sites)
		for _, site := range sk.Sites {
			if !site.Enabled {
				continue
			}
			if site.Adult && !sk.IncludeAdult {
				adultFiltered++
				continue
			}
			if !site.Searchable || !site.Supported {
				continue
			}
			active = append(active, site)
		}
	}
	sort.SliceStable(active, func(i, j int) bool {
		if active[i].Pinned != active[j].Pinned {
			return active[i].Pinned
		}
		if active[i].Weight != active[j].Weight {
			return active[i].Weight > active[j].Weight
		}
		return false
	})
	if len(active) == 0 {
		return nil, fmt.Errorf("还没有可用的搜片源：请到设置页添加并启用 XPTX 资源（或开启「允许成人源」）")
	}
	var cmsSites, jsSites []*XptxSite
	budget := map[string]int{}
	sitesSkipped := 0
	for _, s := range active {
		sec, skip := a.siteSearchTimeout(s)
		if skip {
			sitesSkipped++
			continue
		}
		budget[s.Key] = sec
		if s.Type == 1 {
			cmsSites = append(cmsSites, s)
		} else if s.Type == 3 {
			jsSites = append(jsSites, s)
		}
	}
	if len(cmsSites) == 0 && len(jsSites) == 0 {
		return nil, fmt.Errorf("所有源站近期连续失败，已暂时跳过；请稍后重试或在源站管理解封")
	}
	total := len(cmsSites) + len(jsSites)

	statuses := make([]XptxSiteStatus, 0, total)
	groupsMap := map[string]*XptxGroup{}
	order := []string{}
	resultTotal := 0
	addItems := func(site *XptxSite, items []XptxSearchItem) {
		for _, it := range items {
			it.SitePinned = site.Pinned
			it.SiteWeight = site.Weight
			resultTotal++
			key := searchItemIdentityKey(it)
			g := groupsMap[key]
			if g == nil {
				g = &XptxGroup{Key: key, Title: strings.TrimSpace(it.Title), Year: it.Year, TypeName: it.TypeName, Pic: it.Pic}
				groupsMap[key] = g
				order = append(order, key)
			}
			if g.Year == "" && it.Year != "" {
				g.Year = it.Year
			}
			if g.TypeName == "" && it.TypeName != "" {
				g.TypeName = it.TypeName
			}
			if g.Pic == "" && it.Pic != "" {
				g.Pic = it.Pic
			}
			g.Sources = append(g.Sources, it)
			if it.LineCount > g.MaxLineCount {
				g.MaxLineCount = it.LineCount
			}
		}
	}

	msgCh := make(chan searchMsg, xptxCMSConcurrency+1)
	sendMsg := func(msg searchMsg) {
		select {
		case msgCh <- msg:
		case <-workCtx.Done():
		}
	}
	jobs := len(cmsSites)
	// Strided fixed workers avoid one goroutine per configured source, even
	// while other searches occupy all process-wide CMS slots.
	workers := min(len(cmsSites), xptxCMSConcurrency)
	for worker := 0; worker < workers; worker++ {
		go func(worker int) {
			for idx := worker; idx < len(cmsSites); idx += workers {
				if workCtx.Err() != nil {
					return
				}
				site := cmsSites[idx]
				st := time.Now()
				sk := skillsMap[site.SkillID]
				if sk == nil {
					sendMsg(searchMsg{kind: "cms", idx: idx, site: site, err: fmt.Errorf("Skill 已移除")})
					continue
				}
				siteCopy := *site
				if sec := budget[site.Key]; sec > 0 {
					siteCopy.TimeoutSec = sec
				}
				items, err := a.cmsSearchSite(workCtx, sk, &siteCopy, q, 12)
				elapsed := int(time.Since(st).Milliseconds())
				for j := range items {
					items[j].LatencyMs = elapsed
				}
				sendMsg(searchMsg{kind: "cms", idx: idx, site: site, items: items, err: err, ms: elapsed})
			}
		}(worker)
	}
	if len(jsSites) > 0 {
		jobs++
		jsRun := make([]*XptxSite, 0, len(jsSites))
		for _, site := range jsSites {
			cp := *site
			if sec := budget[site.Key]; sec > 0 {
				cp.TimeoutSec = sec
			}
			jsRun = append(jsRun, &cp)
		}
		go func() {
			res, err := a.runnerSearchSites(workCtx, jsRun, q)
			sendMsg(searchMsg{kind: "js", jsRes: res, err: err})
		}()
	}

	done := 0
	var lastEmit time.Time
	emitNow := func(final bool) {
		if emit == nil {
			return
		}
		now := time.Now()
		if !final && !lastEmit.IsZero() && now.Sub(lastEmit) < 350*time.Millisecond {
			return
		}
		lastEmit = now
		okc, failc := 0, 0
		for _, st := range statuses {
			if st.OK {
				okc++
			} else {
				failc++
			}
		}
		emit(searchEmit{
			done: done, total: total,
			groups: buildGroups(groupsMap, order, true), statuses: append([]XptxSiteStatus(nil), statuses...),
			resultsTotal: resultTotal, sitesTotal: totalSites,
			sitesQueried: len(cmsSites) + len(jsSites), sitesOK: okc, sitesFailed: failc,
			sitesSkipped: sitesSkipped, adultFiltered: adultFiltered,
			tookMs: time.Since(t0).Milliseconds(), final: final,
		})
	}

	for i := 0; i < jobs; i++ {
		var msg searchMsg
		select {
		case <-workCtx.Done():
			return nil, workCtx.Err()
		case msg = <-msgCh:
		}
		if err := workCtx.Err(); err != nil {
			return nil, err
		}
		if msg.kind == "cms" {
			site := msg.site
			done++
			a.recordSiteSearchResult(site.Key, msg.err == nil, msg.ms, len(msg.items))
			st := XptxSiteStatus{
				SiteKey: site.Key, SiteName: site.Name, SkillID: site.SkillID, SkillName: site.SkillName,
				SiteType: site.Type, Adult: site.Adult, Ads: site.Ads, OK: msg.err == nil, LatencyMs: msg.ms, Count: len(msg.items),
			}
			if msg.err != nil {
				st.Error = trimText(msg.err.Error(), 140)
			} else {
				addItems(site, msg.items)
			}
			statuses = append(statuses, st)
			emitNow(false)
			continue
		}
		// JS batch result covers all js sites at once.
		if msg.err != nil {
			for _, site := range jsSites {
				done++
				a.recordSiteSearchResult(site.Key, false, 0, 0)
				statuses = append(statuses, XptxSiteStatus{
					SiteKey: site.Key, SiteName: site.Name, SkillID: site.SkillID, SkillName: site.SkillName,
					SiteType: site.Type, Adult: site.Adult, Ads: site.Ads, Error: trimText(msg.err.Error(), 140),
				})
			}
		} else {
			for _, site := range jsSites {
				done++
				st := XptxSiteStatus{
					SiteKey: site.Key, SiteName: site.Name, SkillID: site.SkillID, SkillName: site.SkillName,
					SiteType: site.Type, Adult: site.Adult, Ads: site.Ads,
				}
				res := msg.jsRes[site.Key]
				if res == nil {
					a.recordSiteSearchResult(site.Key, false, 0, 0)
					st.Error = "JS 扩展未返回结果"
				} else if !res.OK {
					a.recordSiteSearchResult(site.Key, false, res.MS, 0)
					st.LatencyMs = res.MS
					st.Error = trimText(res.Error, 140)
				} else {
					a.recordSiteSearchResult(site.Key, true, res.MS, len(res.Items))
					st.OK = true
					st.LatencyMs = res.MS
					st.Count = len(res.Items)
					items := make([]XptxSearchItem, 0, len(res.Items))
					for _, card := range res.Items {
						items = append(items, XptxSearchItem{
							SiteKey: site.Key, SiteName: site.Name, SkillID: site.SkillID, SkillName: site.SkillName,
							SiteType: 3, VodID: card.VodID, Title: card.Title, Year: normalizeYear(card.Year),
							TypeName: card.TypeName, Remarks: card.Remarks, Pic: card.Pic, LatencyMs: res.MS,
							Ext: card.Ext, PageURL: xptxSourcePageURL(site, card.VodID), SiteAds: site.Ads,
						})
					}
					addItems(site, items)
				}
				statuses = append(statuses, st)
			}
		}
		emitNow(false)
	}

	groups := buildGroups(groupsMap, order, false)
	emitNow(true)

	sitesOK, sitesFailed := 0, 0
	for _, st := range statuses {
		if st.OK {
			sitesOK++
		} else {
			sitesFailed++
		}
	}
	runtimeOK := a.xptxNodePath() != ""
	return map[string]any{
		"query":         q,
		"tookMs":        time.Since(t0).Milliseconds(),
		"groups":        groups,
		"sitesTotal":    totalSites,
		"adultFiltered": adultFiltered,
		"sitesQueried":  len(cmsSites) + len(jsSites),
		"sitesOk":       sitesOK,
		"sitesFailed":   sitesFailed,
		"sitesSkipped":  sitesSkipped,
		"resultsTotal":  resultTotal,
		"siteResults":   statuses,
		"jsRuntime":     runtimeOK,
	}, nil
}

// Only shared JSON work detaches from a single caller. Its lifetime is bounded
// by a deadline AND the last waiting caller; it never prewarms after disconnect.
func (a *App) sharedSearch(ctx context.Context, key, q string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	a.xptx.mu.Lock()
	if cached := a.xptx.searchCache[key]; cached != nil && time.Since(cached.At) < xptxSearchCacheTTL {
		a.xptx.mu.Unlock()
		return cached.Data, nil
	}
	flight := a.xptx.inflight[key]
	if flight == nil {
		if err := a.admitSearch(ctx); err != nil {
			a.xptx.mu.Unlock()
			return nil, err
		}
		workCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 45*time.Second)
		flight = &xptxSearchFlight{done: make(chan struct{}), cancel: cancel}
		a.xptx.inflight[key] = flight
		go func() {
			defer cancel()
			resp, err := a.runSearchWork(workCtx, q, nil)
			var data []byte
			if err == nil {
				data, err = json.Marshal(resp)
			}
			a.xptx.mu.Lock()
			flight.data, flight.err = data, err
			if a.xptx.inflight[key] == flight {
				delete(a.xptx.inflight, key)
				if err == nil && workCtx.Err() == nil {
					a.putSearchCacheLocked(key, data)
				}
			}
			<-a.xptx.searchSlots
			close(flight.done)
			a.xptx.mu.Unlock()
		}()
	}
	flight.users++
	a.xptx.mu.Unlock()
	defer func() {
		a.xptx.mu.Lock()
		flight.users--
		if flight.users == 0 {
			flight.cancel()
			if a.xptx.inflight[key] == flight {
				delete(a.xptx.inflight, key)
			}
		}
		a.xptx.mu.Unlock()
	}()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-flight.done:
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return flight.data, flight.err
	}
}

func searchErrorCode(err error) int {
	switch {
	case errors.Is(err, errSearchBusy):
		return http.StatusTooManyRequests
	case errors.Is(err, context.DeadlineExceeded):
		return http.StatusGatewayTimeout
	case strings.Contains(err.Error(), "还没有可用"):
		return http.StatusBadRequest
	default:
		return http.StatusBadGateway
	}
}

func (a *App) handleSearch(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		writeErr(w, 400, "请输入搜索关键词")
		return
	}
	if utf8.RuneCountInString(q) > 60 {
		writeErr(w, 400, "关键词过长（最多 60 字）")
		return
	}
	rawQ := q
	resolvedQ := a.resolveSearchQuery(q)
	q = resolvedQ
	cacheKey := strings.ToLower(strings.Join(strings.Fields(q), " "))
	if data, ok := a.getSearchCache(cacheKey); ok {
		metrics.cacheHits.Add(1)
		if resolvedQ != rawQ {
			data = addResolvedQuery(data, resolvedQ)
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-QQTV-Cache", "hit")
		w.WriteHeader(200)
		_, _ = w.Write(data)
		return
	}
	workCtx, cancelWork := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancelWork()
	data, err := a.sharedSearch(workCtx, cacheKey, q)
	if err != nil {
		if r.Context().Err() == nil {
			code := searchErrorCode(err)
			if code == http.StatusTooManyRequests {
				w.Header().Set("Retry-After", "1")
			}
			writeErr(w, code, err.Error())
		}
		return
	}
	if resolvedQ != rawQ {
		data = addResolvedQuery(data, resolvedQ)
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(200)
	_, _ = w.Write(data)
}

// handleSearchStream streams progressive partial results via SSE:
// event: progress / done, each with the same JSON payload shape.
func (a *App) handleSearchStream(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		writeErr(w, 400, "请输入搜索关键词")
		return
	}
	if utf8.RuneCountInString(q) > 60 {
		writeErr(w, 400, "关键词过长（最多 60 字）")
		return
	}
	workCtx, cancelWork := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancelWork()
	rawQ := q
	resolvedQ := a.resolveSearchQuery(q)
	q = resolvedQ
	cacheKey := strings.ToLower(strings.Join(strings.Fields(q), " "))
	var cachedPayload map[string]any
	if data, ok := a.getSearchCache(cacheKey); ok {
		_ = json.Unmarshal(data, &cachedPayload)
	}
	if cachedPayload == nil {
		if err := a.admitSearch(workCtx); err != nil {
			if r.Context().Err() == nil {
				w.Header().Set("Retry-After", "1")
				writeErr(w, searchErrorCode(err), err.Error())
			}
			return
		}
		defer func() { <-a.xptx.searchSlots }()
	}
	fl, _ := w.(http.Flusher)
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(200)
	send := func(event string, payload any) bool {
		b, err := json.Marshal(payload)
		if err != nil {
			return false
		}
		if workCtx.Err() != nil {
			return false
		}
		// Bound a stalled client as well as upstream work.
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(5 * time.Second))
		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, b); err != nil {
			cancelWork()
			return false
		}
		if fl != nil {
			fl.Flush()
		}
		return true
	}
	if cachedPayload != nil {
		metrics.cacheHits.Add(1)
		cachedPayload["cached"] = true
		cachedPayload["partial"] = false
		cachedPayload["percent"] = 100
		if resolvedQ != rawQ {
			cachedPayload["resolvedQuery"] = resolvedQ
		}
		send("done", cachedPayload)
		return
	}
	emitFn := func(e searchEmit) {
		percent := 0
		if e.total > 0 {
			percent = e.done * 100 / e.total
		}
		payload := map[string]any{
			"query":         q,
			"partial":       !e.final,
			"done":          e.done,
			"total":         e.total,
			"percent":       percent,
			"tookMs":        e.tookMs,
			"groups":        e.groups,
			"sitesTotal":    e.sitesTotal,
			"adultFiltered": e.adultFiltered,
			"sitesQueried":  e.sitesQueried,
			"sitesOk":       e.sitesOK,
			"sitesFailed":   e.sitesFailed,
			"sitesSkipped":  e.sitesSkipped,
			"resultsTotal":  e.resultsTotal,
			"siteResults":   e.statuses,
			"jsRuntime":     a.xptxNodePath() != "",
		}
		if resolvedQ != rawQ {
			payload["resolvedQuery"] = resolvedQ
		}
		if e.final {
			send("done", payload)
		} else {
			send("progress", payload)
		}
	}
	resp, err := a.runSearchWork(workCtx, q, emitFn)
	if err != nil {
		if workCtx.Err() == nil {
			writeErrForSSE(w, err)
		}
		return
	}
	data, merr := json.Marshal(resp)
	if merr == nil && workCtx.Err() == nil {
		a.putSearchCache(cacheKey, data)
	}
}

func writeErrForSSE(w http.ResponseWriter, err error) {
	b, _ := json.Marshal(map[string]any{"error": err.Error()})
	_, _ = fmt.Fprintf(w, "event: error\ndata: %s\n\n", b)
	if fl, ok := w.(http.Flusher); ok {
		fl.Flush()
	}
}
