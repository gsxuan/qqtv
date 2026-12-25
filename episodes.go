package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode"
)

var episodeNumberRe = regexp.MustCompile(`^(?:第([0-9]+)(?:集|话|期)|(?:ep|episode|e)[._:-]?([0-9]+)|([0-9]+))$`)
var episodeSeasonRe = regexp.MustCompile(`^(?:s([0-9]+)[._:-]?e([0-9]+)|season([0-9]+)[._:-]?episode([0-9]+)|第([0-9]+)季第?([0-9]+)(?:集|话|期))$`)

func episodeNumber(s string) string {
	s = strings.TrimLeft(s, "0")
	if s == "" {
		return "0"
	}
	return s
}

// Only explicit whole-label episode numbers are aliases. Season numbers and
// qualifiers (trailers, extras, parts, etc.) must not disappear during matching.
func normalizeEpisodeName(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		if r >= '０' && r <= '９' {
			return '0' + r - '０'
		}
		return unicode.ToLower(r)
	}, s)
	if s == "" {
		return ""
	}
	if m := episodeSeasonRe.FindStringSubmatch(s); m != nil {
		for i := 1; i < len(m); i += 2 {
			if m[i] != "" {
				return "season:" + episodeNumber(m[i]) + ":episode:" + episodeNumber(m[i+1])
			}
		}
	}
	if m := episodeNumberRe.FindStringSubmatch(s); m != nil {
		for _, number := range m[1:] {
			if number != "" {
				return "episode:" + episodeNumber(number)
			}
		}
	}
	return "label:" + s
}

// A supplied name is always strict, even without the flag. Strict cross-source
// selection requires a name, never an index (indexes are source-local).
func selectEpisodeIndex(eps []Episode, idx *int, name string, strictEpisode bool) (int, error) {
	if strictEpisode || name != "" {
		if len(eps) == 0 {
			return -1, fmt.Errorf("候选没有剧集列表，无法确认同一集")
		}
		nn := normalizeEpisodeName(name)
		if nn == "" {
			return -1, fmt.Errorf("跨源选择需要明确的剧集名称")
		}
		found := -1
		for i, e := range eps {
			if normalizeEpisodeName(e.Name) != nn {
				continue
			}
			if found >= 0 {
				return -1, fmt.Errorf("剧集名称重复，无法确认同一集：%s", name)
			}
			found = i
		}
		if found < 0 {
			return -1, fmt.Errorf("未找到同一集：%s", name)
		}
		return found, nil
	}
	n := len(eps)
	if n == 0 {
		return 0, nil
	}
	if idx != nil && *idx >= 0 && *idx < n {
		return *idx, nil
	}
	return n - 1, nil
}

type jsPlayRequest struct {
	Key  string
	Site *XptxSite
	Ext  json.RawMessage
}

type jsPlayResult struct {
	OK      bool
	URLs    []string
	Headers map[string]string
	Error   string
}

type xptxRunnerPlayinfoManyResp struct {
	OK      bool   `json:"ok"`
	Error   string `json:"error"`
	Results []struct {
		Key     string            `json:"key"`
		OK      bool              `json:"ok"`
		URLs    []string          `json:"urls"`
		Headers map[string]string `json:"headers"`
		Error   string            `json:"error"`
	} `json:"results"`
}

// resolveJSPlayBatch resolves playback URLs for JS-extension episodes in one
// Node runner process (getPlayinfo per target, concurrently inside node).
func (a *App) resolveJSPlayBatch(ctx context.Context, reqs []jsPlayRequest, timeout time.Duration) (map[string]jsPlayResult, error) {
	out := make(map[string]jsPlayResult, len(reqs))
	targets := make([]map[string]any, 0, len(reqs))
	for _, r := range reqs {
		if r.Site == nil {
			out[r.Key] = jsPlayResult{Error: "源站不存在或已移除"}
			continue
		}
		ext := r.Ext
		if len(bytes.TrimSpace(ext)) == 0 {
			ext = json.RawMessage(`{}`)
		}
		targets = append(targets, map[string]any{
			"key": r.Key, "site": toRunnerSite(r.Site), "ext": ext,
		})
	}
	if len(targets) == 0 {
		return out, nil
	}
	req := map[string]any{
		"op": "playinfo_many", "targets": targets, "cacheDir": a.xptxRunnerCacheDir(),
	}
	raw, err := a.runXptxNode(ctx, req, timeout)
	if err != nil {
		return out, err
	}
	var resp xptxRunnerPlayinfoManyResp
	if err := json.Unmarshal(raw, &resp); err != nil {
		return out, fmt.Errorf("runner 返回解析失败")
	}
	if !resp.OK {
		msg := resp.Error
		if msg == "" {
			msg = "播放地址解析失败"
		}
		return out, fmt.Errorf("%s", msg)
	}
	for _, r := range resp.Results {
		out[r.Key] = jsPlayResult{OK: r.OK, URLs: r.URLs, Headers: r.Headers, Error: r.Error}
	}
	return out, nil
}

type sessionItemReq struct {
	SourceID      string `json:"sourceId"`
	EpisodeIndex  *int   `json:"episodeIndex,omitempty"`
	EpisodeName   string `json:"episodeName,omitempty"`
	StrictEpisode bool   `json:"strictEpisode,omitempty"`
}

type sessionOut struct {
	SourceID     string `json:"sourceId"`
	PlayURL      string `json:"playUrl,omitempty"`
	ProbeURL     string `json:"probeUrl,omitempty"`
	EpisodeIndex int    `json:"episodeIndex"`
	EpisodeName  string `json:"episodeName,omitempty"`
	EpisodeCount int    `json:"episodeCount,omitempty"`
	Error        string `json:"error,omitempty"`
}

// handleCreateSessions creates playback sessions, resolving JS URLs lazily.
// Single-source index/default selection remains source-local (default = latest).
// Multi-source requests and supplied names require a unique same-episode match.
func (a *App) handleCreateSessions(w http.ResponseWriter, r *http.Request) {
	var body struct {
		SourceIDs     []string         `json:"sourceIds"`
		Items         []sessionItemReq `json:"items"`
		StrictEpisode bool             `json:"strictEpisode,omitempty"`
	}
	if err := readJSON(r, &body, 1<<20); err != nil {
		writeErr(w, 400, "请求格式错误")
		return
	}
	items := body.Items
	for _, sid := range body.SourceIDs {
		items = append(items, sessionItemReq{SourceID: sid})
	}
	if len(items) == 0 {
		writeJSON(w, 200, map[string]any{"sessions": []sessionOut{}})
		return
	}
	if len(items) > 32 {
		items = items[:32]
	}

	type plan struct {
		src         *Source
		immediate   bool
		idx         int
		ep          Episode
		jsKey       string
		needResolve bool
		out         sessionOut
	}
	plans := make([]plan, 0, len(items))
	var jsReqs []jsPlayRequest
	for i, it := range items {
		p := plan{out: sessionOut{SourceID: it.SourceID, EpisodeIndex: -1}}
		src := a.db.GetSource(strings.TrimSpace(it.SourceID))
		if src == nil || !src.Enabled {
			p.out.Error = "资源不存在或未启用"
			plans = append(plans, p)
			continue
		}
		p.src = src
		strictEpisode := body.StrictEpisode || it.StrictEpisode || len(items) > 1 && len(src.Episodes) > 0
		idx, err := selectEpisodeIndex(src.Episodes, it.EpisodeIndex, it.EpisodeName, strictEpisode)
		if err != nil {
			p.out.Error = err.Error()
			plans = append(plans, p)
			continue
		}
		if len(src.Episodes) == 0 {
			p.immediate = true
			plans = append(plans, p)
			continue
		}
		ep := src.Episodes[idx]
		p.idx, p.ep = idx, ep
		p.out.EpisodeIndex = idx
		p.out.EpisodeName = ep.Name
		p.out.EpisodeCount = len(src.Episodes)
		target := strings.TrimSpace(ep.URL)
		if target == "" && idx == 0 && len(src.Episodes) > 1 {
			target = strings.TrimSpace(src.URL)
		}
		p.ep.URL = target
		if target == "" {
			_, site, ok := a.findXptxSite(src.SiteKey)
			if !ok {
				p.out.Error = "源站配置已变更，无法解析该剧集播放地址"
				plans = append(plans, p)
				continue
			}
			key := fmt.Sprintf("s%d", i)
			jsReqs = append(jsReqs, jsPlayRequest{Key: key, Site: site, Ext: ep.Ext})
			p.jsKey = key
			p.needResolve = true
		}
		plans = append(plans, p)
	}

	var resolved map[string]jsPlayResult
	if len(jsReqs) > 0 {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 30*time.Second)
		resolved, _ = a.resolveJSPlayBatch(ctx, jsReqs, 24*time.Second)
		cancel()
	}

	out := make([]sessionOut, 0, len(plans))
	for _, p := range plans {
		if p.out.Error != "" || p.src == nil {
			out = append(out, p.out)
			continue
		}
		if p.immediate {
			s, err := a.gw.CreateSession(p.src.ID)
			if err != nil {
				p.out.Error = err.Error()
				out = append(out, p.out)
				continue
			}
			p.out.PlayURL = "/g/" + s.Token + "/start"
			p.out.ProbeURL = "/g/" + s.Token + "/probe"
			out = append(out, p.out)
			continue
		}
		target := strings.TrimSpace(p.ep.URL)
		headers := p.src.Headers
		kind := p.src.Kind
		if p.needResolve {
			res := resolved[p.jsKey]
			if (res.Error != "" || len(res.URLs) == 0) && p.idx == 0 && strings.TrimSpace(p.src.URL) != "" {
				// Fall back to the URL resolved when the title was opened.
				target = strings.TrimSpace(p.src.URL)
			} else if len(res.URLs) == 0 {
				p.out.Error = res.Error
				if p.out.Error == "" {
					p.out.Error = "剧集播放地址解析失败"
				}
				out = append(out, p.out)
				continue
			} else {
				target = res.URLs[0]
				if hdr := sanitizeSourceHeaders(res.Headers); len(hdr) > 0 {
					headers = mergeHeaders(p.src.Headers, hdr)
				}
			}
		}
		if target == "" {
			p.out.Error = "剧集播放地址为空"
			out = append(out, p.out)
			continue
		}
		if target != p.src.URL {
			kind = detectKind(target)
		}
		s, err := a.gw.CreateSessionTarget(p.src.ID, kind, target, headers, p.idx, p.ep.Name)
		if err != nil {
			p.out.Error = err.Error()
			out = append(out, p.out)
			continue
		}
		p.out.PlayURL = "/g/" + s.Token + "/start"
		p.out.ProbeURL = "/g/" + s.Token + "/probe"
		out = append(out, p.out)
	}
	writeJSON(w, 200, map[string]any{"sessions": out})
}
