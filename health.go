package main

// 源健康度治理：三级检测（可搜 / 可解 / 可播）+ 阶梯退避 + 手动熔断。
// 设计取舍（借鉴 LunaTV）：自动退避只「降权 + 限时跳过」，不永久关闭源；
// 长期/永久停用需人工确认（ManualHold），避免把临时抖动误判为永久失效。

import (
	"net/http"
	"strings"
	"time"
)

// healthTier 描述一个源当前所处的退避层级。
type healthTier struct {
	Stage      string        // search | resolve | play
	Level      int           // 0 正常，1 短期，2 中期，3 长期
	SkipWindow time.Duration // 当前应跳过多久
	RemainSec  int           // 剩余跳过秒数
	LongDown   bool          // 是否长期不可用
	ManualHold bool          // 是否手动熔断
}

// siteHealthTier 根据当前健康状态计算退避层级。
func siteHealthTier(h *xptxSiteHealth, now time.Time) healthTier {
	t := healthTier{Stage: "search"}
	if h == nil {
		return t
	}
	if h.Stage != "" {
		t.Stage = h.Stage
	}
	t.LongDown = h.LongDown
	t.ManualHold = h.ManualHold

	// 手动熔断：最高优先级，永久跳过直到人工解除。
	if h.ManualHold {
		t.Level = 3
		t.SkipWindow = 0
		t.RemainSec = -1
		return t
	}
	// 长期不可用：跳过直到长期窗口过期（之后允许再次探测）。
	if h.LongDown {
		elapsed := now.Sub(h.LongDownAt)
		if elapsed < xptxBackoffLong {
			t.Level = 3
			t.SkipWindow = xptxBackoffLong
			t.RemainSec = int((xptxBackoffLong - elapsed).Seconds())
			return t
		}
	}

	fails := h.Fails
	if h.StageFails > fails {
		fails = h.StageFails
	}
	if fails >= xptxLongFailThreshold {
		t.Level = 3
		t.SkipWindow = xptxBackoffLong
		t.RemainSec = int((xptxBackoffLong - now.Sub(h.LastFail)).Seconds())
		return t
	}
	if fails >= xptxTier2FailThreshold {
		t.Level = 2
		t.SkipWindow = xptxBackoffTier2
		t.RemainSec = int((xptxBackoffTier2 - now.Sub(h.LastFail)).Seconds())
		return t
	}
	if fails >= xptxTier1FailThreshold {
		t.Level = 1
		t.SkipWindow = xptxBackoffTier1
		t.RemainSec = int((xptxBackoffTier1 - now.Sub(h.LastFail)).Seconds())
		return t
	}
	return t
}

// siteHealthSkip 判断是否应跳过该源，并返回剩余秒数（<=0 表示不跳过，-1 表示永久跳过）。
func siteHealthSkip(h *xptxSiteHealth, now time.Time) (bool, int) {
	t := siteHealthTier(h, now)
	if t.Level == 0 {
		return false, 0
	}
	if t.ManualHold {
		return true, -1
	}
	if t.RemainSec > 0 {
		return true, t.RemainSec
	}
	return false, 0
}

// recordSiteStage 记录某层级（可搜/可解/可播）的成功或失败。
func (a *App) recordSiteStage(key, stage string, ok bool) {
	now := time.Now()
	a.xptx.mu.Lock()
	defer a.xptx.mu.Unlock()
	if a.xptx.health == nil {
		a.xptx.health = map[string]*xptxSiteHealth{}
	}
	h := a.xptx.health[key]
	if h == nil {
		h = &xptxSiteHealth{}
		a.xptx.health[key] = h
	}
	if h.ManualHold {
		return // 手动熔断期间不接受自动恢复
	}
	if ok {
		h.Fails = 0
		h.StageFails = 0
		h.LastOK = now
		h.Stage = stage
		h.LongDown = false
		h.Blocked = false
	} else {
		h.Fails++
		h.StageFails++
		h.LastFail = now
		h.Stage = stage
		if h.Fails >= 2 {
			h.Blocked = true
		}
		if h.Fails >= xptxLongFailThreshold {
			h.LongDown = true
			h.LongDownAt = now
		}
	}
}

// registerHealthAPI 注册健康度治理接口（列表复用 /api/sites 的 health 字段，
// 这里注册熔断控制与集中健康列表）。
func (a *App) registerHealthAPI(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/health/sites", a.handleSiteHealthList)
	mux.HandleFunc("POST /api/health/sites/hold", a.handleSiteHealthHold)
	mux.HandleFunc("POST /api/health/sites/release", a.handleSiteHealthRelease)
}

func (a *App) handleSiteHealthList(w http.ResponseWriter, r *http.Request) {
	now := time.Now()
	items := []siteHealthView{}
	a.xptx.mu.RLock()
	for key, h := range a.xptx.health {
		tier := siteHealthTier(h, now)
		skip, remain := siteHealthSkip(h, now)
		v := siteHealthView{
			Key: key, Fails: h.Fails, TotalOK: h.TotalOK, TotalFail: h.TotalFail,
			Blocked: h.Blocked, Skipped: skip, SkipRemainSec: remain,
			Stage: tier.Stage, Level: tier.Level,
			LongDown: tier.LongDown, ManualHold: tier.ManualHold,
		}
		if !h.LastOK.IsZero() {
			v.LastOK = h.LastOK.Format(time.RFC3339)
		}
		if !h.LastFail.IsZero() {
			v.LastFail = h.LastFail.Format(time.RFC3339)
		}
		items = append(items, v)
	}
	a.xptx.mu.RUnlock()
	writeJSON(w, 200, map[string]any{"sites": items, "count": len(items)})
}

func (a *App) handleSiteHealthHold(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Key string `json:"key"`
	}
	if err := decodeJSONBody(r, &body, 1<<16); err != nil {
		writeErr(w, 400, "请求格式错误")
		return
	}
	key := strings.TrimSpace(body.Key)
	if key == "" {
		writeErr(w, 400, "缺少 key")
		return
	}
	a.xptx.mu.Lock()
	if a.xptx.health == nil {
		a.xptx.health = map[string]*xptxSiteHealth{}
	}
	h := a.xptx.health[key]
	if h == nil {
		h = &xptxSiteHealth{}
		a.xptx.health[key] = h
	}
	h.ManualHold = true
	h.LongDown = true
	h.LongDownAt = time.Now()
	a.xptx.mu.Unlock()
	writeJSON(w, 200, map[string]any{"ok": true, "key": key, "manualHold": true})
}

func (a *App) handleSiteHealthRelease(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Key string `json:"key"`
	}
	if err := decodeJSONBody(r, &body, 1<<16); err != nil {
		writeErr(w, 400, "请求格式错误")
		return
	}
	key := strings.TrimSpace(body.Key)
	if key == "" {
		writeErr(w, 400, "缺少 key")
		return
	}
	a.xptx.mu.Lock()
	if h := a.xptx.health[key]; h != nil {
		h.ManualHold = false
		h.LongDown = false
		h.Fails = 0
		h.StageFails = 0
		h.Blocked = false
	}
	a.xptx.mu.Unlock()
	writeJSON(w, 200, map[string]any{"ok": true, "key": key, "manualHold": false})
}
