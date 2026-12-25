package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

func defaultTaskItems() []TaskItem {
	return []TaskItem{
		{
			ID: "clean-dynamic", Name: "清理过期聚合影片", IntervalMin: 360, Enabled: true,
			Description: "删除超过保留天数未刷新的「搜片对比」聚合影片，以及对应的失效源和播放进度",
		},
		{
			ID: "clean-history", Name: "清理过期观看历史", IntervalMin: 720, Enabled: true,
			Description: "删除超过保留天数未更新的观看进度记录（含继续观看）",
		},
		{
			ID: "reload-skills", Name: "重载资源 Skills", IntervalMin: 180, Enabled: true,
			Description: "从 skills 目录重新读取全部资源 Skills，更新源站配置",
		},
		{
			ID: "reset-health", Name: "重置源站健康状态", IntervalMin: 120, Enabled: false,
			Description: "清空搜索缓存与源站失败熔断计数，让此前被跳过的源站重新参与搜索",
		},
		{
			ID: "check-follows", Name: "检查追更更新", IntervalMin: 60, Enabled: true,
			Description: "重新检索已追更的影片（含聚合影片），发现集数/集名更新时记录提醒并推送 Webhook 通知",
		},
		{
			ID: "backup-auto", Name: "自动备份数据", IntervalMin: 1440, Enabled: true,
			Description: "把核心数据、观看进度、AI 记录、用户数据与 Skills 打包备份到 backups/ 目录（保留最近 7 份）",
		},
		{
			ID: "refresh-live-epg", Name: "刷新直播节目单", IntervalMin: 60, Enabled: true,
			Description: "只刷新已配置的 XMLTV 节目单，失败时保留上次成功数据，不重载点播源站",
		},
		{
			ID: "refresh-skills", Name: "刷新远程订阅", IntervalMin: 360, Enabled: false,
			Description: "重新加载 Skills（含 XPTX 远程订阅与直播源），检查配置版本变化",
		},
	}
}

func ensureTaskConfig(c *TaskConfig) {
	defaults := defaultTaskItems()
	if len(c.Items) == 0 {
		c.Enabled = true
		if c.CleanDynamicDays == 0 {
			c.CleanDynamicDays = 14
		}
		if c.CleanHistoryDays == 0 {
			c.CleanHistoryDays = 180
		}
		c.Items = defaults
		return
	}
	if c.CleanDynamicDays < 0 {
		c.CleanDynamicDays = 0
	}
	if c.CleanHistoryDays < 0 {
		c.CleanHistoryDays = 0
	}
	byID := make(map[string]TaskItem, len(defaults))
	for _, d := range defaults {
		byID[d.ID] = d
	}
	seen := map[string]bool{}
	merged := make([]TaskItem, 0, len(c.Items)+len(defaults))
	for _, it := range c.Items {
		it.ID = strings.TrimSpace(it.ID)
		if it.ID == "" || seen[it.ID] {
			continue
		}
		seen[it.ID] = true
		if d, ok := byID[it.ID]; ok {
			if strings.TrimSpace(it.Name) == "" {
				it.Name = d.Name
			}
			if strings.TrimSpace(it.Description) == "" {
				it.Description = d.Description
			}
		}
		if it.IntervalMin < 1 {
			it.IntervalMin = 60
		}
		if it.IntervalMin > 10080 {
			it.IntervalMin = 10080
		}
		merged = append(merged, it)
	}
	for _, d := range defaults {
		if !seen[d.ID] {
			merged = append(merged, d)
		}
	}
	c.Items = merged
}

func taskLastRun(it TaskItem) time.Time {
	if strings.TrimSpace(it.LastRunAt) == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339, it.LastRunAt)
	if err != nil {
		return time.Time{}
	}
	return t
}

func (a *App) taskIsRunning(id string) bool {
	a.taskMu.Lock()
	defer a.taskMu.Unlock()
	return a.taskRunning[id]
}

func (a *App) taskView() map[string]any {
	cfg := a.db.GetTasks()
	a.taskMu.Lock()
	running := make([]string, 0, len(a.taskRunning))
	for id, on := range a.taskRunning {
		if on {
			running = append(running, id)
		}
	}
	a.taskMu.Unlock()
	return map[string]any{
		"config":     cfg,
		"running":    running,
		"serverTime": time.Now().Format(time.RFC3339),
	}
}

// Lifecycle admission shares taskMu with stopBackground, so no Add can race
// the shutdown Wait once cancellation has closed admission.
func (a *App) lifecycleContext() context.Context {
	if a.ctx != nil {
		return a.ctx
	}
	return context.Background()
}

func (a *App) beginBackground() bool {
	a.taskMu.Lock()
	defer a.taskMu.Unlock()
	if a.lifecycleContext().Err() != nil {
		return false
	}
	a.background.Add(1)
	return true
}

func (a *App) stopBackground() {
	a.taskMu.Lock()
	if a.cancel != nil {
		a.cancel()
	}
	a.taskMu.Unlock()
	a.background.Wait()
}

// runTask executes a maintenance task by ID and records its result.
func (a *App) runTask(id string) TaskItem {
	return a.runTaskContext(a.lifecycleContext(), id)
}

func (a *App) runTaskContext(parent context.Context, id string) TaskItem {
	id = strings.TrimSpace(id)
	cfg := a.db.GetTasks()
	var item *TaskItem
	for i := range cfg.Items {
		if cfg.Items[i].ID == id {
			cp := cfg.Items[i]
			item = &cp
			break
		}
	}
	if item == nil {
		return TaskItem{ID: id, Name: id, LastOK: false, LastMessage: "任务不存在"}
	}
	a.taskMu.Lock()
	if a.taskRunning == nil {
		a.taskRunning = map[string]bool{}
	}
	if a.taskRunning[id] {
		a.taskMu.Unlock()
		return *item
	}
	a.taskRunning[id] = true
	a.taskMu.Unlock()
	defer func() {
		a.taskMu.Lock()
		delete(a.taskRunning, id)
		a.taskMu.Unlock()
	}()

	if !a.beginBackground() {
		item.LastOK, item.LastMessage = false, "应用正在退出"
		return *item
	}
	defer a.background.Done()
	ctx, cancel := context.WithTimeout(parent, 5*time.Minute)
	stop := context.AfterFunc(a.lifecycleContext(), cancel)
	defer stop()
	defer cancel()
	now := time.Now()
	ok, msg := a.executeTask(ctx, id, cfg, now)
	if err := ctx.Err(); err != nil {
		ok, msg = false, "任务已取消或超时："+err.Error()
	}
	if msg == "" {
		if ok {
			msg = "执行完成"
		} else {
			msg = "执行失败"
		}
	}
	if len([]rune(msg)) > 240 {
		msg = string([]rune(msg)[:240]) + "…"
	}
	var updated TaskItem
	found := false
	a.db.UpdateTasks(func(c *TaskConfig) {
		for i := range c.Items {
			if c.Items[i].ID != id {
				continue
			}
			c.Items[i].LastRunAt = now.Format(time.RFC3339)
			c.Items[i].LastOK = ok
			c.Items[i].LastMessage = msg
			c.Items[i].Runs++
			updated = c.Items[i]
			found = true
			break
		}
	})
	if !found {
		updated = *item
	}
	log.Printf("task %s ok=%v: %s", id, ok, msg)
	return updated
}

func (a *App) executeTask(ctx context.Context, id string, cfg TaskConfig, now time.Time) (bool, string) {
	if err := ctx.Err(); err != nil {
		return false, err.Error()
	}
	switch id {
	case "clean-dynamic":
		if cfg.CleanDynamicDays <= 0 {
			return true, "未设置保留天数（0 天），已跳过清理"
		}
		cutoff := now.AddDate(0, 0, -cfg.CleanDynamicDays)
		titles, sources, progress := a.db.CleanupDynamicTitles(cutoff)
		return true, fmt.Sprintf("保留 %d 天内：清理过期聚合影片 %d 部、失效源 %d 个、相关进度 %d 条", cfg.CleanDynamicDays, titles, sources, progress)
	case "clean-history":
		if cfg.CleanHistoryDays <= 0 {
			return true, "未设置保留天数（0 天），已跳过清理"
		}
		cutoff := now.AddDate(0, 0, -cfg.CleanHistoryDays)
		removed := a.db.CleanupProgress(cutoff)
		return true, fmt.Sprintf("保留 %d 天内：清理过期观看记录 %d 条", cfg.CleanHistoryDays, removed)
	case "reload-skills":
		if err := a.loadSkillsContext(ctx); err != nil {
			return false, "重载失败：" + err.Error()
		}
		t, s, k := a.db.Counts()
		return true, fmt.Sprintf("已重新加载 Skills：当前片库 %d 部、资源 %d 个、Skills %d 个", t, s, k)
	case "reset-health":
		a.xptx.mu.Lock()
		a.xptx.health = map[string]*xptxSiteHealth{}
		a.xptx.searchCache = map[string]*xptxSearchCacheEntry{}
		a.xptx.mu.Unlock()
		return true, "已重置源站健康状态与搜索缓存"
	case "check-follows":
		updated, checked := a.checkFollows(ctx)
		if updated > 0 {
			return true, fmt.Sprintf("检查 %d 条追更，发现 %d 部影片更新", checked, updated)
		}
		return true, fmt.Sprintf("检查 %d 条追更，暂无新集", checked)
	case "backup-auto":
		path, err := a.saveSafetyBackup("auto")
		if err != nil {
			return false, "自动备份失败：" + err.Error()
		}
		a.pruneBackups(7)
		return true, "已生成自动备份 " + filepath.Base(path)
	case "refresh-live-epg":
		if !a.db.FeatureOn("live") {
			return true, "直播功能已关闭，跳过刷新"
		}
		refreshed, issues := a.refreshLiveEpg(ctx)
		if len(issues) > 0 {
			return false, fmt.Sprintf("已刷新 %d 个节目单，%d 个失败：%s", refreshed, len(issues), issues[0]["error"])
		}
		return true, fmt.Sprintf("已刷新 %d 个节目单", refreshed)
	case "refresh-skills":
		if err := a.loadSkillsContext(ctx); err != nil {
			return false, "刷新失败：" + err.Error()
		}
		t, s, k := a.db.Counts()
		return true, fmt.Sprintf("已刷新远程订阅：片库 %d 部、资源 %d 个、Skills %d 个", t, s, k)
	default:
		return false, "未知任务：" + id
	}
}

// pruneBackups keeps only the newest n zip files in backups/.
func (a *App) pruneBackups(keep int) {
	dir := filepath.Join(a.root, "backups")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type fi struct {
		name string
		mod  time.Time
	}
	var zips []fi
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".zip") {
			if info, err := e.Info(); err == nil {
				zips = append(zips, fi{name: e.Name(), mod: info.ModTime()})
			}
		}
	}
	sort.Slice(zips, func(i, j int) bool { return zips[i].mod.After(zips[j].mod) })
	for i := keep; i < len(zips); i++ {
		_ = os.Remove(filepath.Join(dir, zips[i].name))
	}
}

// startScheduler periodically runs due maintenance tasks in the background.
func (a *App) startScheduler() {
	if !a.beginBackground() {
		return
	}
	go func() {
		defer a.background.Done()
		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()
		workers := make(chan struct{}, 4)
		for {
			select {
			case <-a.lifecycleContext().Done():
				return
			case now := <-ticker.C:
				if a.gw != nil {
					a.gw.cleanupSessions(now)
				}
				cfg := a.db.GetTasks()
				if !cfg.Enabled {
					continue
				}
				for _, it := range cfg.Items {
					if !it.Enabled || a.taskIsRunning(it.ID) {
						continue
					}
					last := taskLastRun(it)
					if !last.IsZero() && now.Sub(last) < time.Duration(it.IntervalMin)*time.Minute {
						continue
					}
					select {
					case workers <- struct{}{}:
					default:
						continue
					}
					if !a.beginBackground() {
						<-workers
						return
					}
					go func(id string) {
						defer a.background.Done()
						defer func() {
							<-workers
							if rec := recover(); rec != nil {
								log.Printf("scheduler task panic: %v", rec)
							}
						}()
						// The main HTTP middleware holds this lock exclusively for restore.
						a.maintenanceMu.RLock()
						defer a.maintenanceMu.RUnlock()
						a.runTask(id)
					}(it.ID)
				}
			}
		}
	}()
}

func (a *App) handleTasksGet(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, a.taskView())
}

func (a *App) handleTasksSave(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Enabled          *bool `json:"enabled"`
		CleanDynamicDays *int  `json:"cleanDynamicDays"`
		CleanHistoryDays *int  `json:"cleanHistoryDays"`
		Items            []struct {
			ID          string `json:"id"`
			Enabled     *bool  `json:"enabled"`
			IntervalMin *int   `json:"intervalMin"`
		} `json:"items"`
	}
	if err := readJSON(r, &body, 1<<20); err != nil {
		writeErr(w, 400, "请求格式错误")
		return
	}
	a.db.UpdateTasks(func(c *TaskConfig) {
		if body.Enabled != nil {
			c.Enabled = *body.Enabled
		}
		if body.CleanDynamicDays != nil {
			d := *body.CleanDynamicDays
			if d < 0 {
				d = 0
			}
			if d > 3650 {
				d = 3650
			}
			c.CleanDynamicDays = d
		}
		if body.CleanHistoryDays != nil {
			d := *body.CleanHistoryDays
			if d < 0 {
				d = 0
			}
			if d > 3650 {
				d = 3650
			}
			c.CleanHistoryDays = d
		}
		for _, in := range body.Items {
			for i := range c.Items {
				if c.Items[i].ID != in.ID {
					continue
				}
				if in.Enabled != nil {
					c.Items[i].Enabled = *in.Enabled
				}
				if in.IntervalMin != nil {
					m := *in.IntervalMin
					if m < 1 {
						m = 1
					}
					if m > 10080 {
						m = 10080
					}
					c.Items[i].IntervalMin = m
				}
			}
		}
	})
	writeJSON(w, 200, a.taskView())
}

func (a *App) handleTasksRun(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ID string `json:"id"`
	}
	if err := readJSON(r, &body, 1<<20); err != nil {
		writeErr(w, 400, "请求格式错误")
		return
	}
	id := strings.TrimSpace(body.ID)
	if id != "" {
		item := a.runTaskContext(r.Context(), id)
		if item.LastMessage == "任务不存在" {
			writeErr(w, 404, "任务不存在")
			return
		}
		writeJSON(w, 200, map[string]any{"ok": item.LastOK, "item": item, "view": a.taskView()})
		return
	}
	cfg := a.db.GetTasks()
	results := make([]TaskItem, 0, len(cfg.Items))
	for _, it := range cfg.Items {
		if it.Enabled {
			results = append(results, a.runTaskContext(r.Context(), it.ID))
		}
	}
	writeJSON(w, 200, map[string]any{"ok": true, "results": results, "view": a.taskView()})
}
