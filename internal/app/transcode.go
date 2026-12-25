package app

// FFmpeg 按需转码：当源流编码浏览器不兼容（或用户显式要求转码）时，
// 通过 ffmpeg 将 HLS/MP4 源实时转码为兼容格式并流式输出。借鉴 Jellyfin 的
// 服务端转码思路，但保持轻量——不做硬件加速后端矩阵，仅走 ffmpeg 命令行。

import (
	"net/http"
	"os/exec"
	"strings"
)

// transcodeAvailable 检测 ffmpeg 是否可用。
func transcodeAvailable() bool {
	_, err := exec.LookPath("ffmpeg")
	return err == nil
}

// serveTranscode 将源流转码为 HLS（fMP4 分片）并流式回放。
// 参数：/g/<token>/transcode  —— 直接输出转码后的媒体流（HLS 主清单后接分片）。
// 为简化，这里转码为 MP4（fragmented）直出，兼容主流浏览器 MSE 播放。
func (g *Gateway) serveTranscode(w http.ResponseWriter, r *http.Request, sess *Session) {
	if !transcodeAvailable() {
		http.Error(w, "服务端未安装 ffmpeg，无法转码", http.StatusNotImplemented)
		return
	}
	target := strings.TrimSpace(sess.URL)
	if target == "" {
		if src := g.app.db.GetSource(sess.SourceID); src != nil {
			target = src.URL
		}
	}
	if target == "" || (!strings.HasPrefix(target, "http://") && !strings.HasPrefix(target, "https://")) {
		http.Error(w, "bad source url", http.StatusBadRequest)
		return
	}
	// 转码为 H.264/AAC 的 fMP4，流式输出（HLS 分片更利于拖动，但 fMP4 更简单兼容）。
	args := []string{
		"-hide_banner", "-loglevel", "error",
		"-i", target,
		"-c:v", "libx264", "-preset", "veryfast", "-crf", "23",
		"-c:a", "aac", "-b:a", "128k",
		"-movflags", "frag_keyframe+empty_moov+default_base_moof",
		"-f", "mp4", "pipe:1",
	}
	cmd := exec.CommandContext(r.Context(), "ffmpeg", args...)
	cmd.Stdout = w
	cmd.Stderr = nil // 已用 -loglevel error 抑制
	w.Header().Set("Content-Type", "video/mp4")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(200)
	if err := cmd.Run(); err != nil {
		// 流已开始，无法再改状态码；仅记录（由日志中间件捕获）。
		return
	}
}

// transcodeStatus 返回转码能力与 ffmpeg 版本（供前端探测）。
func (a *App) handleTranscodeStatus(w http.ResponseWriter, r *http.Request) {
	avail := transcodeAvailable()
	ver := ""
	if avail {
		if out, err := exec.Command("ffmpeg", "-version").Output(); err == nil {
			// 首行形如 "ffmpeg version 6.1.1 ..."
			if line := strings.SplitN(string(out), "\n", 2); len(line) > 0 {
				ver = strings.TrimSpace(strings.TrimPrefix(line[0], "ffmpeg version "))
			}
		}
	}
	writeJSON(w, 200, map[string]any{"available": avail, "version": ver})
}

// parseQuality 解析 ?quality= 转码质量参数（预留）。
func parseQualityParam(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "low":
		return "28"
	case "high":
		return "20"
	default:
		return "23"
	}
}
