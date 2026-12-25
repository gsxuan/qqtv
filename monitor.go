package main

import (
	"net/http"
	"sort"
	"time"
)

type monitorAttentionSite struct {
	Key           string `json:"key"`
	Name          string `json:"name"`
	SkillID       string `json:"skillId"`
	SkillName     string `json:"skillName"`
	Type          int    `json:"type"`
	PageURL       string `json:"pageUrl,omitempty"`
	Fails         int    `json:"fails"`
	Blocked       bool   `json:"blocked"`
	Skipped       bool   `json:"skipped"`
	SkipRemainSec int    `json:"skipRemainSec,omitempty"`
	LastOK        string `json:"lastOk,omitempty"`
	LastFail      string `json:"lastFail,omitempty"`
	LastMs        int    `json:"lastMs,omitempty"`
	TotalOK       int    `json:"totalOk"`
	TotalFail     int    `json:"totalFail"`
}

type monitorTaskView struct {
	TaskItem
	Running   bool   `json:"running"`
	NextRunAt string `json:"nextRunAt,omitempty"`
}

type monitorDownloadView struct {
	ID          string `json:"id"`
	TitleName   string `json:"titleName"`
	EpisodeName string `json:"episodeName,omitempty"`
	SourceLabel string `json:"sourceLabel,omitempty"`
	Status      string `json:"status"`
	Kind        string `json:"kind"`
	Error       string `json:"error,omitempty"`
	Auto        bool   `json:"auto,omitempty"`
	Progress    int    `json:"progress"`
	Bytes       int64  `json:"bytes,omitempty"`
	TotalBytes  int64  `json:"totalBytes,omitempty"`
	CreatedAt   string `json:"createdAt,omitempty"`
	UpdatedAt   string `json:"updatedAt,omitempty"`
}

func (a *App) handleMonitor(w http.ResponseWriter, r *http.Request) {
	now := time.Now()
	titles, totalSources, skills := a.db.Counts()
	allSources := a.db.AllSources()
	enabledSources, activeSources := 0, 0
	kindCounts := map[string]int{}
	for _, s := range allSources {
		if s.Enabled {
			enabledSources++
		}
		if s.Enabled && s.InSkill {
			activeSources++
			k := s.Kind
			if k == "" {
				k = "other"
			}
			kindCounts[k]++
		}
	}

	snap := a.xptxSnapshot()
	a.xptx.mu.RLock()
	healthCopy := make(map[string]xptxSiteHealth, len(a.xptx.health))
	for k, h := range a.xptx.health {
		if h != nil {
			healthCopy[k] = *h
		}
	}
	cacheEntries := len(a.xptx.searchCache)
	a.xptx.mu.RUnlock()

	skillIDs := make([]string, 0, len(snap))
	for id := range snap {
		skillIDs = append(skillIDs, id)
	}
	sort.Strings(skillIDs)
	siteTotal, siteEnabled, siteSearchable, cmsSites, jsSites, adultSites := 0, 0, 0, 0, 0, 0
	var attention []monitorAttentionSite
	for _, id := range skillIDs {
		sk := snap[id]
		if sk == nil {
			continue
		}
		for _, site := range sk.Sites {
			if site == nil {
				continue
			}
			siteTotal++
			if site.Type == 1 {
				cmsSites++
			} else if site.Type == 3 {
				jsSites++
			}
			if site.Adult {
				adultSites++
			}
			active := !sk.Disabled && site.Enabled
			if active {
				siteEnabled++
			}
			if active && site.Searchable && site.Supported && (!site.Adult || sk.IncludeAdult) {
				siteSearchable++
			}
			h, ok := healthCopy[site.Key]
			if !ok || !active {
				continue
			}
			skipped := h.Fails >= 2 && !h.LastFail.IsZero() && now.Sub(h.LastFail) < xptxFailSkipWindow
			if h.Fails <= 0 && !h.Blocked && !skipped {
				continue
			}
			item := monitorAttentionSite{
				Key: site.Key, Name: site.Name, SkillID: sk.ID, SkillName: sk.Name, Type: site.Type,
				PageURL: xptxSourcePageURL(site, ""), Fails: h.Fails, Blocked: h.Blocked,
				Skipped: skipped, LastMs: h.LastMS, TotalOK: h.TotalOK, TotalFail: h.TotalFail,
			}
			if skipped && !h.LastFail.IsZero() {
				item.SkipRemainSec = int((xptxFailSkipWindow - now.Sub(h.LastFail)).Seconds())
			}
			if !h.LastOK.IsZero() {
				item.LastOK = h.LastOK.Format(time.RFC3339)
			}
			if !h.LastFail.IsZero() {
				item.LastFail = h.LastFail.Format(time.RFC3339)
			}
			attention = append(attention, item)
		}
	}
	sort.SliceStable(attention, func(i, j int) bool {
		if attention[i].Skipped != attention[j].Skipped {
			return attention[i].Skipped
		}
		if attention[i].Fails != attention[j].Fails {
			return attention[i].Fails > attention[j].Fails
		}
		if attention[i].LastFail != attention[j].LastFail {
			return attention[i].LastFail > attention[j].LastFail
		}
		return attention[i].Key < attention[j].Key
	})
	attentionTotal := len(attention)
	if len(attention) > 24 {
		attention = attention[:24]
	}
	healthySites := siteEnabled - attentionTotal
	if healthySites < 0 {
		healthySites = 0
	}

	liveChannels, liveLineCount, epgPrograms := 0, 0, 0
	if a.live != nil {
		a.live.mu.RLock()
		liveChannels = len(a.live.channels)
		for _, ch := range a.live.channels {
			liveLineCount += len(liveLines(ch))
		}
		for _, progs := range a.live.epg {
			epgPrograms += len(progs)
		}
		a.live.mu.RUnlock()
	}

	cfg := a.db.GetTasks()
	a.taskMu.Lock()
	runningSet := map[string]bool{}
	runningIDs := make([]string, 0, len(a.taskRunning))
	for id, on := range a.taskRunning {
		if on {
			runningSet[id] = true
			runningIDs = append(runningIDs, id)
		}
	}
	a.taskMu.Unlock()
	sort.Strings(runningIDs)
	taskViews := make([]monitorTaskView, 0, len(cfg.Items))
	for _, it := range cfg.Items {
		tv := monitorTaskView{TaskItem: it, Running: runningSet[it.ID]}
		if it.Enabled {
			last := taskLastRun(it)
			if last.IsZero() {
				tv.NextRunAt = now.Format(time.RFC3339)
			} else {
				interval := it.IntervalMin
				if interval < 1 {
					interval = 60
				}
				tv.NextRunAt = last.Add(time.Duration(interval) * time.Minute).Format(time.RFC3339)
			}
		}
		taskViews = append(taskViews, tv)
	}

	downloads := a.db.ListDownloads()
	downloadCounts := map[string]int{}
	activeDownloads := 0
	recentDownloads := make([]monitorDownloadView, 0, 10)
	for _, d := range downloads {
		downloadCounts[d.Status]++
		if d.Status == "queued" || d.Status == "running" {
			activeDownloads++
		}
		if len(recentDownloads) >= 10 {
			continue
		}
		progress := 0
		if d.TotalSegments > 0 {
			progress = d.DoneSegments * 100 / d.TotalSegments
		} else if d.TotalBytes > 0 {
			progress = int(d.Bytes * 100 / d.TotalBytes)
		}
		if d.Status == "done" {
			progress = 100
		}
		if progress < 0 {
			progress = 0
		}
		if progress > 100 {
			progress = 100
		}
		item := monitorDownloadView{
			ID: d.ID, TitleName: d.TitleName, EpisodeName: d.EpisodeName, SourceLabel: d.SourceLabel,
			Status: d.Status, Kind: d.Kind, Error: d.Error, Auto: d.Auto, Progress: progress,
			Bytes: d.Bytes, TotalBytes: d.TotalBytes,
		}
		if !d.CreatedAt.IsZero() {
			item.CreatedAt = d.CreatedAt.Format(time.RFC3339)
		}
		if !d.UpdatedAt.IsZero() {
			item.UpdatedAt = d.UpdatedAt.Format(time.RFC3339)
		}
		recentDownloads = append(recentDownloads, item)
	}

	usage := a.db.GetAIUsage()
	nodePath := a.xptxNodePath()
	writeJSON(w, 200, map[string]any{
		"version":    appVersion,
		"serverTime": now.Format(time.RFC3339),
		"uptimeSec":  int64(time.Since(metrics.startAt).Seconds()),
		"cache":      a.cacheView(),
		"resources": map[string]any{
			"titles":         titles,
			"hotTitles":      len(a.db.HotTitleIDs()),
			"sources":        totalSources,
			"enabledSources": enabledSources,
			"activeSources":  activeSources,
			"sourceKinds":    kindCounts,
			"skills":         skills,
			"live":           map[string]any{"channels": liveChannels, "lines": liveLineCount, "epgPrograms": epgPrograms},
			"streams":        map[string]any{"active": a.currentStreams(), "limit": a.maxStreamsLimit()},
			"downloads":      map[string]any{"total": len(downloads), "active": activeDownloads, "byStatus": downloadCounts},
			"ai":             map[string]any{"calls": usage.Calls, "tokens": usage.TotalTokens},
			"xptx": map[string]any{
				"skills":             len(snap),
				"sites":              siteTotal,
				"enabledSites":       siteEnabled,
				"searchableSites":    siteSearchable,
				"healthySites":       healthySites,
				"attentionSites":     attentionTotal,
				"cmsSites":           cmsSites,
				"jsSites":            jsSites,
				"adultSites":         adultSites,
				"searchCacheEntries": cacheEntries,
				"nodeRuntime":        nodePath != "",
			},
		},
		"sites": map[string]any{
			"total":          siteTotal,
			"enabled":        siteEnabled,
			"searchable":     siteSearchable,
			"healthy":        healthySites,
			"attentionCount": attentionTotal,
			"attention":      attention,
		},
		"tasks":           map[string]any{"enabled": cfg.Enabled, "running": runningIDs, "items": taskViews},
		"recentDownloads": recentDownloads,
	})
}
