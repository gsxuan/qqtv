package main

// 进度条缩略图：按需用 ffmpeg 从视频流截取某一时间点的画面帧，返回 JPEG。
// ffmpeg 不可用或源不支持时返回 501，前端可优雅降级（不显示缩略图）。

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

func (a *App) registerThumbnailAPI(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/thumbnails", a.handleThumbnails)
}

func (a *App) handleThumbnails(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	srcID := strings.TrimSpace(q.Get("sourceId"))
	tstr := strings.TrimSpace(q.Get("t"))
	if srcID == "" || tstr == "" {
		writeErr(w, 400, "缺少 sourceId 或 t")
		return
	}
	t, err := strconv.ParseFloat(tstr, 64)
	if err != nil || t < 0 {
		writeErr(w, 400, "t 无效")
		return
	}
	var src *Source
	for _, s := range a.db.AllSources() {
		if s.ID == srcID {
			src = s
			break
		}
	}
	if src == nil || src.Kind == "local" {
		writeErr(w, 404, "源不存在或为本地文件")
		return
	}
	// 解析播放地址（HLS 取分片地址，MP4 用直链）。
	target := src.URL
	if src.Kind == "hls" {
		ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
		defer cancel()
		if tt, terr := a.gw.probeTargetForSource(ctx, src); terr == nil && tt != "" {
			target = tt
		}
	}
	ff, lerr := exec.LookPath("ffmpeg")
	if lerr != nil {
		writeErr(w, 501, "服务端未安装 ffmpeg，无法生成缩略图")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	// 单帧截取，限制输入读取与输出尺寸。
	args := []string{
		"-hide_banner", "-loglevel", "error",
		"-ss", fmt.Sprintf("%.2f", t),
		"-i", target,
		"-frames:v", "1",
		"-vf", "scale=320:-2",
		"-f", "image2", "-vcodec", "mjpeg", "-q:v", "5",
		"-",
	}
	cmd := exec.CommandContext(ctx, ff, args...)
	out, err := cmd.Output()
	if err != nil {
		writeErr(w, 502, "截取缩略图失败："+err.Error())
		return
	}
	if len(out) == 0 {
		writeErr(w, 502, "截取缩略图为空")
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	w.WriteHeader(200)
	_, _ = w.Write(out)
}

// ffmpegAvailable 供前端探测缩略图能力（可选）。
func ffmpegAvailable() error {
	_, err := exec.LookPath("ffmpeg")
	if err != nil {
		return errors.New("ffmpeg 不可用")
	}
	return nil
}
