package main

// 播放统计报表：基于观看进度数据生成观影报告，
// 含技术侧（播放次数/累计时长/完成率）与家庭维度（按设备/用户统计）。

import (
	"net/http"
	"sort"
	"time"
)

// playbackStatsReport 观影统计报表。
type playbackStatsReport struct {
	GeneratedAt       string              `json:"generatedAt"`
	TotalProgress     int                 `json:"totalProgress"`
	Completed         int                 `json:"completed"`
	InProgress        int                 `json:"inProgress"`
	TotalDurationSec  float64             `json:"totalDurationSec"`
	TotalWatchedSec   float64             `json:"totalWatchedSec"`
	AvgCompletionPct  float64             `json:"avgCompletionPct"`
	TopGenres         []statKV            `json:"topGenres,omitempty"`
	TopTitles         []topTitleStat      `json:"topTitles,omitempty"`
	PerDevice         []devicePlayStat    `json:"perDevice,omitempty"`
}

type statKV struct {
	Key   string `json:"key"`
	Value int    `json:"value"`
}

type topTitleStat struct {
	TitleID   string  `json:"titleId"`
	Title     string  `json:"title"`
	Watched   float64 `json:"watchedSec"`
	Progress  float64 `json:"progressPct"`
	Completed bool    `json:"completed"`
}

type devicePlayStat struct {
	DeviceID   string  `json:"deviceId"`
	Progress   int     `json:"progress"`
	Completed  int     `json:"completed"`
	WatchedSec float64 `json:"watchedSec"`
}

func (a *App) registerStatsAPI(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/stats/playback", a.handlePlaybackStats)
}

func (a *App) handlePlaybackStats(w http.ResponseWriter, r *http.Request) {
	prog := a.db.AllProgress()
	rep := playbackStatsReport{
		GeneratedAt: time.Now().Format(time.RFC3339),
	}
	genreCount := map[string]int{}
	deviceMap := map[string]*devicePlayStat{}
	topMap := map[string]*topTitleStat{}

	for _, p := range prog {
		rep.TotalProgress++
		rep.TotalWatchedSec += p.PositionSec
		rep.TotalDurationSec += p.DurationSec
		if p.Completed {
			rep.Completed++
		} else {
			rep.InProgress++
		}
		d, ok := deviceMap[p.DeviceID]
		if !ok {
			d = &devicePlayStat{DeviceID: p.DeviceID}
			deviceMap[p.DeviceID] = d
		}
		d.Progress++
		d.WatchedSec += p.PositionSec
		if p.Completed {
			d.Completed++
		}
		t, ok := topMap[p.TitleID]
		if !ok {
			title := p.TitleID
			if tt := a.db.GetTitle(p.TitleID); tt != nil {
				title = tt.Title
			}
			t = &topTitleStat{TitleID: p.TitleID, Title: title}
			topMap[p.TitleID] = t
		}
		t.Watched += p.PositionSec
		if p.Completed {
			t.Completed = true
		}
		if p.DurationSec > 0 {
			t.Progress = p.PositionSec / p.DurationSec * 100
		}
		if tt := a.db.GetTitle(p.TitleID); tt != nil {
			for _, g := range tt.Genres {
				genreCount[g]++
			}
		}
	}

	if rep.TotalProgress > 0 {
		if rep.TotalDurationSec > 0 {
			rep.AvgCompletionPct = rep.TotalWatchedSec / rep.TotalDurationSec * 100
		}
	}

	// 题材排行
	rep.TopGenres = topKVs(genreCount, 5)
	// 热门片排行（按累计观看时长降序）
	topTitles := make([]*topTitleStat, 0, len(topMap))
	for _, t := range topMap {
		topTitles = append(topTitles, t)
	}
	sort.Slice(topTitles, func(i, j int) bool { return topTitles[i].Watched > topTitles[j].Watched })
	if len(topTitles) > 10 {
		topTitles = topTitles[:10]
	}
	for _, t := range topTitles {
		rep.TopTitles = append(rep.TopTitles, *t)
	}
	// 设备维度
	for _, d := range deviceMap {
		rep.PerDevice = append(rep.PerDevice, *d)
	}
	sort.Slice(rep.PerDevice, func(i, j int) bool { return rep.PerDevice[i].WatchedSec > rep.PerDevice[j].WatchedSec })

	writeJSON(w, 200, rep)
}

func topKVs(m map[string]int, n int) []statKV {
	arr := make([]statKV, 0, len(m))
	for k, v := range m {
		if k != "" {
			arr = append(arr, statKV{Key: k, Value: v})
		}
	}
	sort.Slice(arr, func(i, j int) bool { return arr[i].Value > arr[j].Value })
	if len(arr) > n {
		arr = arr[:n]
	}
	return arr
}
