package main

import (
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// handleImportTVBox imports a TVBox config (JSON) and converts supported sites
// (type 1 macCMS API and type 3 XPTX csp_* JS extensions) into a Skill file.
func (a *App) handleImportTVBox(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name    string          `json:"name"`
		URL     string          `json:"url"`
		Content json.RawMessage `json:"content"`
	}
	if err := decodeJSONBody(r, &body, 8<<20); err != nil {
		writeErr(w, 400, "请求格式错误")
		return
	}
	var raw []byte
	if len(body.Content) > 0 && strings.TrimSpace(string(body.Content)) != "null" {
		trim := strings.TrimSpace(string(body.Content))
		if strings.HasPrefix(trim, `"`) {
			// Content may be a JSON string containing the config.
			var s string
			if json.Unmarshal(body.Content, &s) == nil {
				raw = []byte(s)
			} else {
				raw = body.Content
			}
		} else {
			raw = body.Content
		}
	} else if u := strings.TrimSpace(body.URL); u != "" {
		if !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
			writeErr(w, 400, "地址必须以 http:// 或 https:// 开头")
			return
		}
		b, err := a.xptxHTTPGet(r.Context(), u, nil, 15*time.Second, 4<<20)
		if err != nil {
			writeErr(w, 502, "拉取 TVBox 配置失败："+err.Error())
			return
		}
		raw = b
	} else {
		writeErr(w, 400, "缺少 content 或 url")
		return
	}
	raw = []byte(strings.TrimPrefix(string(raw), "\uFEFF"))
	var cfg struct {
		Sites []struct {
			Key        string          `json:"key"`
			Name       string          `json:"name"`
			Type       int             `json:"type"`
			API        string          `json:"api"`
			Ext        json.RawMessage `json:"ext"`
			Searchable json.RawMessage `json:"searchable"`
			Timeout    int             `json:"timeout"`
			Hide       json.RawMessage `json:"hide"`
		} `json:"sites"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		writeErr(w, 400, "TVBox 配置 JSON 解析失败："+err.Error())
		return
	}
	if len(cfg.Sites) == 0 {
		writeErr(w, 400, "配置中没有 sites")
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" {
		name = "TVBox 导入"
	}
	skillID := "tvbox-" + slugify(name)
	if len(skillID) > 40 {
		skillID = skillID[:40]
	}
	var outSites []map[string]any
	skipped := 0
	seen := map[string]bool{}
	for _, s := range cfg.Sites {
		sname := strings.TrimSpace(s.Name)
		if sname == "" {
			sname = strings.TrimSpace(s.Key)
		}
		api := strings.TrimSpace(s.API)
		ext := rawJSONToString(s.Ext)
		var siteType int
		switch s.Type {
		case 1:
			if !strings.HasPrefix(api, "http://") && !strings.HasPrefix(api, "https://") {
				skipped++
				continue
			}
			siteType = 1
		case 3:
			if !strings.HasPrefix(ext, "http://") && !strings.HasPrefix(ext, "https://") {
				skipped++
				continue
			}
			siteType = 3
		default:
			skipped++
			continue
		}
		if sname == "" {
			skipped++
			continue
		}
		dk := fmt.Sprintf("%d|%s|%s", siteType, sname, api+ext)
		if seen[dk] {
			continue
		}
		seen[dk] = true
		site := map[string]any{"name": sname, "type": siteType, "api": api}
		if siteType == 3 {
			site["api"] = "csp_" + slugify(sname)
			site["ext"] = ext
		}
		if s.Timeout > 0 {
			site["timeout"] = s.Timeout
		}
		outSites = append(outSites, site)
	}
	if len(outSites) == 0 {
		writeErr(w, 400, "没有可导入的站点（仅支持 type 1 macCMS JSON 与 type 3 XPTX JS 扩展）")
		return
	}
	sf := map[string]any{
		"id":          skillID,
		"name":        name,
		"description": fmt.Sprintf("由 TVBox 配置导入：%d 个可用站点，跳过 %d 个不支持的站点", len(outSites), skipped),
		"type":        "xptx",
		"timeoutSec":  15,
		"sites":       outSites,
	}
	b, _ := json.MarshalIndent(sf, "", "  ")
	path := filepath.Join(a.skillsDir, skillID+".json")
	if err := os.WriteFile(path, b, 0644); err != nil {
		writeErr(w, 500, "写入 Skill 失败: "+err.Error())
		return
	}
	if err := a.LoadSkills(); err != nil {
		writeErr(w, 500, "加载 Skill 失败: "+err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "skillId": skillID, "name": name, "imported": len(outSites), "skipped": skipped})
}

// handleExportTVBox exports configured XPTX sites as TVBox JSON (format=tvbox),
// XPTX subscription JSON (format=xptx), or Base64-encoded subscription
// (format=base64 / format=base64json), with CORS enabled for cross-origin readers.
func (a *App) handleExportTVBox(w http.ResponseWriter, r *http.Request) {
	// 允许第三方工具（TVBox 客户端 / 订阅聚合器）跨域读取订阅。
	if origin := r.Header.Get("Origin"); origin != "" {
		w.Header().Set("Access-Control-Allow-Origin", origin)
		w.Header().Set("Vary", "Origin")
	}
	format := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format")))
	if format == "" {
		format = "tvbox"
	}
	skills := a.xptxSnapshot()
	sites := []map[string]any{}
	seen := map[string]bool{}
	for _, sk := range skills {
		if sk.Disabled {
			continue
		}
		for _, s := range sk.Sites {
			if !s.Enabled || s.Adult {
				continue
			}
			if s.Type != 1 && s.Type != 3 {
				continue
			}
			ext := ""
			if s.Type == 3 {
				ext = s.Ext
			}
			dk := fmt.Sprintf("%d|%s|%s|%s", s.Type, s.Name, s.API, ext)
			if seen[dk] {
				continue
			}
			seen[dk] = true
			item := map[string]any{"name": s.Name, "type": s.Type, "api": s.API}
			if s.Type == 3 {
				item["key"] = s.Name
				item["ext"] = ext
			}
			if s.TimeoutSec > 0 {
				item["timeout"] = s.TimeoutSec
			}
			if s.Type == 1 {
				item["searchable"] = 1
			}
			sites = append(sites, item)
		}
	}
	var payload any
	filename := "qqtv-tvbox-sites.json"
	base64Enc := false
	switch format {
	case "xptx":
		payload = map[string]any{"sites": sites}
		filename = "qqtv-xptx-sites.json"
	case "base64", "base64json":
		base64Enc = true
		payload = map[string]any{"sites": sites, "parses": []any{}, "flags": []string{"qq=1"}}
		filename = "qqtv-tvbox-sites.b64.txt"
	default:
		payload = map[string]any{"sites": sites, "parses": []any{}, "flags": []string{"qq=1"}}
	}
	b, _ := json.Marshal(payload)
	if base64Enc {
		enc := base64.StdEncoding.EncodeToString(b)
		if r.URL.Query().Get("download") == "1" {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
			w.WriteHeader(200)
			_, _ = w.Write([]byte(enc))
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "format": format, "siteCount": len(sites), "base64": enc})
		return
	}
	b, _ = json.MarshalIndent(payload, "", "  ")
	if r.URL.Query().Get("download") == "1" {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
		w.WriteHeader(200)
		_, _ = w.Write(b)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "format": format, "siteCount": len(sites), "data": payload, "downloadUrl": "/api/export/tvbox?format=" + format + "&download=1"})
}

// configHash returns a short stable hash used as a subscription version marker.
func configHash(b []byte) string {
	h := sha1.Sum(b)
	return hex.EncodeToString(h[:4])
}
