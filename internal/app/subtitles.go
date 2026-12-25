package app

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ---------- subtitles ----------

func (a *App) subtitlesDir() string {
	return filepath.Join(a.db.dataDir, "subtitles")
}

func (a *App) findSubtitle(id string) *SubtitleRec {
	a.db.mu.RLock()
	defer a.db.mu.RUnlock()
	for _, list := range a.db.data.Subtitles {
		for _, s := range list {
			if s.ID == id {
				cp := *s
				return &cp
			}
		}
	}
	return nil
}

const (
	maxSubtitleBytes   = 2 << 20
	maxSubtitleRequest = 3 << 20
)

var subExtRe = regexp.MustCompile(`(?i)\.(srt|vtt|ass|ssa)$`)

func (a *App) handleSubtitles(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		titleID := strings.TrimSpace(r.URL.Query().Get("titleId"))
		if titleID == "" {
			writeErr(w, 400, "缺少 titleId")
			return
		}
		list := a.db.SubtitlesFor(titleID)
		out := make([]map[string]any, 0, len(list))
		for _, s := range list {
			item := map[string]any{
				"id": s.ID, "titleId": s.TitleID, "label": s.Label, "lang": s.Lang,
				"addedAt": s.AddedAt, "external": s.URL != "", "url": "/api/subtitles/file/" + s.ID,
			}
			out = append(out, item)
		}
		writeJSON(w, 200, map[string]any{"items": out})
	case http.MethodPost:
		ct := strings.ToLower(r.Header.Get("Content-Type"))
		if strings.HasPrefix(ct, "multipart/") {
			r.Body = http.MaxBytesReader(w, r.Body, maxSubtitleRequest)
			defer r.Body.Close()
			if r.ContentLength > maxSubtitleRequest {
				writeErr(w, 413, "上传请求不能超过 3 MiB")
				return
			}
			if err := r.ParseMultipartForm(maxSubtitleRequest); err != nil {
				var tooLarge *http.MaxBytesError
				if errors.As(err, &tooLarge) {
					writeErr(w, 413, "上传请求不能超过 3 MiB")
				} else {
					writeErr(w, 400, "无法解析上传表单")
				}
				return
			}
			if r.MultipartForm != nil {
				defer r.MultipartForm.RemoveAll()
			}
			// Include any multipart epilogue in the total request limit, also
			// for chunked requests without a Content-Length header.
			if _, err := io.Copy(io.Discard, r.Body); err != nil {
				var tooLarge *http.MaxBytesError
				if errors.As(err, &tooLarge) {
					writeErr(w, 413, "上传请求不能超过 3 MiB")
				} else {
					writeErr(w, 400, "读取上传请求失败")
				}
				return
			}
			titleID := strings.TrimSpace(r.FormValue("titleId"))
			if titleID == "" || a.db.GetTitle(titleID) == nil {
				writeErr(w, 404, "影片不存在")
				return
			}
			file, hdr, err := r.FormFile("file")
			if err != nil {
				writeErr(w, 400, "缺少字幕文件")
				return
			}
			defer file.Close()
			data, err := io.ReadAll(io.LimitReader(file, maxSubtitleBytes+1))
			if len(data) > maxSubtitleBytes {
				writeErr(w, 413, "字幕文件不能超过 2 MiB")
				return
			}
			if err != nil || len(data) == 0 {
				writeErr(w, 400, "读取字幕文件失败")
				return
			}
			ext := strings.ToLower(filepath.Ext(hdr.Filename))
			if ext == ".ssa" {
				ext = ".ass"
			}
			if ext != ".srt" && ext != ".vtt" && ext != ".ass" {
				writeErr(w, 400, "仅支持 .srt / .vtt / .ass 字幕")
				return
			}
			label := strings.TrimSpace(r.FormValue("label"))
			if label == "" {
				label = strings.TrimSuffix(hdr.Filename, filepath.Ext(hdr.Filename))
			}
			if len([]rune(label)) > 50 {
				label = string([]rune(label)[:50])
			}
			id := "sub-" + randomHex(5)
			if err := os.MkdirAll(a.subtitlesDir(), 0755); err != nil {
				writeErr(w, 500, "创建字幕目录失败")
				return
			}
			fileName := id + ext
			if err := os.WriteFile(filepath.Join(a.subtitlesDir(), fileName), data, 0644); err != nil {
				writeErr(w, 500, "保存字幕失败")
				return
			}
			rec := &SubtitleRec{
				ID: id, TitleID: titleID, Label: label, Lang: strings.TrimSpace(r.FormValue("lang")),
				File: fileName, Size: len(data), AddedAt: time.Now(),
			}
			a.db.AddSubtitle(rec)
			if !a.checkSecurityPersistence(w) {
				return
			}
			writeJSON(w, 200, map[string]any{"ok": true, "subtitle": rec, "url": "/api/subtitles/file/" + id})
			return
		}
		var body struct {
			TitleID string `json:"titleId"`
			Label   string `json:"label"`
			Lang    string `json:"lang"`
			URL     string `json:"url"`
		}
		if err := decodeJSONBody(r, &body, 1<<16); err != nil {
			writeErr(w, 400, "请求格式错误")
			return
		}
		body.TitleID = strings.TrimSpace(body.TitleID)
		body.URL = strings.TrimSpace(body.URL)
		if body.TitleID == "" || body.URL == "" {
			writeErr(w, 400, "缺少 titleId 或 url")
			return
		}
		if !strings.HasPrefix(body.URL, "http://") && !strings.HasPrefix(body.URL, "https://") {
			writeErr(w, 400, "字幕地址必须以 http:// 或 https:// 开头")
			return
		}
		if a.db.GetTitle(body.TitleID) == nil {
			writeErr(w, 404, "影片不存在")
			return
		}
		label := strings.TrimSpace(body.Label)
		if label == "" {
			label = "外链字幕"
		}
		if len([]rune(label)) > 50 {
			label = string([]rune(label)[:50])
		}
		rec := &SubtitleRec{
			ID: "sub-" + randomHex(5), TitleID: body.TitleID, Label: label,
			Lang: strings.TrimSpace(body.Lang), URL: body.URL, AddedAt: time.Now(),
		}
		a.db.AddSubtitle(rec)
		if !a.checkSecurityPersistence(w) {
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "subtitle": rec, "url": "/api/subtitles/file/" + rec.ID})
	case http.MethodDelete:
		titleID := strings.TrimSpace(r.URL.Query().Get("titleId"))
		id := r.PathValue("id")
		if id == "" {
			id = r.URL.Query().Get("id")
		}
		if titleID == "" || id == "" {
			writeErr(w, 400, "缺少 titleId 或 id")
			return
		}
		rec := a.findSubtitle(id)
		if rec == nil || rec.TitleID != titleID {
			writeErr(w, 404, "字幕不存在")
			return
		}
		ok := a.db.RemoveSubtitle(titleID, id)
		if !a.checkSecurityPersistence(w) {
			return
		}
		if !ok {
			writeErr(w, 404, "字幕不存在")
			return
		}
		if rec.File != "" {
			if err := os.Remove(filepath.Join(a.subtitlesDir(), filepath.Base(rec.File))); err != nil && !os.IsNotExist(err) {
				writeErr(w, 500, "删除字幕文件失败")
				return
			}
		}
		writeJSON(w, 200, map[string]any{"ok": true})
	default:
		writeErr(w, 405, "不支持的方法")
	}
}

var srtTimeRe = regexp.MustCompile(`(\d{2}:\d{2}:\d{2}),(\d{3})`)

// srtToVTT converts SubRip to WebVTT so browsers can use <track>.
func srtToVTT(data []byte) []byte {
	s := strings.TrimPrefix(string(data), "\uFEFF")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = srtTimeRe.ReplaceAllString(s, "$1.$2")
	if !strings.HasPrefix(strings.TrimSpace(s), "WEBVTT") {
		s = "WEBVTT\n\n" + s
	}
	return []byte(s)
}

func (a *App) handleSubtitleFile(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	rec := a.findSubtitle(id)
	if rec == nil {
		http.Error(w, "subtitle not found", http.StatusNotFound)
		return
	}
	var data []byte
	var ext string
	if rec.File != "" {
		ext = strings.ToLower(filepath.Ext(rec.File))
		b, err := os.ReadFile(filepath.Join(a.subtitlesDir(), filepath.Base(rec.File)))
		if err != nil {
			http.Error(w, "subtitle file missing", http.StatusNotFound)
			return
		}
		data = b
	} else if rec.URL != "" {
		ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, rec.URL, nil)
		if err != nil {
			http.Error(w, "bad subtitle url", http.StatusBadGateway)
			return
		}
		req.Header.Set("User-Agent", browserUA)
		resp, err := a.gw.client.Do(req)
		if err != nil {
			http.Error(w, "fetch subtitle failed", http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode >= 400 {
			http.Error(w, "upstream HTTP "+strconv.Itoa(resp.StatusCode), http.StatusBadGateway)
			return
		}
		data, _ = io.ReadAll(io.LimitReader(resp.Body, 3<<20))
		ext = strings.ToLower(filepath.Ext(strings.SplitN(rec.URL, "?", 2)[0]))
	} else {
		http.Error(w, "empty subtitle", http.StatusNotFound)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	switch {
	case ext == ".vtt":
		w.Header().Set("Content-Type", "text/vtt; charset=utf-8")
		_, _ = w.Write(bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF}))
	case ext == ".srt":
		w.Header().Set("Content-Type", "text/vtt; charset=utf-8")
		_, _ = w.Write(srtToVTT(data))
	default:
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write(data)
	}
}

// ---------- danmaku ----------

type biliD struct {
	P    string `xml:"p,attr"`
	Text string `xml:",chardata"`
}

func parseDanmakuBody(raw []byte) []DanmakuItem {
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}))
	if len(trimmed) == 0 {
		return nil
	}
	if trimmed[0] == '<' {
		var doc struct {
			Ds []biliD `xml:"d"`
		}
		dec := xml.NewDecoder(bytes.NewReader(trimmed))
		dec.Strict = false
		if dec.Decode(&doc) == nil && len(doc.Ds) > 0 {
			out := make([]DanmakuItem, 0, len(doc.Ds))
			for _, d := range doc.Ds {
				parts := strings.Split(d.P, ",")
				if len(parts) < 3 {
					continue
				}
				t, err := strconv.ParseFloat(parts[0], 64)
				if err != nil {
					continue
				}
				mode, _ := strconv.Atoi(parts[1])
				colorVal, _ := strconv.Atoi(parts[2])
				// B 站弹幕属性：time,mode,color,time_ms,like_count,...（第 5 字段为点赞数）
				like := 0
				if len(parts) > 4 {
					like, _ = strconv.Atoi(parts[4])
				}
				text := strings.TrimSpace(d.Text)
				if text == "" {
					continue
				}
				out = append(out, DanmakuItem{Time: round1(t), Text: trimText(text, 80), Mode: mode, Color: fmt.Sprintf("#%06x", colorVal&0xffffff), Like: like})
			}
			// 弹幕聚合：按点赞数降序（高赞弹幕优先展示）。
			sortDanmakuByLike(out)
			return out
		}
	}
	// JSON: array or {items|danmaku|data: [...]} with time/text fields.
	var arr []DanmakuItem
	if json.Unmarshal(trimmed, &arr) != nil {
		var wrap struct {
			Items   []DanmakuItem `json:"items"`
			Danmaku []DanmakuItem `json:"danmaku"`
			Data    []DanmakuItem `json:"data"`
		}
		if json.Unmarshal(trimmed, &wrap) == nil {
			if len(wrap.Items) > 0 {
				arr = wrap.Items
			} else if len(wrap.Danmaku) > 0 {
				arr = wrap.Danmaku
			} else {
				arr = wrap.Data
			}
		}
	}
	out := make([]DanmakuItem, 0, len(arr))
	for _, it := range arr {
		if strings.TrimSpace(it.Text) == "" {
			continue
		}
		if len(out) >= 5000 {
			break
		}
		it.LogText()
		out = append(out, it)
	}
	// 弹幕聚合：若源提供点赞数则按点赞降序。
	sortDanmakuByLike(out)
	return out
}

// sortDanmakuByLike 按点赞数降序排序（高赞弹幕优先），点赞数相同保持原顺序。
// 仅在存在非零点赞数时才重排，避免纯时间序弹幕被打乱。
func sortDanmakuByLike(items []DanmakuItem) {
	hasLike := false
	for _, it := range items {
		if it.Like > 0 {
			hasLike = true
			break
		}
	}
	if !hasLike {
		return
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].Like > items[j].Like })
}

func (d *DanmakuItem) LogText() {
	d.Text = trimText(d.Text, 80)
	if d.Color == "" {
		d.Color = "#ffffff"
	}
	if d.Time < 0 {
		d.Time = 0
	}
}

func (a *App) handleDanmaku(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		titleID := strings.TrimSpace(r.URL.Query().Get("titleId"))
		if titleID == "" {
			writeErr(w, 400, "缺少 titleId")
			return
		}
		cache := a.db.GetDanmakuCache(titleID)
		if cache == nil {
			writeJSON(w, 200, map[string]any{"titleId": titleID, "items": []DanmakuItem{}})
			return
		}
		writeJSON(w, 200, cache)
	case http.MethodPost:
		var body struct {
			TitleID string        `json:"titleId"`
			Episode string        `json:"episode"`
			URL     string        `json:"url"`
			Fetch   bool          `json:"fetch"`
			Items   []DanmakuItem `json:"items"`
			Xml     string        `json:"xml"`
		}
		if err := decodeJSONBody(r, &body, 4<<20); err != nil {
			writeErr(w, 400, "请求格式错误")
			return
		}
		body.TitleID = strings.TrimSpace(body.TitleID)
		if body.TitleID == "" {
			writeErr(w, 400, "缺少 titleId")
			return
		}
		var items []DanmakuItem
		switch {
		case strings.TrimSpace(body.Xml) != "":
			items = parseDanmakuBody([]byte(body.Xml))
		case len(body.Items) > 0:
			for _, it := range body.Items {
				if strings.TrimSpace(it.Text) == "" {
					continue
				}
				it.LogText()
				if len(items) < 5000 {
					items = append(items, it)
				}
			}
		case strings.TrimSpace(body.URL) != "" || body.Fetch:
			srcURL := strings.TrimSpace(body.URL)
			if srcURL == "" {
				tpl := strings.TrimSpace(a.db.GetPlayback().DanmakuAPI)
				if tpl == "" {
					// 未配置模板接口时，回退到内置公开源（弹弹play）。
					title := ""
					if t := a.db.GetTitle(body.TitleID); t != nil {
						title = t.Title
					}
					var derr error
					items, derr = a.dandanPlayFetch(r.Context(), title, body.Episode)
					if derr != nil {
						writeErr(w, 400, "未配置弹幕接口地址，且内置弹弹play 源拉取失败："+derr.Error()+"；可在播放设置中填写模板或直接粘贴弹幕 XML/JSON")
						return
					}
					srcURL = ""
				} else {
					title := ""
					if t := a.db.GetTitle(body.TitleID); t != nil {
						title = t.Title
					}
					srcURL = strings.NewReplacer("{title}", urlQueryEscape(title), "{episode}", urlQueryEscape(body.Episode)).Replace(tpl)
				}
			}
			if srcURL != "" {
				if !strings.HasPrefix(srcURL, "http://") && !strings.HasPrefix(srcURL, "https://") {
					writeErr(w, 400, "弹幕地址必须以 http:// 或 https:// 开头")
					return
				}
				raw, err := a.xptxHTTPGet(r.Context(), srcURL, nil, 12*time.Second, 4<<20)
				if err != nil {
					writeErr(w, 502, "拉取弹幕失败："+err.Error())
					return
				}
				items = parseDanmakuBody(raw)
				if len(items) == 0 {
					writeErr(w, 502, "弹幕内容为空或无法识别（支持 B 站 XML 与 JSON 数组）")
					return
				}
			}
		default:
			writeErr(w, 400, "缺少弹幕内容")
			return
		}
		cache := &DanmakuCache{TitleID: body.TitleID, Episode: body.Episode, Items: items, FetchedAt: time.Now()}
		a.db.SaveDanmakuCache(cache)
		if !a.checkSecurityPersistence(w) {
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "count": len(items), "cache": cache})
	default:
		writeErr(w, 405, "不支持的方法")
	}
}

func urlQueryEscape(s string) string {
	var b strings.Builder
	for _, c := range []byte(s) {
		switch {
		case (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.' || c == '~':
			b.WriteByte(c)
		default:
			b.WriteByte('%')
			const hexd = "0123456789ABCDEF"
			b.WriteByte(hexd[c>>4])
			b.WriteByte(hexd[c&0x0f])
		}
	}
	return b.String()
}
