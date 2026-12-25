package main

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type DownloadManager struct {
	app    *App
	mu     sync.Mutex
	cancel map[string]context.CancelFunc
	sem    chan struct{}
}

func newDownloadManager(app *App) *DownloadManager {
	return &DownloadManager{app: app, cancel: map[string]context.CancelFunc{}, sem: make(chan struct{}, 2)}
}

const maxPendingDownloads = 32

var errDownloadQueueFull = errors.New("下载队列已满，请稍后重试")

func (a *App) saveDownload(task *DownloadTask) error {
	a.db.SaveDownload(task)
	if err := a.db.FlushPersistence(); err != nil {
		log.Printf("save download %s failed: %v", task.ID, err)
		return fmt.Errorf("保存下载任务失败: %w", err)
	}
	return nil
}

// Register cancellation and reserve a bounded queue slot before launching work.
func (dm *DownloadManager) enqueue(task *DownloadTask) error {
	dm.mu.Lock()
	defer dm.mu.Unlock()
	if len(dm.cancel) >= maxPendingDownloads {
		return errDownloadQueueFull
	}
	ctx, cancel := context.WithCancel(dm.app.lifecycleContext())
	if ctx.Err() != nil || !dm.app.beginBackground() {
		cancel()
		return errors.New("应用正在退出")
	}
	dm.cancel[task.ID] = cancel
	if err := dm.app.saveDownload(task); err != nil {
		delete(dm.cancel, task.ID)
		cancel()
		dm.app.background.Done()
		dm.app.db.DeleteDownload(task.ID)
		return err
	}
	go dm.start(ctx, task.ID)
	return nil
}

func (dm *DownloadManager) resumePending() {
	for _, d := range dm.app.db.ListDownloads() {
		if d.Status == "running" || d.Status == "queued" {
			d.Status = "error"
			d.Error = "服务重启导致下载中断，请重新创建下载任务"
			_ = dm.app.saveDownload(d)
		}
	}
}

func (dm *DownloadManager) isRunning(id string) bool {
	dm.mu.Lock()
	defer dm.mu.Unlock()
	_, ok := dm.cancel[id]
	return ok
}

func (dm *DownloadManager) pendingCount() int {
	dm.mu.Lock()
	defer dm.mu.Unlock()
	return len(dm.cancel)
}

func sanitizeFilename(s string) string {
	s = strings.TrimSpace(s)
	repl := strings.NewReplacer("/", "_", "\\", "_", ":", "_", "*", "_", "?", "_", `"`, "_", "<", "_", ">", "_", "|", "_", "\n", " ", "\r", " ")
	s = repl.Replace(s)
	s = strings.Trim(s, ". ")
	if s == "" {
		s = "video"
	}
	if len([]rune(s)) > 80 {
		s = string([]rune(s)[:80])
	}
	return s
}

// resolveEpisodeTarget picks the playable URL/headers for a source episode.
func (a *App) resolveEpisodeTarget(ctx context.Context, src *Source, epIdx int) (target string, kind string, headers map[string]string, epName string, err error) {
	kind = src.Kind
	headers = src.Headers
	if len(src.Episodes) == 0 {
		if strings.TrimSpace(src.URL) == "" {
			return "", "", nil, "", fmt.Errorf("该资源没有可下载的地址")
		}
		return src.URL, kind, headers, "", nil
	}
	if epIdx < 0 || epIdx >= len(src.Episodes) {
		epIdx = len(src.Episodes) - 1
	}
	ep := src.Episodes[epIdx]
	epName = ep.Name
	target = strings.TrimSpace(ep.URL)
	if target == "" && epIdx == 0 && len(src.Episodes) > 1 {
		target = strings.TrimSpace(src.URL)
	}
	if target == "" {
		_, site, ok := a.findXptxSite(src.SiteKey)
		if !ok {
			return "", "", nil, epName, fmt.Errorf("源站配置已变更，无法解析下载地址")
		}
		res, rerr := a.resolveJSPlayBatch(ctx, []jsPlayRequest{{Key: "dl", Site: site, Ext: ep.Ext}}, 25*time.Second)
		if rerr != nil {
			return "", "", nil, epName, rerr
		}
		r := res["dl"]
		if r.Error != "" || len(r.URLs) == 0 {
			if r.Error != "" {
				return "", "", nil, epName, fmt.Errorf("%s", r.Error)
			}
			return "", "", nil, epName, fmt.Errorf("解析下载地址失败")
		}
		target = r.URLs[0]
		if hdr := sanitizeSourceHeaders(r.Headers); len(hdr) > 0 {
			headers = mergeHeaders(src.Headers, hdr)
		}
	}
	if target == "" {
		return "", "", nil, epName, fmt.Errorf("剧集下载地址为空")
	}
	if target != src.URL {
		kind = detectKind(target)
	}
	return target, kind, headers, epName, nil
}

func existingDownloadForEpisode(items []*DownloadTask, sourceID string, episodeIndex int) *DownloadTask {
	for _, d := range items {
		if d == nil || d.SourceID != sourceID || d.EpisodeIndex != episodeIndex {
			continue
		}
		if d.Status == "queued" || d.Status == "running" || d.Status == "done" {
			return d
		}
	}
	return nil
}

func (a *App) buildDownloadTask(ctx context.Context, src *Source, epIdx int) (*DownloadTask, error) {
	rctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	stop := context.AfterFunc(a.lifecycleContext(), cancel)
	target, kind, headers, epName, err := a.resolveEpisodeTarget(rctx, src, epIdx)
	stop()
	cancel()
	if err != nil {
		return nil, err
	}
	if !strings.HasPrefix(target, "http://") && !strings.HasPrefix(target, "https://") && !strings.HasPrefix(target, "local:") {
		return nil, fmt.Errorf("仅支持 HTTP(S) 媒体地址下载")
	}
	titleName := src.Label
	if t := a.db.GetTitle(src.TitleID); t != nil {
		titleName = t.Title
	}
	return &DownloadTask{
		ID: "dl-" + randomHex(4), TitleID: src.TitleID, TitleName: titleName, SourceID: src.ID, SourceLabel: src.Label,
		EpisodeIndex: epIdx, EpisodeName: epName, Kind: kind, URL: target, Headers: headers,
		Status: "queued", CreatedAt: time.Now(),
	}, nil
}

func (a *App) handleBatchDownloads(w http.ResponseWriter, r *http.Request, src *Source, rawIndexes []int) {
	indexes := make([]int, 0, len(rawIndexes))
	seen := map[int]bool{}
	if len(src.Episodes) == 0 {
		indexes = append(indexes, 0)
	} else {
		for _, idx := range rawIndexes {
			if idx < 0 || idx >= len(src.Episodes) || seen[idx] {
				continue
			}
			seen[idx] = true
			indexes = append(indexes, idx)
		}
	}
	if len(indexes) == 0 {
		writeErr(w, 400, "请选择要缓存的剧集")
		return
	}
	if len(indexes) > maxPendingDownloads {
		writeErr(w, 400, fmt.Sprintf("单次最多缓存 %d 集", maxPendingDownloads))
		return
	}
	existingTasks := a.db.ListDownloads()
	existingOut := make([]*DownloadTask, 0)
	todo := make([]int, 0, len(indexes))
	for _, idx := range indexes {
		if ex := existingDownloadForEpisode(existingTasks, src.ID, idx); ex != nil {
			existingOut = append(existingOut, ex)
			continue
		}
		todo = append(todo, idx)
	}
	if len(todo) == 0 {
		writeJSON(w, 200, map[string]any{"ok": true, "tasks": []*DownloadTask{}, "existing": existingOut, "queued": 0, "skipped": len(existingOut), "failed": []map[string]any{}})
		return
	}
	if a.dl.pendingCount()+len(todo) > maxPendingDownloads {
		status := http.StatusTooManyRequests
		writeErr(w, status, errDownloadQueueFull.Error())
		return
	}
	timeout := 45*time.Second + time.Duration(len(todo))*5*time.Second
	if timeout > 120*time.Second {
		timeout = 120 * time.Second
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	stop := context.AfterFunc(a.lifecycleContext(), cancel)
	defer stop()
	queuedTasks := make([]*DownloadTask, 0, len(todo))
	failures := make([]map[string]any, 0)
	var firstErr error
	for _, idx := range todo {
		task, err := a.buildDownloadTask(ctx, src, idx)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			failures = append(failures, map[string]any{"episodeIndex": idx, "error": err.Error()})
			continue
		}
		if err := a.dl.enqueue(task); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			failures = append(failures, map[string]any{"episodeIndex": idx, "error": err.Error()})
			if errors.Is(err, errDownloadQueueFull) {
				break
			}
			continue
		}
		queuedTasks = append(queuedTasks, task)
	}
	if len(queuedTasks) == 0 && len(existingOut) == 0 {
		status := http.StatusBadGateway
		if errors.Is(firstErr, errDownloadQueueFull) {
			status = http.StatusTooManyRequests
		}
		msg := "无法缓存所选剧集"
		if firstErr != nil {
			msg = firstErr.Error()
		}
		writeErr(w, status, msg)
		return
	}
	writeJSON(w, 200, map[string]any{
		"ok": true, "tasks": queuedTasks, "existing": existingOut,
		"queued": len(queuedTasks), "skipped": len(existingOut) + len(failures), "failed": failures,
	})
}

func (a *App) handleDownloads(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		items := a.db.ListDownloads()
		active := 0
		for _, d := range items {
			if d.Status == "running" || d.Status == "queued" {
				active++
			}
		}
		writeJSON(w, 200, map[string]any{"items": items, "active": active, "maxConcurrent": 2})
	case http.MethodPost:
		var body struct {
			SourceID       string `json:"sourceId"`
			EpisodeIndex   *int   `json:"episodeIndex"`
			EpisodeIndexes []int  `json:"episodeIndexes"`
			EpisodeName    string `json:"episodeName"`
		}
		if err := decodeJSONBody(r, &body, 1<<16); err != nil {
			writeErr(w, 400, "请求格式错误")
			return
		}
		src := a.db.GetSource(strings.TrimSpace(body.SourceID))
		if src == nil || !src.Enabled {
			writeErr(w, 404, "资源不存在或未启用")
			return
		}
		if len(body.EpisodeIndexes) > 0 {
			a.handleBatchDownloads(w, r, src, body.EpisodeIndexes)
			return
		}
		epIdx := len(src.Episodes) - 1
		if len(src.Episodes) == 0 {
			epIdx = 0
		}
		if body.EpisodeIndex != nil {
			epIdx = *body.EpisodeIndex
			if epIdx < 0 {
				epIdx = 0
			}
			if len(src.Episodes) > 0 && epIdx >= len(src.Episodes) {
				epIdx = len(src.Episodes) - 1
			}
		}
		if body.EpisodeName != "" {
			idx, err := selectEpisodeIndex(src.Episodes, nil, body.EpisodeName, true)
			if err != nil {
				writeErr(w, 400, err.Error())
				return
			}
			epIdx = idx
		}
		if existing := existingDownloadForEpisode(a.db.ListDownloads(), src.ID, epIdx); existing != nil {
			writeJSON(w, 200, map[string]any{"ok": true, "task": existing, "existing": true})
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 35*time.Second)
		defer cancel()
		task, err := a.buildDownloadTask(ctx, src, epIdx)
		if err != nil {
			status := http.StatusBadGateway
			if strings.Contains(err.Error(), "仅支持") {
				status = http.StatusBadRequest
			}
			writeErr(w, status, err.Error())
			return
		}
		if err := a.dl.enqueue(task); err != nil {
			status := http.StatusInternalServerError
			if errors.Is(err, errDownloadQueueFull) {
				status = http.StatusTooManyRequests
			}
			writeErr(w, status, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "task": task})
	case http.MethodDelete:
		id := r.PathValue("id")
		if id == "" {
			id = r.URL.Query().Get("id")
		}
		task := a.db.GetDownload(id)
		if task == nil {
			writeErr(w, 404, "下载任务不存在")
			return
		}
		a.dl.mu.Lock()
		cancel := a.dl.cancel[id]
		if cancel != nil {
			cancel()
		}
		a.dl.mu.Unlock()
		if cancel != nil {
			writeJSON(w, 200, map[string]any{"ok": true, "canceled": true})
			return
		}
		// Delete finished/failed task and its local artifacts.
		if task.Dir != "" {
			_ = os.RemoveAll(filepath.Join(a.mediaDir, "downloads", task.ID))
		}
		if task.LocalRef != "" {
			a.removeDownloadSource(id, task.LocalRef)
		}
		a.db.DeleteDownload(id)
		if err := a.db.FlushPersistence(); err != nil {
			writeErr(w, 500, "删除下载任务失败: "+err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "deleted": true})
	default:
		writeErr(w, 405, "不支持的方法")
	}
}

func (dm *DownloadManager) start(ctx context.Context, id string) {
	a := dm.app
	defer a.background.Done()
	defer func() {
		dm.mu.Lock()
		if cancel := dm.cancel[id]; cancel != nil {
			cancel()
		}
		delete(dm.cancel, id)
		dm.mu.Unlock()
	}()
	select {
	case dm.sem <- struct{}{}:
		defer func() { <-dm.sem }()
	case <-ctx.Done():
		if task := a.db.GetDownload(id); task != nil {
			task.Status, task.Error = "canceled", "已取消"
			_ = a.saveDownload(task)
		}
		return
	}
	task := a.db.GetDownload(id)
	if task == nil {
		return
	}
	if ctx.Err() != nil {
		task.Status, task.Error = "canceled", "已取消"
		_ = a.saveDownload(task)
		return
	}
	task.Status = "running"
	task.Error = ""
	if err := a.saveDownload(task); err != nil {
		return
	}

	var relRef string
	var err error
	if task.Kind == "hls" || strings.Contains(strings.ToLower(task.URL), ".m3u8") {
		relRef, err = a.downloadHLS(ctx, task)
	} else {
		relRef, err = a.downloadDirect(ctx, task)
	}
	metricsTask := task
	task = a.db.GetDownload(id)
	if task == nil {
		return
	}
	task.Bytes = metricsTask.Bytes
	task.TotalBytes = metricsTask.TotalBytes
	task.DoneSegments = metricsTask.DoneSegments
	task.TotalSegments = maxInt(metricsTask.TotalSegments, task.DoneSegments)
	if err == nil && ctx.Err() != nil {
		err = ctx.Err()
	}
	if err != nil {
		if ctx.Err() != nil || errors.Is(err, context.Canceled) {
			task.Status = "canceled"
			task.Error = "已取消"
		} else {
			task.Status = "error"
			task.Error = trimText(err.Error(), 240)
		}
		_ = a.saveDownload(task)
		return
	}
	task.Status = "done"
	task.LocalRef = relRef
	task.File = relRef
	task.UpdatedAt = time.Now()
	if err := a.saveDownload(task); err != nil {
		return
	}
	a.addDownloadSource(task, relRef)
	if err := a.db.FlushPersistence(); err != nil {
		log.Printf("register download source %s failed: %v", id, err)
		return
	}
	label := task.EpisodeName
	if label == "" {
		label = "正片"
	}
	a.notify("视频缓存完成", fmt.Sprintf("《%s》%s 已缓存到本地片库，可直接播放。", task.TitleName, label))
}

func (a *App) downloadDir(task *DownloadTask) (string, error) {
	dir := filepath.Join(a.mediaDir, "downloads", task.ID)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", err
	}
	return dir, nil
}

type downloadContextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r downloadContextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

func (a *App) newDownloadRequest(ctx context.Context, target string, headers map[string]string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", browserUA)
	req.Header.Set("Accept", "*/*")
	for k, v := range headers {
		kl := strings.ToLower(strings.TrimSpace(k))
		if kl == "" || kl == "host" || kl == "content-length" || kl == "connection" || kl == "range" || kl == "accept-encoding" {
			continue
		}
		if strings.TrimSpace(v) != "" {
			req.Header.Set(k, v)
		}
	}
	return req, nil
}

func (a *App) downloadDirect(ctx context.Context, task *DownloadTask) (string, error) {
	ext := ".mp4"
	if i := strings.IndexAny(task.URL, "?#"); i >= 0 {
		// keep ext detection on path only
	}
	pu, _ := url.Parse(task.URL)
	if pu != nil {
		if e := strings.ToLower(filepath.Ext(pu.Path)); e == ".mp4" || e == ".flv" || e == ".mkv" || e == ".mov" || e == ".m4v" || e == ".webm" || e == ".ts" {
			ext = e
		}
	}
	dir, err := a.downloadDir(task)
	if err != nil {
		return "", err
	}
	tmpPath := filepath.Join(dir, "download"+ext+".part")
	if task.URL == "local:" || strings.HasPrefix(task.URL, "local:") {
		// Copy local media file.
		p, ok := mediaPath(a.mediaDir, task.URL)
		if !ok {
			return "", fmt.Errorf("非法本地路径")
		}
		in, err := os.Open(p)
		if err != nil {
			return "", err
		}
		defer in.Close()
		out, err := os.Create(tmpPath)
		if err != nil {
			return "", err
		}
		n, err := io.Copy(out, downloadContextReader{ctx: ctx, r: in})
		closeErr := out.Close()
		if err != nil {
			return "", err
		}
		if closeErr != nil {
			return "", closeErr
		}
		task.Bytes, task.TotalBytes = n, n
		task.DoneSegments, task.TotalSegments = 1, 1
		return a.finalizeDownloadFile(task, tmpPath, ext)
	}
	req, err := a.newDownloadRequest(ctx, task.URL, task.Headers)
	if err != nil {
		return "", err
	}
	resp, err := a.gw.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	out, err := os.Create(tmpPath)
	if err != nil {
		return "", err
	}
	total := resp.ContentLength
	task.TotalBytes = total
	task.TotalSegments = 1
	lastSave := time.Now()
	buf := make([]byte, 64*1024)
	var written int64
	for {
		if ctx.Err() != nil {
			out.Close()
			return "", ctx.Err()
		}
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := out.Write(buf[:n]); werr != nil {
				out.Close()
				return "", werr
			}
			written += int64(n)
			task.Bytes = written
			if time.Since(lastSave) >= 2*time.Second {
				lastSave = time.Now()
				if cp := a.db.GetDownload(task.ID); cp != nil && cp.Status == "running" {
					cp.Bytes = written
					cp.TotalBytes = total
					if err := a.saveDownload(cp); err != nil {
						out.Close()
						return "", err
					}
				}
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			out.Close()
			return "", rerr
		}
	}
	if err := out.Close(); err != nil {
		return "", err
	}
	task.DoneSegments = 1
	return a.finalizeDownloadFile(task, tmpPath, ext)
}

func (a *App) finalizeDownloadFile(task *DownloadTask, tmpPath, ext string) (string, error) {
	label := task.TitleName
	if task.EpisodeName != "" {
		label += " - " + task.EpisodeName
	}
	name := sanitizeFilename(label) + ext
	destDir := filepath.Join(a.mediaDir, "downloads", sanitizeFilename(task.TitleName))
	if err := os.MkdirAll(destDir, 0755); err != nil {
		return "", err
	}
	dest := filepath.Join(destDir, name)
	if err := os.Rename(tmpPath, dest); err != nil {
		return "", err
	}
	rel, err := filepath.Rel(a.mediaDir, dest)
	if err != nil {
		return "", err
	}
	return "local:" + filepath.ToSlash(rel), nil
}

func (a *App) downloadHLS(ctx context.Context, task *DownloadTask) (string, error) {
	headers := task.Headers
	// 1) master playlist -> pick highest bandwidth variant
	body, finalURL, err := a.dlFetchPlaylist(ctx, task.URL, headers)
	if err != nil {
		return "", err
	}
	if strings.Contains(body, "#EXT-X-STREAM-INF") {
		base, _ := url.Parse(finalURL)
		bestBW := -1
		bestURI := ""
		lines := strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n")
		waiting := false
		curBW := 0
		for _, raw := range lines {
			line := strings.TrimSpace(raw)
			if strings.HasPrefix(line, "#EXT-X-STREAM-INF") {
				waiting = true
				curBW = 0
				if m := bwRe.FindStringSubmatch(line); m != nil {
					curBW, _ = strconv.Atoi(m[1])
				}
				continue
			}
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			if waiting {
				waiting = false
				ref, _ := url.Parse(line)
				if ref != nil && curBW > bestBW {
					bestBW = curBW
					bestURI = base.ResolveReference(ref).String()
				}
			}
		}
		if bestURI == "" {
			return "", fmt.Errorf("无法从主清单选择清晰度")
		}
		body, finalURL, err = a.dlFetchPlaylist(ctx, bestURI, headers)
		if err != nil {
			return "", err
		}
	}
	if strings.Contains(body, "#EXT-X-KEY") && strings.Contains(strings.ToUpper(body), "METHOD=AES") {
		return "", fmt.Errorf("加密 HLS（AES-128）暂不支持离线下载")
	}
	base, err := url.Parse(finalURL)
	if err != nil {
		return "", err
	}
	var uris []string
	for _, raw := range strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		ref, err := url.Parse(line)
		if err != nil {
			continue
		}
		uris = append(uris, base.ResolveReference(ref).String())
	}
	if len(uris) == 0 {
		return "", fmt.Errorf("播放清单中没有分片")
	}
	task.TotalSegments = len(uris)
	task.DoneSegments = 0
	if err := a.saveDownload(task); err != nil {
		return "", err
	}
	dir, err := a.downloadDir(task)
	if err != nil {
		return "", err
	}
	var totalBytes int64
	// 多线程并发下载分片（worker pool），显著提升 HLS 下载速度。
	// 已完成的分片（断点续传）跳过，失败的分片在并发过程中记录首个错误。
	const segConcurrency = 6
	type segJob struct {
		i int
		u string
	}
	type segResult struct {
		i   int
		n   int64
		err error
	}
	jobs := make(chan segJob)
	results := make(chan segResult, segConcurrency)
	var wg sync.WaitGroup
	// 先统计已存在的分片大小。
	existingBytes := int64(0)
	for i := range uris {
		segPath := filepath.Join(dir, fmt.Sprintf("seg_%05d.ts", i))
		if st, serr := os.Stat(segPath); serr == nil && st.Size() > 0 {
			existingBytes += st.Size()
		}
	}
	totalBytes = existingBytes
	for w := 0; w < segConcurrency; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for job := range jobs {
				segPath := filepath.Join(dir, fmt.Sprintf("seg_%05d.ts", job.i))
				if st, serr := os.Stat(segPath); serr == nil && st.Size() > 0 {
					results <- segResult{i: job.i, n: st.Size()}
					continue
				}
				req, rerr := a.newDownloadRequest(ctx, job.u, headers)
				if rerr != nil {
					results <- segResult{i: job.i, err: rerr}
					continue
				}
				resp, derr := a.gw.client.Do(req)
				if derr != nil {
					results <- segResult{i: job.i, err: fmt.Errorf("分片 %d 下载失败: %v", job.i+1, derr)}
					continue
				}
				if resp.StatusCode >= 400 {
					resp.Body.Close()
					results <- segResult{i: job.i, err: fmt.Errorf("分片 %d 返回 HTTP %d", job.i+1, resp.StatusCode)}
					continue
				}
				f, ferr := os.Create(segPath)
				if ferr != nil {
					resp.Body.Close()
					results <- segResult{i: job.i, err: ferr}
					continue
				}
				n, cerr := io.Copy(f, io.LimitReader(resp.Body, (128<<20)+1))
				resp.Body.Close()
				closeErr := f.Close()
				if cerr != nil || closeErr != nil || n > 128<<20 {
					_ = os.Remove(segPath)
					if cerr != nil {
						results <- segResult{i: job.i, err: cerr}
					} else if closeErr != nil {
						results <- segResult{i: job.i, err: closeErr}
					} else {
						results <- segResult{i: job.i, err: fmt.Errorf("分片超过 128 MiB")}
					}
					continue
				}
				results <- segResult{i: job.i, n: n}
			}
		}()
	}
	go func() {
		for i, u := range uris {
			jobs <- segJob{i: i, u: u}
		}
		close(jobs)
	}()
	go func() {
		wg.Wait()
		close(results)
	}()
	var firstErr error
	done := make(map[int]bool)
	for res := range results {
		if res.err != nil && firstErr == nil {
			firstErr = res.err
		}
		if res.n > 0 && !done[res.i] {
			done[res.i] = true
			totalBytes += res.n
		}
	}
	if firstErr != nil {
		return "", firstErr
	}
	task.DoneSegments, task.Bytes = len(uris), totalBytes
	if cp := a.db.GetDownload(task.ID); cp != nil && cp.Status == "running" {
		cp.DoneSegments = len(uris)
		cp.TotalSegments = len(uris)
		cp.Bytes = totalBytes
		if err := a.saveDownload(cp); err != nil {
			return "", err
		}
	}
	// Concatenate segments.
	merged := filepath.Join(dir, "merged.ts")
	out, err := os.Create(merged)
	if err != nil {
		return "", err
	}
	for i := range uris {
		if err := ctx.Err(); err != nil {
			out.Close()
			return "", err
		}
		f, oerr := os.Open(filepath.Join(dir, fmt.Sprintf("seg_%05d.ts", i)))
		if oerr != nil {
			out.Close()
			return "", oerr
		}
		_, cerr := io.Copy(out, downloadContextReader{ctx: ctx, r: f})
		f.Close()
		if cerr != nil {
			out.Close()
			return "", cerr
		}
	}
	if err := out.Close(); err != nil {
		return "", err
	}
	// Best-effort remux to MP4 when ffmpeg is available.
	ext := ".ts"
	finalSrc := merged
	if ff, lerr := exec.LookPath("ffmpeg"); lerr == nil {
		mp4 := filepath.Join(dir, "merged.mp4")
		cctx, ccancel := context.WithTimeout(ctx, 10*time.Minute)
		cmd := exec.CommandContext(cctx, ff, "-y", "-hide_banner", "-loglevel", "error", "-i", merged, "-c", "copy", "-bsf:a", "aac_adtstoasc", mp4)
		rmErr := cmd.Run()
		ccancel()
		if rmErr == nil {
			if st, serr := os.Stat(mp4); serr == nil && st.Size() > 0 {
				finalSrc = mp4
				ext = ".mp4"
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	// Cleanup segments to save space.
	for i := range uris {
		_ = os.Remove(filepath.Join(dir, fmt.Sprintf("seg_%05d.ts", i)))
	}
	if finalSrc != merged {
		_ = os.Remove(merged)
	}
	if ext == ".ts" {
		// Keep .ts extension; browsers with MPEG-TS support (Safari) or local players can play it.
		_ = finalSrc
	}
	rel, err := a.finalizeDownloadFile(task, finalSrc, ext)
	if err != nil {
		return "", err
	}
	return rel, nil
}

func (a *App) dlFetchPlaylist(ctx context.Context, target string, headers map[string]string) (string, string, error) {
	req, err := a.newDownloadRequest(ctx, target, headers)
	if err != nil {
		return "", "", err
	}
	resp, err := a.gw.client.Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return "", "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, (8<<20)+1))
	if len(b) > 8<<20 {
		return "", "", fmt.Errorf("播放清单超过 8 MiB")
	}
	if err != nil {
		return "", "", err
	}
	return string(b), resp.Request.URL.String(), nil
}

func (a *App) addDownloadSource(task *DownloadTask, relRef string) {
	db := a.db
	db.mu.Lock()
	defer db.mu.Unlock()
	t := db.data.Titles[task.TitleID]
	if t == nil {
		t = &Title{
			ID: task.TitleID, Title: task.TitleName, SkillID: "downloads", SkillName: "离线下载",
			Description: "离线下载保存的影片", Tags: []string{"离线下载"}, UpdatedAt: time.Now(),
		}
		db.data.Titles[t.ID] = t
	}
	epName := task.EpisodeName
	if epName == "" {
		epName = "正片"
	}
	sid := "dl-" + task.ID
	label := task.SourceLabel + " · 离线"
	if task.SourceLabel == "" {
		label = "离线下载"
	}
	db.data.Sources[sid] = &Source{
		ID: sid, TitleID: task.TitleID, SkillID: "downloads", Label: label, Kind: "local",
		URL: relRef, Quality: "离线", Notes: "已下载到 NAS 本地，可直接播放",
		Enabled: true, InSkill: true, Episodes: []Episode{{Name: epName, URL: relRef}},
	}
	db.saveCoreLocked()
}

func (a *App) removeDownloadSource(taskID, localRef string) {
	var h = func(s string) string {
		sum := sha1.Sum([]byte(s))
		return hex.EncodeToString(sum[:])
	}
	_ = h
	db := a.db
	db.mu.Lock()
	defer db.mu.Unlock()
	delete(db.data.Sources, "dl-"+taskID)
	db.saveCoreLocked()
	// Remove the physical file when it lives under media/downloads.
	if strings.HasPrefix(localRef, "local:") {
		rel := strings.TrimPrefix(localRef, "local:")
		if strings.HasPrefix(rel, "downloads/") {
			if p, ok := mediaPath(a.mediaDir, localRef); ok {
				_ = os.Remove(p)
			}
		}
	}
}

func (a *App) handleDownloadsListSort() []*DownloadTask {
	list := a.db.ListDownloads()
	sort.SliceStable(list, func(i, j int) bool { return list[i].CreatedAt.After(list[j].CreatedAt) })
	return list
}
