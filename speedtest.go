package main

// 实测带宽优选源：对某 title 的全部候选源做真实下载测速，
// 按「当前网络下的实际带宽」排序，支持一键优选与周期复测（结果缓存）。

import (
	"context"
	"net/http"
	"sort"
	"sync"
	"time"
)

// speedRank 单源测速排名结果。
type speedRank struct {
	SourceID  string `json:"sourceId"`
	Label     string `json:"label"`
	Kind      string `json:"kind"`
	Quality   string `json:"quality,omitempty"`
	OK        bool   `json:"ok"`
	TTFBMs    int    `json:"ttfbMs"`
	Kbps      int    `json:"kbps"`
	Error     string `json:"error,omitempty"`
	Rank      int    `json:"rank"`
	Preferred bool   `json:"preferred"`
}

// speedTestCacheEntry 测速结果缓存（避免频繁重复测速）。
type speedTestCacheEntry struct {
	At      time.Time   `json:"at"`
	Results []speedRank `json:"results"`
}

const (
	speedTestTTL       = 5 * time.Minute
	speedTestConcur    = 6
	speedTestProbeSecs = 8 * time.Second
)

var (
	speedTestMu    sync.Mutex
	speedTestCache = map[string]speedTestCacheEntry{}
)

// registerSpeedTestAPI 注册测速优选接口。
func (a *App) registerSpeedTestAPI(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/speedtest", a.handleSpeedTest)
	mux.HandleFunc("GET /api/speedtest", a.handleSpeedTestResult)
}

func (a *App) handleSpeedTest(w http.ResponseWriter, r *http.Request) {
	var body struct {
		TitleID string `json:"titleId"`
		Force   bool   `json:"force"`
	}
	if err := decodeJSONBody(r, &body, 1<<16); err != nil {
		writeErr(w, 400, "请求格式错误")
		return
	}
	if body.TitleID == "" {
		writeErr(w, 400, "缺少 titleId")
		return
	}
	// 缓存命中（非强制）。
	if !body.Force {
		speedTestMu.Lock()
		if c, ok := speedTestCache[body.TitleID]; ok && time.Since(c.At) < speedTestTTL {
			speedTestMu.Unlock()
			writeJSON(w, 200, map[string]any{"titleId": body.TitleID, "cached": true, "results": c.Results})
			return
		}
		speedTestMu.Unlock()
	}
	results := a.runSpeedTest(body.TitleID)
	speedTestMu.Lock()
	speedTestCache[body.TitleID] = speedTestCacheEntry{At: time.Now(), Results: results}
	speedTestMu.Unlock()
	writeJSON(w, 200, map[string]any{"titleId": body.TitleID, "cached": false, "results": results})
}

func (a *App) handleSpeedTestResult(w http.ResponseWriter, r *http.Request) {
	titleID := r.URL.Query().Get("titleId")
	if titleID == "" {
		writeErr(w, 400, "缺少 titleId")
		return
	}
	speedTestMu.Lock()
	c, ok := speedTestCache[titleID]
	speedTestMu.Unlock()
	if !ok {
		writeJSON(w, 200, map[string]any{"titleId": titleID, "results": []speedRank{}})
		return
	}
	writeJSON(w, 200, map[string]any{"titleId": titleID, "cached": true, "results": c.Results})
}

// runSpeedTest 并行测速并排序，返回按带宽降序的结果。
func (a *App) runSpeedTest(titleID string) []speedRank {
	srcs := a.db.SourcesForTitle(titleID)
	if len(srcs) == 0 {
		return []speedRank{}
	}
	type result struct {
		idx  int
		rank speedRank
	}
	ch := make(chan result, len(srcs))
	sem := make(chan struct{}, speedTestConcur)
	var wg sync.WaitGroup
	for i, src := range srcs {
		if !src.Enabled {
			continue
		}
		wg.Add(1)
		go func(i int, src *Source) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			ctx, cancel := context.WithTimeout(context.Background(), speedTestProbeSecs)
			defer cancel()
			probe := a.serverProbeSource(ctx, src)
			rank := speedRank{
				SourceID: src.ID, Label: src.Label, Kind: src.Kind, Quality: src.Quality,
				OK: probe.OK, TTFBMs: probe.TTFBMs, Kbps: probe.Kbps, Error: probe.Error,
			}
			ch <- result{idx: i, rank: rank}
		}(i, src)
	}
	wg.Wait()
	close(ch)
	out := make([]speedRank, 0, len(ch))
	for r := range ch {
		out = append(out, r.rank)
	}
	// 排序：成功优先，带宽降序，其次延迟升序。
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].OK != out[j].OK {
			return out[i].OK
		}
		if out[i].Kbps != out[j].Kbps {
			return out[i].Kbps > out[j].Kbps
		}
		return out[i].TTFBMs < out[j].TTFBMs
	})
	for i := range out {
		out[i].Rank = i + 1
	}
	if len(out) > 0 && out[0].OK {
		out[0].Preferred = true
	}
	return out
}
