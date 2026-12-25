package main

import (
	"context"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type ProbeResult struct {
	SourceID string `json:"sourceId"`
	OK       bool   `json:"ok"`
	TTFBMs   int    `json:"ttfbMs"`
	TotalMs  int    `json:"totalMs"`
	Kbps     int    `json:"kbps"`
	Bytes    int    `json:"bytes"`
	Error    string `json:"error,omitempty"`
}

type RankFactors struct {
	Headroom       float64 `json:"headroom"`
	BandwidthScore float64 `json:"bandwidthScore"`
	LatencyScore   float64 `json:"latencyScore"`
	History        float64 `json:"history"`
	Stability      float64 `json:"stability"`
	RequiredKbps   int     `json:"requiredKbps"`
}

type RankItem struct {
	SourceID      string      `json:"sourceId"`
	Label         string      `json:"label"`
	Score         int         `json:"score"`
	QualityHeight int         `json:"qualityHeight"`
	Quality       string      `json:"quality"`
	Sustainable   bool        `json:"sustainable"`
	Factors       RankFactors `json:"factors"`
	Reason        string      `json:"reason"`
}

const maxProbeCompareResults = 32

type RankOptions struct {
	Strategy          string
	QualityPreference string
	TitleID           string
}

func normalizeRankOptions(opts RankOptions) (RankOptions, error) {
	if opts.Strategy == "" {
		opts.Strategy = "quality"
	}
	if opts.QualityPreference == "" {
		opts.QualityPreference = "max"
	}
	if opts.Strategy != "quality" && opts.Strategy != "smooth" {
		return opts, fmt.Errorf("strategy 必须为 quality 或 smooth")
	}
	switch opts.QualityPreference {
	case "max", "auto", "480", "720", "1080", "1440", "2160":
	default:
		return opts, fmt.Errorf("qualityPreference 必须为 max、auto、480、720、1080、1440 或 2160")
	}
	return opts, nil
}

func validProbeResult(res ProbeResult) bool {
	return res.TTFBMs >= 0 && res.TTFBMs <= 600000 &&
		res.TotalMs >= 0 && res.TotalMs <= 600000 &&
		res.Kbps >= 0 && res.Kbps <= 1000000000 &&
		res.Bytes >= 0 && res.Bytes <= 1<<30
}

var sourceQualityRE = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(?:(2160|1440|1080|720|480|360|240)\s*p|4\s*k)`)

// sourceQualityHeight only interprets explicit resolution labels, never bitrate
// or ambiguous descriptions such as 蓝光, 原画, HD, UHD or 2K.
func sourceQualityHeight(quality string) int {
	q := strings.ToLower(quality)
	height := 0
	for _, match := range sourceQualityRE.FindAllStringSubmatchIndex(q, -1) {
		end := match[1]
		if end < len(q) && (q[end] >= 'a' && q[end] <= 'z' || q[end] >= '0' && q[end] <= '9') {
			continue
		}
		h := 2160 // Explicit 4K.
		if match[2] >= 0 {
			h, _ = strconv.Atoi(q[match[2]:match[3]])
		}
		if h > height {
			height = h
		}
	}
	return height
}

func clamp(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func requiredKbps(src *Source) int {
	if src.BitrateKbps > 0 {
		return src.BitrateKbps
	}
	// Conservative estimates from explicit source labels, not measured bitrate.
	switch sourceQualityHeight(src.Quality) {
	case 2160:
		return 16000
	case 1440:
		return 10000
	case 1080:
		return 6000
	case 720:
		return 3000
	case 480, 360, 240:
		return 1500
	}
	switch src.Kind {
	case "local":
		return 3000
	case "hls":
		return 6000
	default:
		return 3000
	}
}

func fmtMBps(kbps int) string {
	return fmt.Sprintf("%.2f MB/s", float64(kbps)/8000)
}

// RankAndRecord records client samples. Resolution is source metadata, not a
// measurement; quality only outranks network score within sustainable sources.
func (db *DB) RankAndRecord(results []ProbeResult, options ...RankOptions) ([]RankItem, string, string) {
	var opts RankOptions
	if len(options) > 0 {
		opts = options[0]
	}
	opts, err := normalizeRankOptions(opts)
	if err != nil {
		return []RankItem{}, "", err.Error()
	}
	qualityFirst := opts.Strategy == "quality" && opts.QualityPreference != "auto"
	target, _ := strconv.Atoi(opts.QualityPreference)
	if len(results) > maxProbeCompareResults {
		results = results[:maxProbeCompareResults]
	}
	now := time.Now()
	items := make([]RankItem, 0, len(results))
	seen := make(map[string]bool, len(results))
	for _, res := range results {
		if seen[res.SourceID] || !validProbeResult(res) {
			continue
		}
		src := db.GetSource(res.SourceID)
		if src == nil || opts.TitleID != "" && src.TitleID != opts.TitleID {
			continue
		}
		seen[res.SourceID] = true
		db.RecordProbe(res.SourceID, ClientProbe{
			At: now, OK: res.OK, TTFBMs: res.TTFBMs, TotalMs: res.TotalMs, Kbps: res.Kbps, Error: res.Error,
		})
		src = db.GetSource(res.SourceID)
		if src == nil || opts.TitleID != "" && src.TitleID != opts.TitleID {
			continue
		}
		item := RankItem{SourceID: src.ID, Label: src.Label, QualityHeight: sourceQualityHeight(src.Quality), Quality: "未知"}
		qualityReason := "画质未知（源标注未明确分辨率，未实测）"
		if item.QualityHeight > 0 {
			item.Quality = strings.TrimSpace(src.Quality)
			qualityReason = fmt.Sprintf("画质 %s（源标注，未实测）", item.Quality)
		} else if src.Quality != "" {
			qualityReason = fmt.Sprintf("画质未知（源标注「%s」未明确分辨率，未实测）", src.Quality)
		}
		if !res.OK {
			msg := res.Error
			if msg == "" {
				msg = "未知错误"
			}
			item.Reason = "探测失败：" + msg + "，" + qualityReason + "；测速采样仅供参考"
			items = append(items, item)
			continue
		}
		req := requiredKbps(src)
		headroom := float64(res.Kbps) / float64(req)
		bw := clamp(headroom/1.5, 0, 1)
		lat := clamp(1-float64(maxInt(res.TTFBMs-50, 0))/1450.0, 0.05, 1)
		histRate := 1.0
		if src.Stats.Attempts > 0 {
			histRate = float64(src.Stats.OK) / float64(src.Stats.Attempts)
		}
		hist := 0.7 + 0.3*histRate
		stability := 1.0
		if src.Stats.Sessions > 0 {
			stallRate := float64(src.Stats.Stalls) / float64(src.Stats.Sessions)
			stability = 1 - clamp(stallRate*0.5, 0, 0.2)
		}
		score := int(math.Round(100 * bw * lat * hist * stability))
		if score < 1 {
			score = 1
		}
		item.Score = score
		item.Sustainable = headroom >= 1.2 && score >= 40
		item.Factors = RankFactors{
			Headroom:       math.Round(headroom*100) / 100,
			BandwidthScore: math.Round(bw*100) / 100,
			LatencyScore:   math.Round(lat*100) / 100,
			History:        math.Round(hist*100) / 100,
			Stability:      math.Round(stability*100) / 100,
			RequiredKbps:   req,
		}
		parts := []string{
			qualityReason,
			fmt.Sprintf("吞吐 %s", fmtMBps(res.Kbps)),
			fmt.Sprintf("带宽余量 %.2f 倍（需求 %.1f Mbps）", headroom, float64(req)/1000),
			fmt.Sprintf("首字 %d ms", res.TTFBMs),
		}
		if histRate < 0.99 {
			parts = append(parts, fmt.Sprintf("历史成功率 %.0f%%", histRate*100))
		}
		if src.Stats.Stalls > 0 {
			parts = append(parts, fmt.Sprintf("历史卡顿 %d 次", src.Stats.Stalls))
		}
		if headroom < 1 {
			parts = append(parts, "带宽不足以支撑目标码率")
		}
		if item.Sustainable {
			parts = append(parts, "满足稳定候选阈值")
		} else {
			parts = append(parts, "未满足稳定候选阈值（余量至少 1.2 倍且综合分至少 40）")
		}
		if src.BitrateKbps <= 0 {
			parts = append(parts, "需求码率为保守估算")
		}
		item.Reason = strings.Join(parts, "，") + "；测速采样仅供参考，不保证持续播放稳定"
		items = append(items, item)
	}
	// For a target: known at/below target, then nearest known over-target
	// fallback, then unknown (whose compliance with the target cannot be known).
	qualityTier := func(height int) int {
		if height == 0 {
			return 2
		}
		if target > 0 && height > target {
			return 1
		}
		return 0
	}
	sort.SliceStable(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if qualityFirst {
			if a.Sustainable != b.Sustainable {
				return a.Sustainable
			}
			if a.Sustainable && b.Sustainable {
				ta, tb := qualityTier(a.QualityHeight), qualityTier(b.QualityHeight)
				if ta != tb {
					return ta < tb
				}
				if a.QualityHeight != b.QualityHeight {
					if ta == 1 {
						return a.QualityHeight < b.QualityHeight
					}
					return a.QualityHeight > b.QualityHeight
				}
			}
		}
		if a.Score != b.Score {
			return a.Score > b.Score
		}
		return a.Factors.Headroom > b.Factors.Headroom
	})
	bestID := ""
	summary := "没有可用的探测结果。"
	if len(items) > 0 {
		best := items[0]
		if best.Score == 0 {
			summary = "所有候选源在当前网络下均探测失败，不推荐任何源，请检查网络或稍后重试。"
		} else {
			bestID = best.SourceID
			mode := "按网络综合分排序"
			if qualityFirst {
				mode = "在稳定候选中按源标注画质优先排序"
				if !best.Sustainable {
					mode = "无满足稳定阈值的候选，仅按网络综合分回退（不保证流畅）"
				} else if target > 0 {
					mode = fmt.Sprintf("画质优先，目标不超过 %dp", target)
					if best.QualityHeight > target {
						mode += "，无目标内稳定候选，回退到最接近目标的过高画质"
					}
				}
			}
			summary = fmt.Sprintf("%s：推荐「%s」（综合分 %d）。%s。", mode, best.Label, best.Score, best.Reason)
		}
	}
	summary += "画质来自源标注而非实测，测速采样仅供参考。"
	return items, bestID, summary
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func trimErr(err error) string {
	s := err.Error()
	if len(s) > 160 {
		s = s[:160]
	}
	return s
}

func (a *App) serverProbeSource(ctx context.Context, src *Source) ClientProbe {
	now := time.Now()
	if src.Kind == "local" {
		p, ok := mediaPath(a.mediaDir, src.URL)
		if !ok {
			return ClientProbe{At: now, Error: "非法本地路径"}
		}
		st, err := os.Stat(p)
		if err != nil {
			return ClientProbe{At: now, Error: "本地文件不存在"}
		}
		if st.Size() == 0 {
			return ClientProbe{At: now, Error: "本地文件为空"}
		}
		return ClientProbe{At: now, OK: true}
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	target := src.URL
	if src.Kind == "hls" {
		t, err := a.gw.probeTargetForSource(ctx, src)
		if err != nil {
			return ClientProbe{At: now, Error: "解析 HLS 清单失败: " + trimErr(err)}
		}
		target = t
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return ClientProbe{At: now, Error: "无效地址"}
	}
	req.Header.Set("Range", "bytes=0-131071")
	req.Header.Set("User-Agent", browserUA)
	for k, v := range src.Headers {
		kl := strings.ToLower(strings.TrimSpace(k))
		if kl == "" || kl == "host" || kl == "content-length" || kl == "connection" || kl == "accept-encoding" || kl == "range" || kl == "if-range" {
			continue
		}
		if strings.TrimSpace(v) != "" {
			req.Header.Set(k, v)
		}
	}
	t0 := time.Now()
	resp, err := a.gw.client.Do(req)
	if err != nil {
		return ClientProbe{At: now, Error: trimErr(err)}
	}
	defer resp.Body.Close()
	ttfb := time.Since(t0)
	if resp.StatusCode >= 400 {
		return ClientProbe{At: now, Error: fmt.Sprintf("HTTP %d", resp.StatusCode)}
	}
	n, _ := io.Copy(io.Discard, io.LimitReader(resp.Body, 131072))
	total := time.Since(t0)
	if n == 0 {
		return ClientProbe{At: now, Error: "空响应"}
	}
	kbps := 0
	if dt := total - ttfb; dt > 50*time.Millisecond {
		kbps = int(float64(n*8) / dt.Seconds() / 1000)
	}
	return ClientProbe{
		At: now, OK: true,
		TTFBMs:  int(ttfb.Milliseconds()),
		TotalMs: int(total.Milliseconds()),
		Kbps:    kbps,
	}
}

var refreshMu sync.Mutex
var refreshing = map[string]bool{}

// kickServerProbes asynchronously refreshes stale server-side probes for a title's sources.
func (a *App) kickServerProbes(titleID string) bool {
	a.db.mu.RLock()
	need := false
	staleBefore := time.Now().Add(-5 * time.Minute)
	for _, s := range a.db.data.Sources {
		if s.TitleID != titleID || !s.Enabled || !s.InSkill {
			continue
		}
		if s.LastProbe == nil || s.LastProbe.At.Before(staleBefore) {
			need = true
			break
		}
	}
	a.db.mu.RUnlock()
	if !need {
		return false
	}
	refreshMu.Lock()
	if refreshing[titleID] {
		refreshMu.Unlock()
		return true
	}
	if !a.beginBackground() {
		refreshMu.Unlock()
		return false
	}
	refreshing[titleID] = true
	refreshMu.Unlock()

	go func() {
		defer a.background.Done()
		defer func() {
			refreshMu.Lock()
			delete(refreshing, titleID)
			refreshMu.Unlock()
		}()
		ctx, cancel := context.WithTimeout(a.lifecycleContext(), 30*time.Second)
		defer cancel()
		a.maintenanceMu.RLock()
		defer a.maintenanceMu.RUnlock()
		if ctx.Err() != nil {
			return
		}
		srcs := a.db.SourcesForTitle(titleID)
		jobs := make(chan *Source, len(srcs))
		for _, s := range srcs {
			if s.Enabled && s.InSkill {
				jobs <- s
			}
		}
		close(jobs)
		var wg sync.WaitGroup
		for i := 0; i < 4; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for s := range jobs {
					if ctx.Err() != nil {
						return
					}
					p := a.serverProbeSource(ctx, s)
					if ctx.Err() == nil {
						a.db.RecordServerProbe(s.ID, p)
					}
				}
			}()
		}
		wg.Wait()
	}()
	return true
}
