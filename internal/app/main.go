package app

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

//go:embed web
var webFS embed.FS

//go:embed default_skills/*.json
var defaultSkillsFS embed.FS

const appVersion = "1.5.69"

type App struct {
	root          string
	mediaDir      string
	skillsDir     string
	db            *DB
	gw            *Gateway
	ai            *AI
	xptx          *XptxState
	live          *LiveState
	tv            *TVState
	dl            *DownloadManager
	quarkMu       sync.Mutex
	quarks        map[string]*quarkState
	dramaMu       sync.Mutex
	dramaSvc      *dramaService
	vipMu         sync.Mutex
	vipSvc        *vipService
	taskMu        sync.Mutex
	taskRunning   map[string]bool
	limiter       loginLimiter
	streamMu      sync.Mutex
	streamActive  int
	streamLimit   int
	ctx           context.Context
	cancel        context.CancelFunc
	background    sync.WaitGroup
	skillsMu      sync.Mutex
	maintenanceMu sync.RWMutex
	hotMu         sync.Mutex
	hotCache      *hotCacheState
	hotRefreshing bool
	hotGen        uint64
}

// Main 是命令行入口：解析 flag 后运行服务，失败时直接退出。
func Main() {
	addr := flag.String("addr", ":8787", "listen address")
	root := flag.String("root", ".", "data root directory (store.json, media/, skills/)")
	flag.Parse()
	if err := Run(*addr, *root); err != nil {
		log.Fatal(err)
	}
}

// Run 启动服务并阻塞直到退出。供 main 包与测试调用。
func Run(addr, root string) error {
	return run(addr, root)
}

// Version 返回当前版本号。
func Version() string {
	return appVersion
}

func run(addr, root string) error {
	setupLogCapture()
	abs, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	appCtx, cancelApp := context.WithCancel(ctx)
	defer cancelApp()
	app := &App{
		root: abs, mediaDir: filepath.Join(abs, "media"), skillsDir: filepath.Join(abs, "skills"),
		ctx: appCtx, cancel: cancelApp,
	}
	for _, d := range []string{app.mediaDir, app.skillsDir} {
		if err := os.MkdirAll(d, 0755); err != nil {
			return err
		}
	}
	app.seedDefaultSkills()
	db, err := OpenDB(filepath.Join(abs, "store.json"))
	if err != nil {
		return err
	}
	app.db = db
	defer db.Close()
	app.resetStreamLimiter(app.db.GetSecurity())
	app.gw = NewGateway(app)
	app.quarks = map[string]*quarkState{}
	app.migrateLegacyQuarkSession()
	app.ai = NewAI(app)
	app.xptx = newXptxState()
	app.live = newLiveState()
	app.tv = newTVState()
	app.dl = newDownloadManager(app)
	if err := app.ensureXptxRuntime(); err != nil {
		log.Printf("xptx runtime: %v", err)
	}
	if err := app.LoadSkills(); err != nil {
		log.Printf("load skills: %v", err)
	}
	app.taskRunning = map[string]bool{}
	app.startScheduler()
	app.dl.resumePending()
	app.maybeHotRefresh()

	mux := http.NewServeMux()
	app.registerAPI(mux)
	mux.Handle("/g/", app.gw)

	sub, err := fs.Sub(webFS, "web")
	if err != nil {
		return err
	}
	indexHTML, _ := fs.ReadFile(sub, "index.html")
	mux.HandleFunc("/", staticHandler(sub, indexHTML))

	srv := &http.Server{
		Addr:              addr,
		Handler:           app.logMiddleware(app.persistenceMiddleware(app.securityMiddleware(app.featureMiddleware(mux)))),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       90 * time.Second,
		MaxHeaderBytes:    1 << 20,
		BaseContext:       func(net.Listener) context.Context { return appCtx },
	}
	t, s, k := db.Counts()
	log.Printf("QQTV %s listening on %s root=%s titles=%d sources=%d skills=%d", appVersion, addr, abs, t, s, k)
	errCh := make(chan error, 1)
	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()
	var serveErr error
	select {
	case serveErr = <-errCh:
	case <-ctx.Done():
		log.Printf("shutting down...")
	}
	app.taskMu.Lock()
	cancelApp()
	app.taskMu.Unlock()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		_ = srv.Close()
	}
	done := make(chan struct{})
	go func() { app.background.Wait(); close(done) }()
	select {
	case <-done:
	case <-shutdownCtx.Done():
		return fmt.Errorf("background shutdown: %w", shutdownCtx.Err())
	}
	if err := app.db.Save(); err != nil {
		return err
	}
	if serveErr != nil {
		return serveErr
	}
	log.Printf("QQTV stopped cleanly")
	return nil
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (sw *statusWriter) WriteHeader(code int) {
	sw.status = code
	sw.ResponseWriter.WriteHeader(code)
}

func (sw *statusWriter) Unwrap() http.ResponseWriter { return sw.ResponseWriter }

func (sw *statusWriter) Flush() {
	if f, ok := sw.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (a *App) logMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		metrics.httpTotal.Add(1)
		if strings.HasPrefix(r.URL.Path, "/g/") {
			metrics.gatewayReqs.Add(1)
		}
		sw := &statusWriter{ResponseWriter: w, status: 200}
		next.ServeHTTP(sw, r)
		if strings.HasPrefix(r.URL.Path, "/g/") && sw.status < 400 {
			return
		}
		log.Printf("%s %s -> %d (%s)", r.Method, r.URL.Path, sw.status, time.Since(start).Round(time.Millisecond))
	})
}

type persistenceWriter struct {
	http.ResponseWriter
	db        *DB
	immediate bool
}

func (w *persistenceWriter) FlushPersistence() error {
	if w.immediate {
		return w.db.FlushPersistence()
	}
	return w.db.PersistenceError()
}

func (w *persistenceWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (a *App) persistenceMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/") && r.URL.Path != "/metrics" {
			next.ServeHTTP(w, r)
			return
		}
		if r.URL.Path == "/api/restore" && r.Method == http.MethodPost {
			a.maintenanceMu.Lock()
			defer a.maintenanceMu.Unlock()
			if err := a.db.FlushPersistence(); err != nil {
				writeErr(w, 500, "数据落盘失败，不能开始恢复")
				return
			}
		} else {
			a.maintenanceMu.RLock()
			defer a.maintenanceMu.RUnlock()
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions {
			w = &persistenceWriter{ResponseWriter: w, db: a.db, immediate: r.URL.Path != "/api/history"}
		}
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	if code >= 200 && code < 300 {
		if pw, ok := w.(interface{ FlushPersistence() error }); ok {
			if err := pw.FlushPersistence(); err != nil {
				log.Printf("persist response: %v", err)
				code, v = 500, map[string]any{"error": "数据保存失败，请检查存储空间和目录权限"}
				w.Header().Del("Set-Cookie")
			}
		}
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]any{"error": msg})
}

func readJSON(r *http.Request, v any, limit int64) error {
	defer r.Body.Close()
	b, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil {
		return err
	}
	if int64(len(b)) > limit {
		return fmt.Errorf("请求内容超过大小限制")
	}
	return json.Unmarshal(b, v)
}

func deviceID(r *http.Request) string {
	if d := r.URL.Query().Get("deviceId"); d != "" {
		return sanitizeDevice(d)
	}
	if d := r.Header.Get("X-Device-Id"); d != "" {
		return sanitizeDevice(d)
	}
	return ""
}

var deviceRe = regexp.MustCompile(`[^a-zA-Z0-9_-]`)

func sanitizeDevice(d string) string {
	d = deviceRe.ReplaceAllString(d, "")
	if len(d) > 64 {
		d = d[:64]
	}
	return d
}

type catalogSource struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Kind        string `json:"kind"`
	Quality     string `json:"quality,omitempty"`
	BitrateKbps int    `json:"bitrateKbps,omitempty"`
}

type catalogItem struct {
	*Title
	Sources       []catalogSource `json:"sources"`
	SourceCount   int             `json:"sourceCount"`
	EpisodeCount  int             `json:"episodeCount,omitempty"`
	LatestEpisode string          `json:"latestEpisode,omitempty"`
	Progress      *Progress       `json:"progress"`
}

func (a *App) registerAPI(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, r *http.Request) {
		t, s, k := a.db.Counts()
		writeJSON(w, 200, map[string]any{"ok": true, "version": appVersion, "time": time.Now().Format(time.RFC3339), "titles": t, "sources": s, "skills": k})
	})
	mux.HandleFunc("GET /api/monitor", a.handleMonitor)
	a.registerHealthAPI(mux)
	a.registerSpeedTestAPI(mux)
	a.registerStatsAPI(mux)
	a.registerThumbnailAPI(mux)

	mux.HandleFunc("GET /api/catalog", func(w http.ResponseWriter, r *http.Request) {
		dev := a.scopedDeviceID(r, "")
		// 家长控制：读取当前账号的评分上限与内容分级上限（0/空 = 不限制）。
		maxRating := 0.0
		maxContentRating := ""
		if p, ok := a.requestPrincipal(r); ok && p.ParentalLock {
			if p.MaxRating > 0 {
				maxRating = p.MaxRating
			}
			if p.MaxContentRating != "" {
				maxContentRating = p.MaxContentRating
			}
		}
		qs := r.URL.Query()
		q := strings.TrimSpace(qs.Get("q"))
		genre := strings.TrimSpace(qs.Get("genre"))
		region := strings.TrimSpace(qs.Get("region"))
		yearStr := strings.TrimSpace(qs.Get("year"))
		minRating := 0.0
		if s := qs.Get("minRating"); s != "" {
			_, _ = fmt.Sscanf(s, "%f", &minRating)
		}
		sortBy := strings.TrimSpace(qs.Get("sort"))
		titles := a.db.TitlesSorted()
		items := make([]catalogItem, 0, len(titles))
		for _, t := range titles {
			if maxRating > 0 && t.Rating > maxRating {
				continue
			}
			if maxContentRating != "" {
				if meta := a.db.GetMetaInfo(t.ID); meta != nil && meta.ContentRating != "" && !contentAllowed(meta.ContentRating, maxContentRating) {
					continue
				}
			}
			if yearStr != "" && strconv.Itoa(t.Year) != yearStr {
				continue
			}
			if minRating > 0 && t.Rating < minRating {
				continue
			}
			if genre != "" {
				found := false
				for _, g := range t.Genres {
					if strings.EqualFold(g, genre) {
						found = true
						break
					}
				}
				if !found {
					continue
				}
			}
			if region != "" {
				found := false
				for _, rg := range t.Regions {
					if strings.EqualFold(rg, region) {
						found = true
						break
					}
				}
				if !found {
					continue
				}
			}
			if q != "" && !fuzzyTitleMatch(t, a.db.GetMetaInfo(t.ID), q) {
				continue
			}
			srcs := a.db.SourcesForTitle(t.ID)
			cs := make([]catalogSource, 0, len(srcs))
			maxEp, latestEp := 0, ""
			for _, s := range srcs {
				if !s.Enabled || !s.InSkill {
					continue
				}
				cs = append(cs, catalogSource{ID: s.ID, Label: s.Label, Kind: s.Kind, Quality: s.Quality, BitrateKbps: s.BitrateKbps})
				if n := len(s.Episodes); n >= maxEp {
					maxEp = n
					if n > 0 {
						latestEp = s.Episodes[n-1].Name
					}
				}
			}
			var p *Progress
			if dev != "" {
				p = a.db.GetProgress(dev, t.ID)
			}
			items = append(items, catalogItem{Title: t, Sources: cs, SourceCount: len(cs), EpisodeCount: maxEp, LatestEpisode: latestEp, Progress: p})
		}
		switch sortBy {
		case "rating":
			sort.SliceStable(items, func(i, j int) bool { return items[i].Title.Rating > items[j].Title.Rating })
		case "year":
			sort.SliceStable(items, func(i, j int) bool { return items[i].Title.Year > items[j].Title.Year })
		case "title":
			sort.SliceStable(items, func(i, j int) bool { return items[i].Title.Title < items[j].Title.Title })
		}
		writeJSON(w, 200, map[string]any{
			"aiConfigured": aiConfigured(a.db.GetAIConfig()),
			"titles":       items,
		})
	})

	mux.HandleFunc("GET /api/titles/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		t := a.db.GetTitle(id)
		if t == nil {
			writeErr(w, 404, "影片不存在")
			return
		}
		srcs := a.db.SourcesForTitle(id)
		visible := make([]*Source, 0, len(srcs))
		for _, s := range srcs {
			if s.InSkill {
				if s.PageURL == "" && s.SiteKey != "" {
					if _, site, ok := a.findXptxSite(s.SiteKey); ok {
						s.PageURL = xptxSourcePageURL(site, "")
					}
				}
				visible = append(visible, s)
			}
		}
		dev := a.scopedDeviceID(r, "")
		var p *Progress
		meta := a.db.GetMetaInfo(id)
		var mark *SkipMark
		favorite := false
		following := false
		autoCache := false
		var follow *Follow
		if dev != "" {
			p = a.db.GetProgress(dev, id)
			mark = a.db.GetMark(dev, id)
			favorite = a.isFavorite(dev, id)
			follow = a.db.GetFollow(dev, id)
			following = follow != nil
			autoCache = follow != nil && follow.AutoCache
		}
		episodeUpdatedAt := ""
		var latestUpdate time.Time
		if t != nil {
			latestUpdate = t.UpdatedAt
		}
		if follow != nil && follow.LastUpdateAt.After(latestUpdate) {
			latestUpdate = follow.LastUpdateAt
		}
		if !latestUpdate.IsZero() {
			episodeUpdatedAt = latestUpdate.Format(time.RFC3339)
		}
		enrichPending := false
		if meta == nil {
			mc := a.db.GetMetaConfig()
			if strings.TrimSpace(mc.TMDBKey) != "" && (mc.AutoEnrich == nil || *mc.AutoEnrich) && a.beginBackground() {
				enrichPending = true
				go func(tid string) {
					defer a.background.Done()
					ctx, cancel := context.WithTimeout(a.lifecycleContext(), 30*time.Second)
					defer cancel()
					a.maintenanceMu.RLock()
					defer a.maintenanceMu.RUnlock()
					if ctx.Err() == nil {
						_, _, _ = a.enrichTitle(ctx, tid, false)
					}
				}(id)
			}
		}
		pending := a.kickServerProbes(id)
		writeJSON(w, 200, map[string]any{
			"title":            t,
			"sources":          visible,
			"progress":         p,
			"mark":             mark,
			"favorite":         favorite,
			"following":        following,
			"autoCache":        autoCache,
			"episodeUpdatedAt": episodeUpdatedAt,
			"subtitles":        a.db.SubtitlesFor(id),
			"meta":             meta,
			"aiConfigured":     aiConfigured(a.db.GetAIConfig()),
			"refreshPending":   pending,
			"enrichPending":    enrichPending,
		})
	})

	mux.HandleFunc("POST /api/sessions", a.handleCreateSessions)

	mux.HandleFunc("POST /api/history", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			DeviceID     string  `json:"deviceId"`
			TitleID      string  `json:"titleId"`
			SourceID     string  `json:"sourceId"`
			PositionSec  float64 `json:"positionSec"`
			DurationSec  float64 `json:"durationSec"`
			EpisodeIndex int     `json:"episodeIndex"`
			EpisodeName  string  `json:"episodeName"`
			EpisodeCount int     `json:"episodeCount"`
			Completed    bool    `json:"completed"`
		}
		if err := readJSON(r, &body, 1<<20); err != nil {
			writeErr(w, 400, "请求格式错误")
			return
		}
		dev := a.scopedDeviceIDFromBody(r, body.DeviceID)
		if dev == "" || body.TitleID == "" {
			writeErr(w, 400, "缺少 deviceId 或 titleId")
			return
		}
		if a.db.GetTitle(body.TitleID) == nil {
			writeErr(w, 404, "影片不存在")
			return
		}
		if body.PositionSec < 0 {
			body.PositionSec = 0
		}
		if body.DurationSec < 0 {
			body.DurationSec = 0
		}
		if body.Completed {
			body.PositionSec = body.DurationSec
		}
		epIdx := body.EpisodeIndex
		if epIdx < 0 {
			epIdx = 0
		}
		epCount := body.EpisodeCount
		if epCount < 0 {
			epCount = 0
		}
		if epCount > 0 && epIdx >= epCount {
			epIdx = epCount - 1
		}
		epName := strings.TrimSpace(body.EpisodeName)
		if len([]rune(epName)) > 80 {
			epName = string([]rune(epName)[:80])
		}
		a.db.UpsertProgress(Progress{
			DeviceID: dev, TitleID: body.TitleID, SourceID: body.SourceID,
			PositionSec: body.PositionSec, DurationSec: body.DurationSec, Completed: body.Completed,
			EpisodeIndex: epIdx, EpisodeName: epName, EpisodeCount: epCount,
		})
		writeJSON(w, 200, map[string]any{"ok": true})
	})

	mux.HandleFunc("GET /api/history", func(w http.ResponseWriter, r *http.Request) {
		dev := a.scopedDeviceID(r, "")
		if dev == "" {
			writeErr(w, 400, "缺少 deviceId")
			return
		}
		ps := a.db.ProgressForDevice(dev)
		type histItem struct {
			*Progress
			Title       string `json:"title"`
			Year        int    `json:"year,omitempty"`
			Poster      string `json:"poster,omitempty"`
			Dynamic     bool   `json:"dynamic,omitempty"`
			SourceLabel string `json:"sourceLabel,omitempty"`
			SourceCount int    `json:"sourceCount,omitempty"`
		}
		srcCountCache := map[string]int{}
		countSources := func(titleID string) int {
			if n, ok := srcCountCache[titleID]; ok {
				return n
			}
			n := 0
			for _, s := range a.db.SourcesForTitle(titleID) {
				if s.Enabled && s.InSkill {
					n++
				}
			}
			srcCountCache[titleID] = n
			return n
		}
		out := make([]histItem, 0, len(ps))
		for _, p := range ps {
			it := histItem{Progress: p}
			if t := a.db.GetTitle(p.TitleID); t != nil {
				it.Title = t.Title
				it.Year = t.Year
				it.Poster = t.Poster
				it.Dynamic = t.Dynamic
			}
			if s := a.db.GetSource(p.SourceID); s != nil {
				it.SourceLabel = s.Label
			}
			it.SourceCount = countSources(p.TitleID)
			out = append(out, it)
		}
		writeJSON(w, 200, map[string]any{"items": out})
	})

	mux.HandleFunc("GET /api/hot", a.handleHot)

	mux.HandleFunc("GET /api/tasks", a.handleTasksGet)
	mux.HandleFunc("POST /api/tasks", a.handleTasksSave)
	mux.HandleFunc("POST /api/tasks/run", a.handleTasksRun)

	mux.HandleFunc("DELETE /api/history/{titleId}", func(w http.ResponseWriter, r *http.Request) {
		dev := a.scopedDeviceID(r, "")
		if dev == "" {
			writeErr(w, 400, "缺少 deviceId")
			return
		}
		ok := a.db.DeleteProgress(dev, r.PathValue("titleId"))
		writeJSON(w, 200, map[string]any{"ok": ok})
	})

	mux.HandleFunc("POST /api/telemetry", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			DeviceID   string  `json:"deviceId"`
			TitleID    string  `json:"titleId"`
			SourceID   string  `json:"sourceId"`
			Stalls     int     `json:"stalls"`
			WatchedSec float64 `json:"watchedSec"`
			Ended      bool    `json:"ended"`
		}
		if err := readJSON(r, &body, 1<<20); err != nil {
			writeErr(w, 400, "请求格式错误")
			return
		}
		if body.SourceID != "" {
			stalls := body.Stalls
			if stalls < 0 {
				stalls = 0
			}
			a.db.RecordSessionStats(body.SourceID, stalls)
		}
		writeJSON(w, 200, map[string]any{"ok": true})
	})

	mux.HandleFunc("POST /api/probe/compare", func(w http.ResponseWriter, r *http.Request) {
		var body *struct {
			DeviceID          string        `json:"deviceId"`
			Results           []ProbeResult `json:"results"`
			TitleID           string        `json:"titleId"`
			Explain           bool          `json:"explain"`
			Strategy          string        `json:"strategy"`
			QualityPreference string        `json:"qualityPreference"`
		}
		if err := readJSON(r, &body, 1<<20); err != nil || body == nil {
			writeErr(w, 400, "请求格式错误")
			return
		}
		opts, err := normalizeRankOptions(RankOptions{
			Strategy: body.Strategy, QualityPreference: body.QualityPreference, TitleID: body.TitleID,
		})
		if err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		if len(body.Results) > maxProbeCompareResults {
			writeErr(w, 400, "results 最多 32 项")
			return
		}
		for _, res := range body.Results {
			if !validProbeResult(res) {
				writeErr(w, 400, "测速数值必须非负且在合理范围内")
				return
			}
		}
		ranking, bestID, summary := a.db.RankAndRecord(body.Results, opts)
		aiSummary := ""
		if body.Explain && aiConfigured(a.db.GetAIConfig()) && a.db.FeatureOn("ai") && a.db.FeatureOn("aiExplain") && len(ranking) > 0 {
			titleName := ""
			if t := a.db.GetTitle(body.TitleID); t != nil {
				titleName = t.Title
			}
			aiSummary = a.ai.ExplainRanking(r.Context(), titleName, ranking)
		}
		writeJSON(w, 200, map[string]any{
			"ranking":      ranking,
			"bestSourceId": bestID,
			"summary":      summary,
			"aiSummary":    aiSummary,
		})
	})

	mux.HandleFunc("GET /api/ai/usage", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{
			"usage":      a.db.GetAIUsage(),
			"sessions":   len(a.db.ListAISessions()),
			"configured": aiConfigured(a.db.GetAIConfig()),
		})
	})

	mux.HandleFunc("GET /api/ai/config", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, a.aiConfigView())
	})

	mux.HandleFunc("POST /api/ai/config", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			BaseURL  string `json:"baseUrl"`
			APIKey   string `json:"apiKey"`
			Model    string `json:"model"`
			ClearKey bool   `json:"clearKey"`
		}
		if err := readJSON(r, &body, 1<<20); err != nil {
			writeErr(w, 400, "请求格式错误")
			return
		}
		base := strings.TrimSpace(body.BaseURL)
		model := strings.TrimSpace(body.Model)
		if base != "" && !strings.HasPrefix(base, "http://") && !strings.HasPrefix(base, "https://") {
			writeErr(w, 400, "Base URL 必须以 http:// 或 https:// 开头")
			return
		}
		a.db.UpdateSettingsAI(func(c *AIConfig) {
			c.BaseURL = strings.TrimRight(base, "/")
			c.Model = model
			key := strings.TrimSpace(body.APIKey)
			if body.ClearKey {
				c.APIKey = ""
			} else if key != "" {
				c.APIKey = key
			}
			c.UpdatedAt = time.Now().Format(time.RFC3339)
			c.LastTest = ""
			c.LastTestOK = false
			c.LastTestAt = ""
		})
		writeJSON(w, 200, a.aiConfigView())
	})

	mux.HandleFunc("POST /api/ai/test", func(w http.ResponseWriter, r *http.Request) {
		cfg := a.db.GetAIConfig()
		if !aiConfigured(cfg) {
			writeJSON(w, 200, map[string]any{"ok": false, "error": "请先填写并保存 Base URL 与模型名"})
			return
		}
		reply, latency, err := a.ai.Test(r.Context(), cfg)
		now := time.Now().Format(time.RFC3339)
		if err != nil {
			a.db.UpdateSettingsAI(func(c *AIConfig) { c.LastTest = err.Error(); c.LastTestOK = false; c.LastTestAt = now })
			writeJSON(w, 200, map[string]any{"ok": false, "error": err.Error(), "latencyMs": latency.Milliseconds()})
			return
		}
		msg := fmt.Sprintf("连接成功，模型回复「%s」，耗时 %d ms", reply, latency.Milliseconds())
		a.db.UpdateSettingsAI(func(c *AIConfig) { c.LastTest = msg; c.LastTestOK = true; c.LastTestAt = now })
		writeJSON(w, 200, map[string]any{"ok": true, "message": msg, "reply": reply, "latencyMs": latency.Milliseconds()})
	})

	mux.HandleFunc("GET /api/skills", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"skills": a.db.SkillsList()})
	})

	mux.HandleFunc("POST /api/skills", func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		raw, err := io.ReadAll(io.LimitReader(r.Body, 2<<20))
		if err != nil {
			writeErr(w, 400, "读取失败")
			return
		}
		var sf SkillFile
		if err := json.Unmarshal(raw, &sf); err != nil {
			writeErr(w, 400, "JSON 解析失败: "+err.Error())
			return
		}
		if !skillIDRe.MatchString(sf.ID) {
			writeErr(w, 400, "skill id 不合法：只允许小写字母、数字、连字符，长度 2-41")
			return
		}
		if sf.Name == "" {
			writeErr(w, 400, "缺少 name")
			return
		}
		var pretty map[string]any
		if json.Unmarshal(raw, &pretty) == nil {
			if b, err := json.MarshalIndent(pretty, "", "  "); err == nil {
				raw = b
			}
		}
		path := filepath.Join(a.skillsDir, sf.ID+".json")
		if err := os.WriteFile(path, raw, 0644); err != nil {
			writeErr(w, 500, "写入失败: "+err.Error())
			return
		}
		if err := a.LoadSkills(); err != nil {
			writeErr(w, 500, "加载失败: "+err.Error())
			return
		}
		for _, info := range a.db.SkillsList() {
			if info.ID == sf.ID {
				writeJSON(w, 200, map[string]any{"ok": true, "skill": info})
				return
			}
		}
		writeJSON(w, 200, map[string]any{"ok": true})
	})

	mux.HandleFunc("DELETE /api/skills/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if !skillIDRe.MatchString(id) {
			writeErr(w, 404, "skill 不存在")
			return
		}
		if err := os.Remove(filepath.Join(a.skillsDir, id+".json")); err != nil {
			writeErr(w, 404, "skill 不存在")
			return
		}
		_ = a.LoadSkills()
		writeJSON(w, 200, map[string]any{"ok": true})
	})

	mux.HandleFunc("POST /api/skills/reload", func(w http.ResponseWriter, r *http.Request) {
		if err := a.loadSkillsContext(r.Context()); err != nil {
			writeErr(w, 500, "加载失败: "+err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "skills": a.db.SkillsList()})
	})

	mux.HandleFunc("GET /api/search", a.handleSearch)
	mux.HandleFunc("GET /api/search/suggest", a.handleSearchSuggest)
	mux.HandleFunc("POST /api/search/tracks", a.handleSearchTracks)
	mux.HandleFunc("POST /api/search/open", a.handleSearchOpen)
	mux.HandleFunc("GET /api/xptx/status", a.handleXptxStatus)
	mux.HandleFunc("POST /api/xptx/config", a.handleXptxConfig)

	// 夸克网盘
	mux.HandleFunc("/api/quark/status", a.handleQuarkStatus)
	mux.HandleFunc("/api/quark/qr/start", a.handleQuarkQRStart)
	mux.HandleFunc("/api/quark/qr/poll", a.handleQuarkQRPoll)
	mux.HandleFunc("/api/quark/cookie", a.handleQuarkCookie)
	mux.HandleFunc("/api/quark/logout", a.handleQuarkLogout)
	mux.HandleFunc("/api/quark/resources", a.handleQuarkResources)
	mux.HandleFunc("/api/quark/share/resolve", a.handleQuarkShareResolve)
	mux.HandleFunc("/api/quark/share/save", a.handleQuarkShareSave)
	mux.HandleFunc("/api/quark/files", a.handleQuarkFiles)
	mux.HandleFunc("/api/quark/folders", a.handleQuarkFolders)
	mux.HandleFunc("/api/quark/play", a.handleQuarkPlay)

	// 短剧
	mux.HandleFunc("GET /api/drama/categories", a.handleDramaCategories)
	mux.HandleFunc("GET /api/drama/list", a.handleDramaList)
	mux.HandleFunc("GET /api/drama/detail", a.handleDramaDetail)
	mux.HandleFunc("POST /api/drama/play", a.handleDramaPlay)
	mux.HandleFunc("GET /api/vip/config", a.handleVipConfigGet)
	mux.HandleFunc("POST /api/vip/config", a.handleVipConfigSave)
	mux.HandleFunc("POST /api/vip/config/reset", a.handleVipConfigReset)
	mux.HandleFunc("GET /api/vip/search", a.handleVipSearch)
	mux.HandleFunc("POST /api/vip/compare", a.handleVipCompare)
	mux.HandleFunc("POST /api/vip/resolve", a.handleVipResolve)

	// 访问控制
	mux.HandleFunc("GET /api/auth/status", a.handleAuthStatus)
	mux.HandleFunc("POST /api/auth/login", a.handleAuthLogin)
	mux.HandleFunc("POST /api/auth/setup", a.handleAuthSetup)
	mux.HandleFunc("POST /api/auth/signup", a.handleSignup)
	mux.HandleFunc("POST /api/auth/logout", a.handleAuthLogout)
	mux.HandleFunc("POST /api/auth/password", a.handleAuthPassword)
	mux.HandleFunc("/api/auth/token", a.handleAuthToken)
	mux.HandleFunc("/api/security", a.handleSecurityConfig)
	mux.HandleFunc("/api/users", a.handleUsers)
	mux.HandleFunc("/api/users/{username}", a.handleUserAccount)

	// 可观测性与运维
	mux.HandleFunc("GET /api/backup", a.handleBackup)
	mux.HandleFunc("POST /api/restore", a.handleRestore)
	mux.HandleFunc("GET /api/logs", a.handleLogs)
	mux.HandleFunc("/metrics", a.handleMetrics)
	mux.HandleFunc("/api/metrics", a.handleMetrics)
	mux.HandleFunc("/api/notify/config", a.handleNotifyConfig)
	mux.HandleFunc("/api/dns/config", a.handleDNSConfig)
	mux.HandleFunc("POST /api/dns/test", a.handleDNSTest)
	mux.HandleFunc("/api/playback/config", a.handlePlaybackConfig)
	mux.HandleFunc("/api/home/config", a.handleHomeConfig)

	// 站点管理
	mux.HandleFunc("GET /api/sites", a.handleSitesList)
	mux.HandleFunc("POST /api/sites/config", a.handleSiteConfig)
	mux.HandleFunc("POST /api/sites/ads-toggle", a.handleSiteAdsToggle)
	mux.HandleFunc("POST /api/sites/reset-health", a.handleSiteHealthReset)

	// 直播
	mux.HandleFunc("GET /api/live/channels", a.handleLiveChannels)
	mux.HandleFunc("GET /api/live/epg", a.handleLiveEpg)
	mux.HandleFunc("POST /api/live/session", a.handleLiveSession)
	mux.HandleFunc("POST /api/live/probe", a.handleLiveProbe)
	mux.HandleFunc("GET /api/live/guide", a.handleLiveGuide)
	mux.HandleFunc("POST /api/live/epg/refresh", a.handleLiveEpgRefresh)
	mux.HandleFunc("GET /api/live/preferences", a.handleLivePreferences)
	mux.HandleFunc("/api/live/favorites", a.handleLiveFavorites)
	mux.HandleFunc("/api/live/history", a.handleLiveHistory)

	// 收藏 / 追更 / 跳过标记 / 渐进搜索
	mux.HandleFunc("/api/favorites", a.handleFavorites)
	mux.HandleFunc("DELETE /api/favorites/{titleId}", a.handleFavorites)
	mux.HandleFunc("/api/playlists", a.handlePlaylists)
	mux.HandleFunc("PUT /api/playlists/{id}", a.handlePlaylistUpdate)
	mux.HandleFunc("DELETE /api/playlists/{id}", a.handlePlaylistDelete)
	mux.HandleFunc("POST /api/playlists/{id}/items", a.handlePlaylistItems)
	mux.HandleFunc("DELETE /api/playlists/{id}/items/{titleId}", a.handlePlaylistItems)
	mux.HandleFunc("POST /api/playlists/import", a.handlePlaylistImport)
	mux.HandleFunc("/api/follows", a.handleFollows)
	mux.HandleFunc("DELETE /api/follows/{titleId}", a.handleFollows)
	mux.HandleFunc("/api/marks", a.handleMarks)
	mux.HandleFunc("GET /api/search/stream", a.handleSearchStream)

	// 元数据 / 字幕 / 弹幕 / 离线下载
	mux.HandleFunc("/api/meta/config", a.handleMetaConfig)
	mux.HandleFunc("POST /api/meta/enrich", a.handleMetaEnrich)
	mux.HandleFunc("POST /api/meta/nfo", a.handleNFOExport)
	mux.HandleFunc("GET /api/transcode/status", a.handleTranscodeStatus)
	a.registerBangumiAPI(mux)
	mux.HandleFunc("/api/subtitles", a.handleSubtitles)
	mux.HandleFunc("DELETE /api/subtitles/{id}", a.handleSubtitles)
	mux.HandleFunc("GET /api/subtitles/file/{id}", a.handleSubtitleFile)
	mux.HandleFunc("/api/danmaku", a.handleDanmaku)
	mux.HandleFunc("/api/downloads", a.handleDownloads)
	mux.HandleFunc("DELETE /api/downloads/{id}", a.handleDownloads)
	mux.HandleFunc("GET /api/cache", a.handleCache)
	mux.HandleFunc("DELETE /api/cache/segments", a.handleClearSegmentCache)
	mux.HandleFunc("DELETE /api/cache/downloads", a.handleClearFinishedDownloads)

	// 源生态互通
	mux.HandleFunc("POST /api/import/tvbox", a.handleImportTVBox)
	mux.HandleFunc("GET /api/export/tvbox", a.handleExportTVBox)

	// TV 模式与 DLNA 投屏
	mux.HandleFunc("POST /api/tv/register", a.handleTVRegister)
	mux.HandleFunc("GET /api/tv/poll", a.handleTVPoll)
	mux.HandleFunc("POST /api/tv/heartbeat", a.handleTVHeartbeat)
	mux.HandleFunc("GET /api/tv/devices", a.handleTVDevices)
	mux.HandleFunc("POST /api/tv/command", a.handleTVCommand)
	mux.HandleFunc("GET /api/cast/devices", a.handleCastDevices)
	mux.HandleFunc("POST /api/cast/play", a.handleCastPlay)
	mux.HandleFunc("POST /api/cast/control", a.handleCastControl)
	// 功能开关与 AI 扩展能力
	mux.HandleFunc("GET /api/features", a.handleFeatures)
	mux.HandleFunc("POST /api/features", a.handleFeatures)
	mux.HandleFunc("POST /api/ai/recommend", a.handleAIRecommend)
	mux.HandleFunc("POST /api/ai/insight", a.handleAIInsight)
}

func (a *App) aiConfigView() map[string]any {
	cfg := a.db.GetAIConfig()
	hint := ""
	if cfg.APIKey != "" {
		if len(cfg.APIKey) > 4 {
			hint = "••••" + cfg.APIKey[len(cfg.APIKey)-4:]
		} else {
			hint = "••••"
		}
	}
	return map[string]any{
		"baseUrl":    cfg.BaseURL,
		"model":      cfg.Model,
		"hasKey":     cfg.APIKey != "",
		"keyHint":    hint,
		"configured": aiConfigured(cfg),
		"updatedAt":  cfg.UpdatedAt,
		"lastTest":   cfg.LastTest,
		"lastTestOk": cfg.LastTestOK,
		"lastTestAt": cfg.LastTestAt,
	}
}
