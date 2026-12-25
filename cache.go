package main

import (
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
)

func dirTreeStats(root string) (int64, int) {
	var bytes int64
	files := 0
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d == nil || d.IsDir() || d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if info, infoErr := d.Info(); infoErr == nil {
			bytes += info.Size()
			files++
		}
		return nil
	})
	return bytes, files
}

func (a *App) cacheView() map[string]any {
	segBytes, segFiles := dirTreeStats(filepath.Join(a.root, "cache", "segments"))
	dlDiskBytes, dlFiles := dirTreeStats(filepath.Join(a.mediaDir, "downloads"))
	items := a.db.ListDownloads()
	byStatus := map[string]int{}
	done := 0
	active := 0
	var taskBytes int64
	for _, d := range items {
		if d == nil {
			continue
		}
		byStatus[d.Status]++
		switch d.Status {
		case "done":
			done++
			if d.Bytes > 0 {
				taskBytes += d.Bytes
			}
		case "queued", "running":
			active++
		}
	}
	limitMB := a.db.GetPlayback().segmentCacheMB()
	return map[string]any{
		"segmentCache": map[string]any{
			"bytes":   segBytes,
			"files":   segFiles,
			"limitMB": limitMB,
			"enabled": limitMB > 0,
		},
		"downloads": map[string]any{
			"total":     len(items),
			"done":      done,
			"active":    active,
			"bytes":     taskBytes,
			"diskBytes": dlDiskBytes,
			"files":     dlFiles,
			"byStatus":  byStatus,
		},
		"totalBytes":    segBytes + dlDiskBytes,
		"maxConcurrent": 2,
		"maxPending":    maxPendingDownloads,
	}
}

func (a *App) clearSegmentCache() (int, int64, error) {
	dir := filepath.Join(a.root, "cache", "segments")
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return 0, 0, nil
	}
	if err != nil {
		return 0, 0, err
	}
	a.gw.cacheDiskMu.Lock()
	defer a.gw.cacheDiskMu.Unlock()
	a.gw.cacheDir = dir
	a.gw.cacheBytes = 0
	a.gw.cacheKnown = true
	removed := 0
	var freed int64
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		if info, infoErr := entry.Info(); infoErr == nil {
			freed += info.Size()
		}
		if removeErr := os.Remove(filepath.Join(dir, entry.Name())); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
			return removed, freed, removeErr
		}
		removed++
	}
	return removed, freed, nil
}

func (a *App) clearFinishedDownloads() (int, int64, error) {
	before, _ := dirTreeStats(filepath.Join(a.mediaDir, "downloads"))
	removed := 0
	for _, task := range a.db.ListDownloads() {
		if task == nil || task.Status == "queued" || task.Status == "running" {
			continue
		}
		if task.ID == "" {
			continue
		}
		if task.LocalRef != "" {
			a.removeDownloadSource(task.ID, task.LocalRef)
		} else {
			a.removeDownloadSource(task.ID, "")
		}
		_ = os.RemoveAll(filepath.Join(a.mediaDir, "downloads", task.ID))
		a.db.DeleteDownload(task.ID)
		removed++
	}
	if removed > 0 {
		if err := a.db.FlushPersistence(); err != nil {
			return removed, 0, err
		}
	}
	after, _ := dirTreeStats(filepath.Join(a.mediaDir, "downloads"))
	freed := before - after
	if freed < 0 {
		freed = 0
	}
	return removed, freed, nil
}

func (a *App) handleCache(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "不支持的方法")
		return
	}
	writeJSON(w, http.StatusOK, a.cacheView())
}

func (a *App) handleClearSegmentCache(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		writeErr(w, http.StatusMethodNotAllowed, "不支持的方法")
		return
	}
	removed, freed, err := a.clearSegmentCache()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "清理分片缓存失败: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "scope": "segments", "removed": removed, "freedBytes": freed, "cache": a.cacheView(),
	})
}

func (a *App) handleClearFinishedDownloads(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		writeErr(w, http.StatusMethodNotAllowed, "不支持的方法")
		return
	}
	removed, freed, err := a.clearFinishedDownloads()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "清理缓存视频失败: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "scope": "downloads", "removed": removed, "freedBytes": freed, "cache": a.cacheView(),
	})
}
