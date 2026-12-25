package main

import (
	"net/http"
	"sort"
	"strings"
	"time"
)

// applySiteOverrides pushes persisted per-site settings into the loaded xptx
// skills without refetching remote configs.
func (a *App) applySiteOverrides() {
	ovs := a.db.AllSiteOverrides()
	a.xptx.mu.Lock()
	defer a.xptx.mu.Unlock()
	for _, sk := range a.xptx.skills {
		for _, s := range sk.Sites {
			if ov, ok := ovs[s.Key]; ok {
				s.Enabled = ov.Enabled
				s.Pinned = ov.Pinned
				s.Weight = ov.Weight
			} else {
				s.Enabled = true
				s.Pinned = false
				s.Weight = 0
			}
		}
	}
	a.xptx.searchCache = map[string]*xptxSearchCacheEntry{}
}

type siteHealthView struct {
	Key           string `json:"key,omitempty"`
	Fails         int    `json:"fails"`
	LastFail      string `json:"lastFail,omitempty"`
	LastOK        string `json:"lastOk,omitempty"`
	LastMs        int    `json:"lastMs,omitempty"`
	LastCount     int    `json:"lastCount,omitempty"`
	TotalOK       int    `json:"totalOk"`
	TotalFail     int    `json:"totalFail"`
	Blocked       bool   `json:"blocked"`
	Skipped       bool   `json:"skipped"`
	SkipRemainSec int    `json:"skipRemainSec,omitempty"`
	Stage         string `json:"stage,omitempty"`
	Level         int    `json:"level,omitempty"`
	LongDown      bool   `json:"longDown"`
	ManualHold    bool   `json:"manualHold"`
}

func (a *App) handleSitesList(w http.ResponseWriter, r *http.Request) {
	skills := a.xptxSnapshot()
	ids := make([]string, 0, len(skills))
	for id := range skills {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	now := time.Now()
	type siteView struct {
		Key        string         `json:"key"`
		SkillID    string         `json:"skillId"`
		SkillName  string         `json:"skillName"`
		Name       string         `json:"name"`
		Type       int            `json:"type"`
		API        string         `json:"api,omitempty"`
		Ext        string         `json:"ext,omitempty"`
		Adult      bool           `json:"adult"`
		Ads        bool           `json:"ads"`
		Searchable bool           `json:"searchable"`
		Supported  bool           `json:"supported"`
		Enabled    bool           `json:"enabled"`
		Pinned     bool           `json:"pinned"`
		Weight     int            `json:"weight"`
		TimeoutSec int            `json:"timeoutSec"`
		PageURL    string         `json:"pageUrl,omitempty"`
		Health     siteHealthView `json:"health"`
	}
	out := make([]siteView, 0, 128)
	counts := map[string]int{}
	a.xptx.mu.RLock()
	for _, id := range ids {
		sk := skills[id]
		for _, s := range sk.Sites {
			hv := siteHealthView{}
			if h := a.xptx.health[s.Key]; h != nil {
				hv.Fails = h.Fails
				hv.LastMs = h.LastMS
				hv.LastCount = h.LastCount
				hv.TotalOK = h.TotalOK
				hv.TotalFail = h.TotalFail
				hv.Blocked = h.Blocked
				tier := siteHealthTier(h, now)
				hv.Stage = tier.Stage
				hv.Level = tier.Level
				hv.LongDown = tier.LongDown
				hv.ManualHold = tier.ManualHold
				if !h.LastOK.IsZero() {
					hv.LastOK = h.LastOK.Format(time.RFC3339)
				}
				if !h.LastFail.IsZero() {
					hv.LastFail = h.LastFail.Format(time.RFC3339)
					if skip, remain := siteHealthSkip(h, now); skip {
						hv.Skipped = true
						hv.SkipRemainSec = remain
					}
				}
			}
			ext := s.Ext
			if len(ext) > 160 {
				ext = ext[:160] + "…"
			}
			out = append(out, siteView{
				Key: s.Key, SkillID: sk.ID, SkillName: sk.Name, Name: s.Name, Type: s.Type,
				API: s.API, Ext: ext, Adult: s.Adult, Ads: s.Ads, Searchable: s.Searchable, Supported: s.Supported,
				Enabled: s.Enabled, Pinned: s.Pinned, Weight: s.Weight, TimeoutSec: s.TimeoutSec,
				PageURL: xptxSourcePageURL(s, ""), Health: hv,
			})
			counts[sk.ID]++
		}
	}
	a.xptx.mu.RUnlock()
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].SkillID != out[j].SkillID {
			return out[i].SkillID < out[j].SkillID
		}
		if out[i].Pinned != out[j].Pinned {
			return out[i].Pinned
		}
		if out[i].Weight != out[j].Weight {
			return out[i].Weight > out[j].Weight
		}
		return out[i].Name < out[j].Name
	})
	writeJSON(w, 200, map[string]any{"sites": out, "skills": counts, "serverTime": now.Format(time.RFC3339)})
}

func (a *App) handleSiteConfig(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Key     string `json:"key"`
		Enabled *bool  `json:"enabled"`
		Pinned  *bool  `json:"pinned"`
		Weight  *int   `json:"weight"`
		Note    string `json:"note"`
		Reset   bool   `json:"reset"`
	}
	if err := decodeJSONBody(r, &body, 1<<16); err != nil {
		writeErr(w, 400, "请求格式错误")
		return
	}
	key := strings.TrimSpace(body.Key)
	if key == "" {
		writeErr(w, 400, "缺少站点 key")
		return
	}
	_, _, ok := a.findXptxSite(key)
	if !ok {
		writeErr(w, 404, "站点不存在，请刷新列表")
		return
	}
	if body.Reset {
		a.db.DeleteSiteOverride(key)
		a.applySiteOverrides()
		writeJSON(w, 200, map[string]any{"ok": true, "reset": true})
		return
	}
	ov, exists := a.db.GetSiteOverride(key)
	if !exists {
		ov = SiteOverride{Enabled: true}
	}
	if body.Enabled != nil {
		ov.Enabled = *body.Enabled
	}
	if body.Pinned != nil {
		ov.Pinned = *body.Pinned
	}
	if body.Weight != nil {
		wgt := *body.Weight
		if wgt < -100 {
			wgt = -100
		}
		if wgt > 100 {
			wgt = 100
		}
		ov.Weight = wgt
	}
	if body.Note != "" {
		ov.Note = trimText(body.Note, 80)
	}
	a.db.SetSiteOverride(key, ov)
	a.applySiteOverrides()
	writeJSON(w, 200, map[string]any{"ok": true, "override": ov})
}

func (a *App) handleSiteAdsToggle(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "不支持的方法")
		return
	}
	var body struct {
		Enabled *bool `json:"enabled"`
	}
	if err := decodeJSONBody(r, &body, 1<<16); err != nil || body.Enabled == nil {
		writeErr(w, 400, "缺少 enabled 参数")
		return
	}
	want := *body.Enabled
	skills := a.xptxSnapshot()
	overrides := make(map[string]SiteOverride)
	total, changed := 0, 0
	for _, sk := range skills {
		for _, s := range sk.Sites {
			if !s.Ads {
				continue
			}
			total++
			ov, ok := a.db.GetSiteOverride(s.Key)
			if !ok {
				ov = SiteOverride{Enabled: s.Enabled, Pinned: s.Pinned, Weight: s.Weight}
			}
			if ov.Enabled != want {
				changed++
			}
			ov.Enabled = want
			overrides[s.Key] = ov
		}
	}
	if len(overrides) > 0 {
		a.db.SetSiteOverrides(overrides)
		a.applySiteOverrides()
		a.invalidateHot()
	}
	writeJSON(w, 200, map[string]any{
		"ok": true, "enabled": want, "adsSites": total, "changed": changed,
	})
}

func (a *App) handleSiteHealthReset(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Key string `json:"key"`
	}
	if err := decodeJSONBody(r, &body, 1<<16); err != nil {
		writeErr(w, 400, "请求格式错误")
		return
	}
	key := strings.TrimSpace(body.Key)
	a.xptx.mu.Lock()
	if key == "" {
		a.xptx.health = map[string]*xptxSiteHealth{}
	} else {
		delete(a.xptx.health, key)
	}
	a.xptx.searchCache = map[string]*xptxSearchCacheEntry{}
	a.xptx.mu.Unlock()
	if key == "" {
		writeJSON(w, 200, map[string]any{"ok": true, "message": "已重置全部站点健康状态与搜索缓存"})
	} else {
		writeJSON(w, 200, map[string]any{"ok": true, "message": "已解封该站点"})
	}
}
