package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ---------- in-memory log ring ----------

type logLine struct {
	At  time.Time `json:"at"`
	Msg string    `json:"msg"`
}

type logRing struct {
	mu    sync.Mutex
	lines []logLine
	max   int
}

var appLogRing = &logRing{max: 600}

func (l *logRing) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, line := range strings.Split(strings.TrimRight(string(p), "\n"), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		l.lines = append(l.lines, logLine{At: time.Now(), Msg: line})
	}
	if len(l.lines) > l.max {
		l.lines = append([]logLine(nil), l.lines[len(l.lines)-l.max:]...)
	}
	return len(p), nil
}

func (l *logRing) snapshot(limit int) []logLine {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := len(l.lines)
	start := 0
	if limit > 0 && n > limit {
		start = n - limit
	}
	return append([]logLine(nil), l.lines[start:]...)
}

func setupLogCapture() {
	log.SetOutput(io.MultiWriter(os.Stderr, appLogRing))
}

// ---------- metrics counters ----------

type appMetrics struct {
	httpTotal    atomic.Int64
	cacheHits    atomic.Int64
	searchTotal  atomic.Int64
	gatewayBytes atomic.Int64
	gatewayReqs  atomic.Int64
	notifyFails  atomic.Int64
	startAt      time.Time
}

var metrics = appMetrics{startAt: time.Now()}

func (a *App) handleLogs(w http.ResponseWriter, r *http.Request) {
	limit := 200
	if s := r.URL.Query().Get("limit"); s != "" {
		if n, err := strconv.Atoi(s); err == nil {
			limit = n
		}
	}
	if limit < 1 {
		limit = 1
	}
	if limit > 600 {
		limit = 600
	}
	writeJSON(w, 200, map[string]any{"lines": appLogRing.snapshot(limit), "serverTime": time.Now().Format(time.RFC3339)})
}

func promEscape(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, "\n", `\n`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	return s
}

func (a *App) handleMetrics(w http.ResponseWriter, r *http.Request) {
	var b strings.Builder
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	line := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	titles, sources, skills := a.db.Counts()
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	line("# HELP qqtv_build_info Build info")
	line("# TYPE qqtv_build_info gauge")
	line(`qqtv_build_info{version="%s"} 1`, promEscape(appVersion))
	line("qqtv_uptime_seconds %d", int64(time.Since(metrics.startAt).Seconds()))
	line("qqtv_titles %d", titles)
	line("qqtv_sources %d", sources)
	line("qqtv_skills %d", skills)
	line("qqtv_goroutines %d", runtime.NumGoroutine())
	line("qqtv_heap_alloc_bytes %d", mem.HeapAlloc)
	line("qqtv_http_requests_total %d", metrics.httpTotal.Load())
	line("qqtv_search_total %d", metrics.searchTotal.Load())
	line("qqtv_search_cache_hit_total %d", metrics.cacheHits.Load())
	line("qqtv_gateway_requests_total %d", metrics.gatewayReqs.Load())
	line("qqtv_gateway_bytes_total %d", metrics.gatewayBytes.Load())
	line("qqtv_streams_active %d", a.currentStreams())
	line("qqtv_streams_limit %d", a.maxStreamsLimit())

	// Per-site health
	a.xptx.mu.RLock()
	lines := make([]string, 0, len(a.xptx.health))
	for key, h := range a.xptx.health {
		ok := 1
		if h.Fails > 0 {
			ok = 0
		}
		lastOK := int64(0)
		if !h.LastOK.IsZero() {
			lastOK = h.LastOK.Unix()
		}
		lines = append(lines, fmt.Sprintf(`qqtv_xptx_site_ok{site="%s"} %d`, promEscape(key), ok)+"\n"+
			fmt.Sprintf(`qqtv_xptx_site_fails{site="%s"} %d`, promEscape(key), h.Fails)+"\n"+
			fmt.Sprintf(`qqtv_xptx_site_last_ok_seconds{site="%s"} %d`, promEscape(key), lastOK))
	}
	sort.Strings(lines)
	cacheLen := len(a.xptx.searchCache)
	a.xptx.mu.RUnlock()
	for _, l := range lines {
		b.WriteString(l)
		b.WriteByte('\n')
	}
	line("qqtv_xptx_search_cache_entries %d", cacheLen)

	// AI usage
	u := a.db.GetAIUsage()
	line("qqtv_ai_calls_total %d", u.Calls)
	line("qqtv_ai_tokens_total %d", u.TotalTokens)

	// Tasks
	tasks := a.db.GetTasks()
	for _, it := range tasks.Items {
		ok := 0
		if it.LastOK {
			ok = 1
		}
		en := 0
		if it.Enabled {
			en = 1
		}
		line(`qqtv_task_enabled{id="%s"} %d`, promEscape(it.ID), en)
		line(`qqtv_task_last_ok{id="%s"} %d`, promEscape(it.ID), ok)
		line(`qqtv_task_runs{id="%s"} %d`, promEscape(it.ID), it.Runs)
	}
	// Downloads
	byStatus := map[string]int{}
	for _, d := range a.db.ListDownloads() {
		byStatus[d.Status]++
	}
	for st, n := range byStatus {
		line(`qqtv_downloads{status="%s"} %d`, promEscape(st), n)
	}
	line("qqtv_notify_failures_total %d", metrics.notifyFails.Load())
	_, _ = io.WriteString(w, b.String())
}

// ---------- webhook notifications ----------

var notifySlots = make(chan struct{}, 8)

func (a *App) notify(title, message string) {
	cfg := a.db.GetNotify()
	if !cfg.Enabled || strings.TrimSpace(cfg.WebhookURL) == "" {
		return
	}
	// Bound notification fan-out without queueing unbounded goroutines.
	select {
	case notifySlots <- struct{}{}:
	default:
		metrics.notifyFails.Add(1)
		return
	}
	if !a.beginBackground() {
		<-notifySlots
		return
	}
	go func() {
		defer a.background.Done()
		defer func() { <-notifySlots }()
		ctx, cancel := context.WithTimeout(a.lifecycleContext(), 10*time.Second)
		defer cancel()
		u := strings.TrimSpace(cfg.WebhookURL)
		if !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
			return
		}
		format := strings.ToLower(strings.TrimSpace(cfg.Format))
		var body []byte
		ct := "application/json"
		text := title
		if message != "" {
			text = title + "\n" + message
		}
		switch format {
		case "wecom":
			body, _ = json.Marshal(map[string]any{"msgtype": "text", "text": map[string]any{"content": text}})
		case "telegram":
			body, _ = json.Marshal(map[string]any{"text": text})
		case "ntfy":
			body = []byte(text)
			ct = "text/plain; charset=utf-8"
		default:
			body, _ = json.Marshal(map[string]any{"title": title, "message": message, "text": text})
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
		if err != nil {
			metrics.notifyFails.Add(1)
			return
		}
		req.Header.Set("Content-Type", ct)
		if format == "ntfy" {
			req.Header.Set("Title", title)
		}
		resp, err := a.gw.client.Do(req)
		if err != nil {
			metrics.notifyFails.Add(1)
			log.Printf("notify failed: %v", err)
			return
		}
		_, readErr := io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		resp.Body.Close()
		if readErr != nil {
			log.Printf("notify response failed: %v", readErr)
		}
		if resp.StatusCode >= 400 || readErr != nil {
			metrics.notifyFails.Add(1)
		}
	}()
}

func (a *App) handleNotifyConfig(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		cfg := a.db.GetNotify()
		writeJSON(w, 200, map[string]any{"enabled": cfg.Enabled, "webhookUrl": cfg.WebhookURL, "format": cfg.Format, "updatedAt": cfg.UpdatedAt})
		return
	}
	var body struct {
		Enabled    *bool  `json:"enabled"`
		WebhookURL string `json:"webhookUrl"`
		Format     string `json:"format"`
		Test       bool   `json:"test"`
	}
	if err := decodeJSONBody(r, &body, 1<<16); err != nil {
		writeErr(w, 400, "请求格式错误")
		return
	}
	u := strings.TrimSpace(body.WebhookURL)
	if u != "" {
		if _, err := url.ParseRequestURI(u); err != nil || (!strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://")) {
			writeErr(w, 400, "Webhook 地址必须以 http:// 或 https:// 开头")
			return
		}
	}
	cfg := a.db.UpdateNotify(func(c *NotifyConfig) {
		if body.Enabled != nil {
			c.Enabled = *body.Enabled
		}
		c.WebhookURL = u
		if f := strings.TrimSpace(body.Format); f != "" {
			c.Format = f
		}
	})
	if body.Test {
		a.notify("QQTV 测试通知", "这是一条来自 QQTV 的测试消息，收到说明 Webhook 配置成功。")
	}
	writeJSON(w, 200, map[string]any{"ok": true, "enabled": cfg.Enabled, "webhookUrl": cfg.WebhookURL, "format": cfg.Format, "updatedAt": cfg.UpdatedAt})
}

// ---------- backup & restore ----------

const (
	maxBackupBytes   = 128 << 20
	maxBackupEntries = 512
	maxRestoreUpload = 64 << 20
	maxBackupJSON    = 32 << 20
	maxBackupAsset   = 2 << 20
)

func readBoundedFile(path string, limit int64) ([]byte, error) {
	st, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Size() > limit {
		return nil, fmt.Errorf("文件非普通文件或超过大小限制: %s", filepath.Base(path))
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err == nil && int64(len(b)) > limit {
		err = fmt.Errorf("文件超过大小限制: %s", filepath.Base(path))
	}
	return b, err
}

func (a *App) buildBackupZip() ([]byte, error) {
	files, err := a.db.SnapshotFiles()
	if err != nil {
		return nil, fmt.Errorf("获取数据快照失败: %w", err)
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	defer zw.Close()
	var total int64
	count := 0
	addFile := func(name string, data []byte, limit int64) error {
		total += int64(len(data))
		count++
		if int64(len(data)) > limit || total > maxBackupBytes || count > maxBackupEntries {
			return fmt.Errorf("备份超过大小或条目上限: %s", name)
		}
		fw, err := zw.Create(name)
		if err != nil {
			return err
		}
		_, err = fw.Write(data)
		return err
	}
	meta, err := json.Marshal(map[string]any{"app": "qqtv", "version": appVersion, "createdAt": time.Now().Format(time.RFC3339)})
	if err != nil {
		return nil, err
	}
	if err := addFile("backup-meta.json", meta, maxBackupAsset); err != nil {
		return nil, err
	}
	for _, name := range []string{"store.json", "data/progress.json", "data/ai.json", "data/user.json"} {
		data, ok := files[name]
		if !ok {
			return nil, fmt.Errorf("快照缺少 %s", name)
		}
		if err := addFile(name, data, maxBackupJSON); err != nil {
			return nil, err
		}
	}
	// Subtitles physically live under data/subtitles, not the media downloads
	// tree. Archive them as media/subtitles for a stable portable backup layout.
	for _, asset := range []struct{ dir, prefix string }{
		{a.skillsDir, "skills/"}, {a.subtitlesDir(), "media/subtitles/"},
	} {
		entries, err := os.ReadDir(asset.dir)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			if e.IsDir() || (asset.prefix == "skills/" && !strings.HasSuffix(e.Name(), ".json")) {
				continue
			}
			data, err := readBoundedFile(filepath.Join(asset.dir, e.Name()), maxBackupAsset)
			if err != nil {
				return nil, err
			}
			if err := addFile(asset.prefix+e.Name(), data, maxBackupAsset); err != nil {
				return nil, err
			}
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func (a *App) saveSafetyBackup(prefix string) (string, error) {
	data, err := a.buildBackupZip()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(a.root, "backups")
	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", err
	}
	p := filepath.Join(dir, prefix+"-"+time.Now().Format("20060102-150405.000000000")+".zip")
	if err := atomicWrite(p, data); err != nil {
		return "", err
	}
	return p, nil
}

func (a *App) handleBackup(w http.ResponseWriter, r *http.Request) {
	data, err := a.buildBackupZip()
	if err != nil {
		writeErr(w, 500, "生成备份失败: "+err.Error())
		return
	}
	name := "qqtv-backup-" + time.Now().Format("20060102-150405") + ".zip"
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(200)
	_, _ = w.Write(data)
}

type restoreItem struct {
	path string
	data []byte
}

// Typed decoding also rejects null map records that runtime consumers dereference.
func validBackupRecords(v reflect.Value) bool {
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface:
		return !v.IsNil() && validBackupRecords(v.Elem())
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			field := v.Field(i)
			if (field.Kind() == reflect.Pointer || field.Kind() == reflect.Interface) && field.IsNil() && strings.Contains(v.Type().Field(i).Tag.Get("json"), "omitempty") {
				continue
			}
			if v.Type().Field(i).PkgPath == "" && !validBackupRecords(field) {
				return false
			}
		}
	case reflect.Map:
		iter := v.MapRange()
		for iter.Next() {
			if !validBackupRecords(iter.Value()) {
				return false
			}
		}
	case reflect.Slice, reflect.Array:
		for i := 0; i < v.Len(); i++ {
			if !validBackupRecords(v.Index(i)) {
				return false
			}
		}
	}
	return true
}

func validateBackupJSON(name string, data []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil || fields == nil {
		return fmt.Errorf("%s 必须为 JSON 对象", name)
	}
	var target any
	var required []string
	switch name {
	case "store.json":
		target = &DBData{}
		required = []string{"settings", "titles", "sources", "skills"}
	case "data/progress.json":
		target = &progressShard{}
		required = []string{"progress"}
	case "data/ai.json":
		target = &aiShard{}
		required = []string{"aiUsage"}
	case "data/user.json":
		target = &userShard{}
	default:
		target = &SkillFile{}
		required = []string{"id"}
	}
	for _, field := range required {
		raw, ok := fields[field]
		if !ok || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			return fmt.Errorf("%s 缺少有效的 %s", name, field)
		}
	}
	if err := json.Unmarshal(data, target); err != nil {
		return fmt.Errorf("%s 结构错误: %w", name, err)
	}
	if !validBackupRecords(reflect.ValueOf(target)) {
		return fmt.Errorf("%s 含空数据记录", name)
	}
	if sf, ok := target.(*SkillFile); ok {
		if !skillIDRe.MatchString(sf.ID) {
			return fmt.Errorf("%s Skill 标识或名称不合法", name)
		}
		switch sf.Type {
		case "", "catalog", "m3u", "directory", "xptx", "live":
		default:
			return fmt.Errorf("%s Skill 类型不合法", name)
		}
	}
	return nil
}

func safeBackupFilename(name string) bool {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\:*?\"<>|\x00") || strings.TrimRight(name, ". ") != name {
		return false
	}
	for _, r := range name {
		if r < 32 {
			return false
		}
	}
	base := strings.ToUpper(strings.SplitN(name, ".", 2)[0])
	if base == "CON" || base == "PRN" || base == "AUX" || base == "NUL" {
		return false
	}
	if len(base) == 4 && (strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT")) && base[3] >= '1' && base[3] <= '9' {
		return false
	}
	return true
}

func (a *App) parseRestore(raw []byte) ([]restoreItem, error) {
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return nil, fmt.Errorf("不是有效的备份 zip 文件: %w", err)
	}
	if len(zr.File) > maxBackupEntries {
		return nil, errors.New("备份条目超过 512 个")
	}
	var items []restoreItem
	seen := map[string]bool{}
	names := map[string]bool{}
	var total int64
	hasStore := false
	for _, f := range zr.File {
		name := f.Name
		if strings.ContainsAny(name, "\\\x00:") || strings.HasPrefix(name, "/") || strings.Contains(name, "../") {
			return nil, fmt.Errorf("备份路径不合法: %s", name)
		}
		if names[name] {
			return nil, fmt.Errorf("重复备份条目: %s", name)
		}
		names[name] = true
		if f.UncompressedSize64 > maxBackupBytes || uint64(total)+f.UncompressedSize64 > maxBackupBytes {
			return nil, errors.New("解压总大小超过 128 MiB")
		}
		if f.FileInfo().IsDir() {
			continue
		}
		if !f.Mode().IsRegular() {
			return nil, fmt.Errorf("不支持的备份文件类型: %s", name)
		}
		limit := int64(maxBackupJSON)
		var dest string
		subtitle := false
		switch {
		case name == "store.json":
			dest, hasStore = a.db.path, true
		case name == "data/progress.json" || name == "data/ai.json" || name == "data/user.json":
			dest = filepath.Join(a.db.dataDir, filepath.Base(name))
		case strings.HasPrefix(name, "skills/") && strings.HasSuffix(name, ".json"):
			base := strings.TrimPrefix(name, "skills/")
			if !safeBackupFilename(base) || !skillIDRe.MatchString(strings.TrimSuffix(base, ".json")) {
				return nil, fmt.Errorf("Skill 文件名不合法: %s", name)
			}
			dest = filepath.Join(a.skillsDir, base)
		case strings.HasPrefix(name, "media/subtitles/") || strings.HasPrefix(name, "data/subtitles/"):
			base := strings.TrimPrefix(strings.TrimPrefix(name, "media/subtitles/"), "data/subtitles/")
			if !safeBackupFilename(base) {
				return nil, fmt.Errorf("字幕文件名不合法: %s", name)
			}
			dest, subtitle, limit = filepath.Join(a.subtitlesDir(), base), true, maxBackupAsset
		}
		if f.UncompressedSize64 > uint64(limit) {
			return nil, fmt.Errorf("备份条目超过大小限制: %s", name)
		}
		rc, err := f.Open()
		if err != nil {
			return nil, fmt.Errorf("读取备份条目失败: %w", err)
		}
		// Unknown files are counted and checked, but never restored or deleted.
		var b []byte
		var n int64
		if dest == "" {
			n, err = io.Copy(io.Discard, io.LimitReader(rc, limit+1))
		} else {
			b, err = io.ReadAll(io.LimitReader(rc, limit+1))
			n = int64(len(b))
		}
		closeErr := rc.Close()
		total += n
		if err != nil || closeErr != nil || n > limit || total > maxBackupBytes {
			return nil, fmt.Errorf("备份条目读取失败或超限: %s", name)
		}
		if dest == "" {
			continue
		}
		key := strings.ToLower(filepath.Clean(dest))
		if seen[key] {
			return nil, fmt.Errorf("重复恢复目标: %s", name)
		}
		seen[key] = true
		if !subtitle {
			if err := validateBackupJSON(name, b); err != nil {
				return nil, err
			}
		}
		items = append(items, restoreItem{path: dest, data: b})
	}
	if !hasStore {
		return nil, errors.New("备份缺少必需的 store.json")
	}
	return items, nil
}

func checkRestoreParents(path string) error {
	for dir := filepath.Dir(path); ; dir = filepath.Dir(dir) {
		st, err := os.Lstat(dir)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		if err == nil && st.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("恢复目标父目录不能为符号链接: %s", dir)
		}
		if filepath.Dir(dir) == dir {
			return nil
		}
	}
}

// Roll back only destinations touched by this restore; preserve unknown files.
func applyRestoreItems(items []restoreItem, write func(string, []byte) error) (func() error, error) {
	type original struct {
		path   string
		data   []byte
		exists bool
	}
	originals := make([]original, 0, len(items))
	var originalBytes int64
	for _, it := range items {
		if err := checkRestoreParents(it.path); err != nil {
			return nil, err
		}
		st, err := os.Lstat(it.path)
		if os.IsNotExist(err) {
			originals = append(originals, original{path: it.path})
			continue
		}
		if err != nil || !st.Mode().IsRegular() {
			return nil, fmt.Errorf("读取恢复前文件失败: %s", it.path)
		}
		data, err := readBoundedFile(it.path, maxBackupJSON)
		if err != nil {
			return nil, err
		}
		originalBytes += int64(len(data))
		if originalBytes > maxBackupBytes {
			return nil, errors.New("恢复前文件总大小超过 128 MiB")
		}
		originals = append(originals, original{path: it.path, data: data, exists: true})
	}
	written := 0
	rollback := func() error {
		var errs []error
		for i := written - 1; i >= 0; i-- {
			old := originals[i]
			var err error
			if old.exists {
				err = atomicWrite(old.path, old.data)
			} else {
				err = os.Remove(old.path)
				if os.IsNotExist(err) {
					err = nil
				}
			}
			if err != nil {
				errs = append(errs, fmt.Errorf("回滚 %s: %w", old.path, err))
			}
		}
		return errors.Join(errs...)
	}
	for _, it := range items {
		if err := write(it.path, it.data); err != nil {
			return nil, errors.Join(fmt.Errorf("恢复写入失败: %w", err), rollback())
		}
		written++
	}
	return rollback, nil
}

func (a *App) handleRestore(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxRestoreUpload)
	raw, err := io.ReadAll(r.Body)
	if err != nil || len(raw) == 0 {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeErr(w, 413, "备份上传超过 64 MiB")
		} else {
			writeErr(w, 400, "读取备份文件失败")
		}
		return
	}
	items, err := a.parseRestore(raw)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	// Restoring user.json while a download is still mutating it can overwrite
	// restored data on its next progress save. Refuse, rather than silently
	// cancel downloads or hold a restore lock for the duration of a movie.
	if a.dl != nil {
		a.dl.mu.Lock()
		active := len(a.dl.cancel)
		a.dl.mu.Unlock()
		if active != 0 {
			writeErr(w, 409, "请先完成或取消所有下载任务，再恢复备份")
			return
		}
	}
	if err := a.db.FlushPersistence(); err != nil {
		writeErr(w, 500, "恢复前数据落盘失败，未开始恢复: "+err.Error())
		return
	}
	safety, err := a.saveSafetyBackup("pre-restore")
	if err != nil {
		writeErr(w, 500, "恢复前备份失败，未修改任何数据: "+err.Error())
		return
	}
	rollback, err := applyRestoreItems(items, atomicWrite)
	if err != nil {
		writeErr(w, 500, err.Error()+"（恢复前备份："+filepath.Base(safety)+"）")
		return
	}
	if err = a.db.ReloadFromDisk(); err == nil {
		err = a.LoadSkills()
	}
	if err != nil {
		rollbackErr := rollback()
		reloadErr := a.db.ReloadFromDisk()
		writeErr(w, 500, "恢复后加载失败，已尝试回滚: "+errors.Join(err, rollbackErr, reloadErr).Error()+"（恢复前备份："+filepath.Base(safety)+"）")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "restored": len(items), "safetyBackup": filepath.Base(safety)})
}
