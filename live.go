package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type LiveLine struct {
	ID            string `json:"id"`
	Label         string `json:"label"`
	Quality       string `json:"quality,omitempty"`
	Kind          string `json:"kind"`
	URL           string `json:"-"`
	Catchup       string `json:"-"`
	CatchupSource string `json:"-"`
	CatchupDays   int    `json:"-"`
}

type LiveSample struct {
	At     time.Time `json:"at"`
	OK     bool      `json:"ok"`
	TTFBMs int       `json:"ttfbMs"`
	Kbps   int       `json:"kbps"`
}

type LiveHealth struct {
	ChannelID string       `json:"channelId"`
	LineID    string       `json:"lineId"`
	Quality   string       `json:"quality,omitempty"`
	OK        bool         `json:"ok"`
	TTFBMs    int          `json:"ttfbMs"`
	TotalMs   int          `json:"totalMs"`
	Kbps      int          `json:"kbps"`
	Bytes     int          `json:"bytes"`
	Error     string       `json:"error,omitempty"`
	At        time.Time    `json:"at"`
	History   []LiveSample `json:"history,omitempty"`
}

type liveEpgSource struct {
	Name    string
	Ref     string
	Headers map[string]string
	Error   string
}

type LiveChannel struct {
	ID            string            `json:"id"`
	SkillID       string            `json:"skillId"`
	SkillName     string            `json:"skillName"`
	Name          string            `json:"name"`
	Group         string            `json:"group"`
	Logo          string            `json:"logo,omitempty"`
	TVGID         string            `json:"tvgId,omitempty"`
	EpgID         string            `json:"-"`
	URL           string            `json:"url"`
	Kind          string            `json:"kind"`
	Headers       map[string]string `json:"-"`
	Catchup       string            `json:"catchup,omitempty"`
	CatchupSource string            `json:"catchupSource,omitempty"`
	CatchupDays   int               `json:"catchupDays,omitempty"`
	Order         int               `json:"-"`
	Lines         []LiveLine        `json:"lines"`
}

type EpgProgram struct {
	ChannelID string `json:"channelId"`
	Title     string `json:"title"`
	Desc      string `json:"desc,omitempty"`
	Start     int64  `json:"start"`
	Stop      int64  `json:"stop"`
}

type LiveState struct {
	mu         sync.RWMutex
	channels   []*LiveChannel
	epg        map[string][]EpgProgram // key skillID+"|"+epgID
	epgAt      map[string]time.Time
	epgSources map[string]liveEpgSource
	health     map[string]LiveHealth
	probing    chan struct{}
}

func newLiveState() *LiveState {
	return &LiveState{
		epg: map[string][]EpgProgram{}, epgAt: map[string]time.Time{},
		epgSources: map[string]liveEpgSource{}, health: map[string]LiveHealth{},
		probing: make(chan struct{}, 1),
	}
}

func (a *App) setLiveData(channels []*LiveChannel, epg map[string][]EpgProgram, epgAt map[string]time.Time) {
	a.live.mu.Lock()
	a.live.channels = channels
	a.live.epg = epg
	a.live.epgAt = epgAt
	kept := map[string]LiveHealth{}
	for _, ch := range channels {
		for _, line := range liveLines(ch) {
			key := ch.ID + "|" + line.ID
			if h, ok := a.live.health[key]; ok {
				kept[key] = h
			}
		}
	}
	a.live.health = kept
	a.live.mu.Unlock()
}

func liveLines(ch *LiveChannel) []LiveLine {
	if len(ch.Lines) > 0 {
		return ch.Lines
	}
	h := sha1.Sum([]byte(ch.URL))
	return []LiveLine{{ID: "line-" + hex.EncodeToString(h[:6]), Label: "线路 1", URL: ch.URL, Kind: ch.Kind, Catchup: ch.Catchup, CatchupSource: ch.CatchupSource, CatchupDays: ch.CatchupDays}}
}

var (
	liveAttrRe = regexp.MustCompile(`([a-zA-Z0-9_-]+)="([^"]*)"`)
	xmltvDurRe = regexp.MustCompile(`^(\d{14})`)
)

func normalizeLiveQuality(q, label, rawURL string) string {
	q = strings.ToLower(strings.TrimSpace(q))
	switch q {
	case "4k", "2160p", "uhd":
		return "4k"
	case "1080p", "fhd":
		return "1080p"
	case "720p":
		return "720p"
	case "sd", "540p", "480p", "576p":
		return "sd"
	case "hd", "高清":
		return "hd"
	}
	lu := strings.ToLower(rawURL)
	switch {
	case strings.Contains(lu, "1080p"):
		return "1080p"
	case strings.Contains(lu, "720p"):
		return "720p"
	}
	ll := strings.ToLower(label)
	switch {
	case strings.Contains(ll, "4k"):
		return "4k"
	case strings.Contains(ll, "1080"):
		return "1080p"
	case strings.Contains(ll, "720"):
		return "720p"
	case strings.Contains(ll, "标清"):
		return "sd"
	case strings.Contains(ll, "高清"):
		return "hd"
	}
	return ""
}

func liveQualityRank(q string) int {
	switch q {
	case "4k":
		return 4
	case "1080p":
		return 3
	case "hd", "720p":
		return 2
	case "sd":
		return 1
	}
	return 0
}

// parseLivePlaylist parses M3U (#EXTINF) or TXT (#genre#) live playlists.
func parseLivePlaylist(content, skillID, skillName string, headers map[string]string) []*LiveChannel {
	content = strings.TrimPrefix(content, "\uFEFF")
	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	var out []*LiveChannel
	group := "默认分组"
	var pending *LiveChannel
	byID := map[string]*LiveChannel{}
	add := func(name, g, logo, tvg, rawURL, catchup, csrc string, days int, label, quality string) {
		name = strings.TrimSpace(name)
		rawURL = strings.TrimSpace(rawURL)
		if name == "" || rawURL == "" || (!strings.HasPrefix(rawURL, "http://") && !strings.HasPrefix(rawURL, "https://") && !strings.HasPrefix(rawURL, "rtmp://") && !strings.HasPrefix(rawURL, "rtsp://")) {
			return
		}
		if g == "" {
			g = group
		}
		h := sha1.Sum([]byte(skillID + "|" + g + "|" + name + "|" + tvg))
		id := "live-" + hex.EncodeToString(h[:6])
		lh := sha1.Sum([]byte(rawURL + "|" + catchup + "|" + csrc))
		line := LiveLine{ID: "line-" + hex.EncodeToString(lh[:6]), Label: strings.TrimSpace(label), Quality: normalizeLiveQuality(quality, label, rawURL), URL: rawURL, Kind: liveKind(rawURL), Catchup: catchup, CatchupSource: csrc, CatchupDays: days}
		ch := byID[id]
		if ch == nil {
			ch = &LiveChannel{ID: id, SkillID: skillID, SkillName: skillName, Name: name, Group: g, Logo: logo, TVGID: tvg, EpgID: tvg, URL: rawURL, Kind: line.Kind, Headers: headers, Catchup: catchup, CatchupSource: csrc, CatchupDays: days, Order: len(out)}
			if ch.EpgID == "" {
				ch.EpgID = name
			}
			byID[id] = ch
			out = append(out, ch)
		}
		for _, existing := range ch.Lines {
			if existing.ID == line.ID {
				return
			}
		}
		if len(ch.Lines) >= 8 {
			return
		}
		if line.Label == "" {
			line.Label = fmt.Sprintf("线路 %d", len(ch.Lines)+1)
		}
		ch.Lines = append(ch.Lines, line)
	}
	isM3U := strings.Contains(content, "#EXTINF") || strings.HasPrefix(strings.TrimSpace(content), "#EXTM3U")
	pendingLabel, pendingQuality := "", ""
	if isM3U {
		for _, raw := range lines {
			line := strings.TrimSpace(raw)
			if line == "" {
				continue
			}
			if strings.HasPrefix(line, "#EXTINF") {
				attrs := map[string]string{}
				for _, m := range liveAttrRe.FindAllStringSubmatch(line, -1) {
					attrs[strings.ToLower(m[1])] = m[2]
				}
				name := ""
				if i := strings.LastIndex(line, ","); i >= 0 {
					name = strings.TrimSpace(line[i+1:])
				}
				g := attrs["group-title"]
				if g == "" {
					g = group
				}
				days := 0
				if v, err := strconv.Atoi(attrs["catchup-days"]); err == nil {
					days = v
				}
				catchup := strings.ToLower(strings.TrimSpace(attrs["catchup"]))
				if catchup == "0" || catchup == "none" {
					catchup = ""
				}
				pending = &LiveChannel{
					Name: name, Group: g, Logo: attrs["tvg-logo"], TVGID: attrs["tvg-id"],
					Catchup: catchup, CatchupSource: attrs["catchup-source"], CatchupDays: days,
				}
				pendingLabel, pendingQuality = attrs["line-label"], attrs["quality"]
				continue
			}
			if strings.HasPrefix(line, "#") {
				continue
			}
			if pending != nil {
				add(pending.Name, pending.Group, pending.Logo, pending.TVGID, line, pending.Catchup, pending.CatchupSource, pending.CatchupDays, pendingLabel, pendingQuality)
				pending = nil
				pendingLabel, pendingQuality = "", ""
			}
		}
		return out
	}
	// TXT format: "分组,#genre#" then "频道名,URL" lines.
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.SplitN(line, ",", 2)
		if len(parts) != 2 {
			continue
		}
		name, rest := strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
		if strings.Contains(rest, "#genre#") {
			if name != "" {
				group = name
			}
			continue
		}
		for _, u := range strings.Split(rest, "#") {
			u = strings.TrimSpace(u)
			if u == "" {
				continue
			}
			label := ""
			if i := strings.Index(u, "$"); i > 0 {
				label, u = strings.TrimSpace(u[i+1:]), u[:i]
			}
			add(name, group, "", "", u, "", "", 0, label, "")
		}
	}
	return out
}

func liveKind(u string) string {
	lu := strings.ToLower(u)
	if i := strings.IndexAny(lu, "?#"); i >= 0 {
		lu = lu[:i]
	}
	switch {
	case strings.HasSuffix(lu, ".m3u8") || strings.HasSuffix(lu, ".m3u"):
		return "hls"
	case strings.HasSuffix(lu, ".flv"):
		return "flv"
	default:
		return "hls"
	}
}

type xmltvProgramme struct {
	Start   string `xml:"start,attr"`
	Stop    string `xml:"stop,attr"`
	Channel string `xml:"channel,attr"`
	Title   string `xml:"title"`
	Desc    string `xml:"desc"`
}

type xmltvDoc struct {
	Programmes []xmltvProgramme `xml:"programme"`
}

func parseXMLTVTime(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	if len(s) >= 14 {
		base := s[:14]
		tz := strings.TrimSpace(s[14:])
		if tz != "" {
			if t, err := time.Parse("20060102150405 -0700", base+" "+tz); err == nil {
				return t, true
			}
		}
		if t, err := time.ParseInLocation("20060102150405", base, time.Local); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

func parseXMLTV(body []byte) map[string][]EpgProgram {
	out := map[string][]EpgProgram{}
	body = bytes.TrimPrefix(body, []byte{0xEF, 0xBB, 0xBF})
	dec := xml.NewDecoder(bytes.NewReader(body))
	dec.Strict = false
	var cur *xmltvProgramme
	var curTag string
	var sb strings.Builder
	for {
		tok, err := dec.Token()
		if err != nil {
			if err != io.EOF {
				return nil
			}
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "programme":
				cur = &xmltvProgramme{}
				for _, a := range t.Attr {
					switch a.Name.Local {
					case "start":
						cur.Start = a.Value
					case "stop":
						cur.Stop = a.Value
					case "channel":
						cur.Channel = a.Value
					}
				}
				curTag = ""
			case "title", "desc":
				if cur != nil {
					curTag = t.Name.Local
					sb.Reset()
				}
			}
		case xml.CharData:
			if cur != nil && curTag != "" {
				sb.Write(t)
			}
		case xml.EndElement:
			if t.Name.Local == "title" && cur != nil && curTag == "title" {
				cur.Title = strings.TrimSpace(sb.String())
				curTag = ""
			} else if t.Name.Local == "desc" && cur != nil && curTag == "desc" {
				cur.Desc = strings.TrimSpace(sb.String())
				curTag = ""
			} else if t.Name.Local == "programme" && cur != nil {
				st, ok1 := parseXMLTVTime(cur.Start)
				sp, ok2 := parseXMLTVTime(cur.Stop)
				if ok1 && ok2 && sp.After(st) && cur.Channel != "" {
					out[cur.Channel] = append(out[cur.Channel], EpgProgram{
						ChannelID: cur.Channel, Title: cur.Title, Desc: trimText(cur.Desc, 300),
						Start: st.Unix(), Stop: sp.Unix(),
					})
				}
				cur = nil
			}
		}
	}
	for k := range out {
		list := out[k]
		sort.Slice(list, func(i, j int) bool { return list[i].Start < list[j].Start })
		out[k] = list
	}
	return out
}

func (a *App) readLiveEpg(ctx context.Context, ref string, headers map[string]string, timeout time.Duration) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if ref == "" {
		return nil, nil
	}
	var raw []byte
	var err error
	if strings.HasPrefix(ref, "local:") {
		p, ok := mediaPath(a.mediaDir, ref)
		if !ok {
			return nil, fmt.Errorf("非法本地 EPG 路径")
		}
		f, openErr := os.Open(p)
		if openErr != nil {
			return nil, openErr
		}
		defer f.Close()
		raw, err = io.ReadAll(io.LimitReader(f, (24<<20)+1))
		if len(raw) > 24<<20 {
			return nil, fmt.Errorf("EPG 文件超过 24 MiB")
		}
	} else {
		raw, err = a.xptxHTTPGet(ctx, ref, headers, timeout, 24<<20)
	}
	if err != nil {
		return nil, err
	}
	if len(raw) > 2 && raw[0] == 0x1f && raw[1] == 0x8b || strings.HasSuffix(strings.ToLower(ref), ".gz") {
		zr, zerr := gzip.NewReader(bytes.NewReader(raw))
		if zerr != nil {
			return nil, fmt.Errorf("EPG gzip 无效: %w", zerr)
		}
		defer zr.Close()
		raw, err = io.ReadAll(io.LimitReader(zr, (64<<20)+1))
		if err != nil {
			return nil, err
		}
		if len(raw) > 64<<20 {
			return nil, fmt.Errorf("EPG 解压后超过 64 MiB")
		}
	}
	return raw, ctx.Err()
}

// loadLiveSkill parses a live-type Skill into channels and EPG programs.
func (a *App) loadLiveSkill(ctx context.Context, sf *SkillFile) ([]*LiveChannel, map[string][]EpgProgram, time.Time, error) {
	ref := strings.TrimSpace(sf.URL)
	if ref == "" {
		ref = strings.TrimSpace(sf.Playlist)
	}
	if ref == "" {
		ref = strings.TrimSpace(sf.Path)
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, time.Time{}, err
	}
	if ref == "" && strings.TrimSpace(sf.PlaylistText) == "" {
		return nil, nil, time.Time{}, fmt.Errorf("缺少直播源地址或 playlistText")
	}
	content := []byte(sf.PlaylistText)
	var err error
	if ref == "" {
		if len(content) > 8<<20 {
			return nil, nil, time.Time{}, fmt.Errorf("直播源内容超过 8 MiB")
		}
	} else if strings.HasPrefix(ref, "local:") {
		p, ok := mediaPath(a.mediaDir, ref)
		if !ok {
			return nil, nil, time.Time{}, fmt.Errorf("非法本地路径")
		}
		content, err = os.ReadFile(p)
	} else {
		content, err = a.xptxHTTPGet(ctx, ref, sf.Headers, 15*time.Second, 8<<20)
	}
	if err != nil {
		return nil, nil, time.Time{}, fmt.Errorf("拉取直播源失败: %v", err)
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, time.Time{}, err
	}
	chans := parseLivePlaylist(string(content), sf.ID, sf.Name, sf.Headers)
	if len(chans) == 0 {
		return nil, nil, time.Time{}, fmt.Errorf("直播源中没有解析到频道")
	}
	epg := map[string][]EpgProgram{}
	epgAt := time.Time{}
	if strings.TrimSpace(sf.Epg) != "" {
		if raw, eerr := a.readLiveEpg(ctx, sf.Epg, sf.Headers, 20*time.Second); eerr == nil && len(raw) > 0 {
			parsed := parseXMLTV(raw)
			for id, list := range parsed {
				epg[sf.ID+"|"+id] = list
			}
			if len(parsed) > 0 {
				epgAt = time.Now()
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, time.Time{}, err
	}
	return chans, epg, epgAt, nil
}

func (a *App) liveProgramsFor(ch *LiveChannel) []EpgProgram {
	if a.live == nil || ch == nil {
		return nil
	}
	a.live.mu.RLock()
	defer a.live.mu.RUnlock()
	if list := a.live.epg[ch.SkillID+"|"+ch.EpgID]; len(list) > 0 {
		return append([]EpgProgram(nil), list...)
	}
	if list := a.live.epg[ch.SkillID+"|"+ch.Name]; len(list) > 0 {
		return append([]EpgProgram(nil), list...)
	}
	return nil
}

func (a *App) handleLiveChannels(w http.ResponseWriter, r *http.Request) {
	now := time.Now().Unix()
	groupFilter := strings.TrimSpace(r.URL.Query().Get("group"))
	a.live.mu.RLock()
	chans := append([]*LiveChannel(nil), a.live.channels...)
	epgAt := make(map[string]time.Time, len(a.live.epgAt))
	for id, at := range a.live.epgAt {
		epgAt[id] = at
	}
	health := make([]LiveHealth, 0, len(a.live.health))
	for _, h := range a.live.health {
		if time.Since(h.At) < 5*time.Minute || len(h.History) > 0 {
			health = append(health, h)
		}
	}
	epgIssues := []map[string]string{}
	for _, src := range a.live.epgSources {
		if src.Error != "" {
			epgIssues = append(epgIssues, map[string]string{"name": src.Name, "error": src.Error})
		}
	}
	epgCount := 0
	for _, l := range a.live.epg {
		epgCount += len(l)
	}
	a.live.mu.RUnlock()

	type chView struct {
		*LiveChannel
		Now    *EpgProgram `json:"now,omitempty"`
		Next   *EpgProgram `json:"next,omitempty"`
		HasEpg bool        `json:"hasEpg"`
	}
	groupsOrder := []string{}
	groupSet := map[string]bool{}
	byGroup := map[string][]chView{}
	for _, ch := range chans {
		if groupFilter != "" && ch.Group != groupFilter {
			continue
		}
		if !groupSet[ch.Group] {
			groupSet[ch.Group] = true
			groupsOrder = append(groupsOrder, ch.Group)
		}
		v := chView{LiveChannel: ch}
		progs := a.liveProgramsFor(ch)
		if len(progs) > 0 {
			v.HasEpg = true
			for i := range progs {
				p := progs[i]
				if p.Start <= now && now < p.Stop {
					pv := p
					v.Now = &pv
					if i+1 < len(progs) {
						nv := progs[i+1]
						v.Next = &nv
					}
					break
				}
			}
			if v.Now == nil {
				for i := range progs {
					if progs[i].Start > now {
						nv := progs[i]
						v.Next = &nv
						break
					}
				}
			}
		}
		byGroup[ch.Group] = append(byGroup[ch.Group], v)
	}
	type groupView struct {
		Name     string   `json:"name"`
		Channels []chView `json:"channels"`
	}
	groups := make([]groupView, 0, len(groupsOrder))
	for _, g := range groupsOrder {
		groups = append(groups, groupView{Name: g, Channels: byGroup[g]})
	}
	epgUpdated := ""
	for _, t := range epgAt {
		if !t.IsZero() && (epgUpdated == "" || t.After(parseRFC3339Safe(epgUpdated))) {
			epgUpdated = t.Format(time.RFC3339)
		}
	}
	type skillIssue struct {
		Name  string `json:"name"`
		Error string `json:"error"`
	}
	issues := []skillIssue{}
	for _, info := range a.db.SkillsList() {
		if info.Type == "live" && info.Error != "" {
			issues = append(issues, skillIssue{Name: info.Name, Error: info.Error})
		}
	}
	writeJSON(w, 200, map[string]any{
		"groups": groups, "total": len(chans), "epgPrograms": epgCount, "epgUpdatedAt": epgUpdated, "issues": issues, "health": health, "epgIssues": epgIssues,
	})
}

func parseRFC3339Safe(s string) time.Time {
	t, _ := time.Parse(time.RFC3339, s)
	return t
}

func (a *App) handleLiveEpg(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.URL.Query().Get("channelId"))
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	day := strings.TrimSpace(r.URL.Query().Get("date"))
	a.live.mu.RLock()
	var ch *LiveChannel
	for _, c := range a.live.channels {
		if c.ID == id || (id == "" && name != "" && c.Name == name) {
			ch = c
			break
		}
	}
	a.live.mu.RUnlock()
	if ch == nil {
		writeErr(w, 404, "频道不存在")
		return
	}
	progs := a.liveProgramsFor(ch)
	var dayStart, dayEnd int64
	if day != "" {
		if t, err := time.ParseInLocation("2006-01-02", day, time.Local); err == nil {
			dayStart = t.Unix()
			dayEnd = t.Add(24 * time.Hour).Unix()
		}
	}
	out := make([]EpgProgram, 0, len(progs))
	now := time.Now().Unix()
	for _, p := range progs {
		if dayStart > 0 && (p.Stop <= dayStart || p.Start >= dayEnd) {
			continue
		}
		out = append(out, p)
	}
	writeJSON(w, 200, map[string]any{
		"channelId": ch.ID, "name": ch.Name, "now": now,
		"programs": out, "catchup": ch.Catchup != "" && (ch.CatchupSource != "" || ch.Catchup == "append" || ch.Catchup == "default"),
		"catchupDays": ch.CatchupDays,
	})
}

var xmltvFmtRe = regexp.MustCompile(`\$\{\((b|e)\)([^}]+)\}`)

// buildCatchupURL builds a replay URL for a program.
func buildCatchupURL(ch *LiveChannel, start, stop int64) string {
	if ch == nil || (ch.CatchupSource == "" && ch.Catchup != "append" && ch.Catchup != "default") {
		return ""
	}
	base := ch.CatchupSource
	if base == "" {
		base = ch.URL
	}
	sep := "?"
	if strings.Contains(base, "?") {
		sep = "&"
	}
	if !strings.Contains(base, "${") && !strings.Contains(base, "$(") && !strings.Contains(base, "playseek") {
		return base + sep + "start=" + strconv.FormatInt(start, 10) + "&end=" + strconv.FormatInt(stop, 10)
	}
	st, en := time.Unix(start, 0), time.Unix(stop, 0)
	repl := strings.NewReplacer(
		"${start}", strconv.FormatInt(start, 10),
		"${end}", strconv.FormatInt(stop, 10),
		"${starttime}", strconv.FormatInt(start, 10),
		"${endtime}", strconv.FormatInt(stop, 10),
	)
	out := repl.Replace(base)
	out = xmltvFmtRe.ReplaceAllStringFunc(out, func(m string) string {
		sub := xmltvFmtRe.FindStringSubmatch(m)
		if len(sub) < 3 {
			return m
		}
		tm := st
		if sub[1] == "e" {
			tm = en
		}
		return tm.Format(sub[2])
	})
	return out
}

func (a *App) handleLiveSession(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ChannelID string `json:"channelId"`
		LineID    string `json:"lineId,omitempty"`
		Start     int64  `json:"start,omitempty"`
		Stop      int64  `json:"stop,omitempty"`
	}
	if err := decodeJSONBody(r, &body, 1<<16); err != nil {
		writeErr(w, 400, "请求格式错误")
		return
	}
	a.live.mu.RLock()
	var ch *LiveChannel
	for _, c := range a.live.channels {
		if c.ID == body.ChannelID {
			ch = c
			break
		}
	}
	var chosen LiveLine
	var lines []LiveLine
	if ch != nil {
		lines = liveLines(ch)
		chosen = lines[0]
		if body.LineID != "" {
			chosen = LiveLine{}
			for _, line := range lines {
				if line.ID == body.LineID {
					chosen = line
					break
				}
			}
		} else {
			best, bestQ, bestTTFB, bestKbps := -1, -1, 0, 0
			for i, line := range lines {
				h, ok := a.live.health[ch.ID+"|"+line.ID]
				if !ok || !h.OK || time.Since(h.At) >= 5*time.Minute {
					continue
				}
				q := liveQualityRank(line.Quality)
				if best < 0 || q > bestQ || (q == bestQ && (h.TTFBMs < bestTTFB || (h.TTFBMs == bestTTFB && h.Kbps > bestKbps))) {
					best, bestQ, bestTTFB, bestKbps = i, q, h.TTFBMs, h.Kbps
				}
			}
			if best >= 0 {
				chosen = lines[best]
			}
		}
	}
	a.live.mu.RUnlock()
	if ch == nil {
		writeErr(w, 404, "频道不存在")
		return
	}
	if chosen.ID == "" {
		writeErr(w, 404, "线路不存在")
		return
	}
	if body.Start < 0 || body.Stop < 0 || (body.Start == 0) != (body.Stop == 0) || (body.Start > 0 && body.Stop <= body.Start) {
		writeErr(w, 400, "回看时间无效")
		return
	}
	selected := *ch
	selected.URL, selected.Kind = chosen.URL, chosen.Kind
	selected.Catchup, selected.CatchupSource, selected.CatchupDays = chosen.Catchup, chosen.CatchupSource, chosen.CatchupDays
	ch = &selected
	target := ch.URL
	if body.Start > 0 && body.Stop > body.Start {
		cu := buildCatchupURL(ch, body.Start, body.Stop)
		if cu == "" {
			writeErr(w, 400, "该频道不支持回看")
			return
		}
		target = cu
	}
	kind := ch.Kind
	if kind == "" || strings.Contains(target, ".m3u8") || strings.Contains(target, ".m3u") {
		kind = liveKind(target)
	}
	if (!strings.HasPrefix(target, "http://") && !strings.HasPrefix(target, "https://")) || kind == "flv" {
		writeErr(w, 400, "浏览器直播仅支持 HTTP(S) HLS，暂不支持 RTMP、RTSP 或 FLV")
		return
	}
	sess := a.gw.CreateLiveSession(ch.Name, target, kind, ch.Headers)
	writeJSON(w, 200, map[string]any{
		"ok": true, "channelId": ch.ID, "name": ch.Name, "kind": kind,
		"playUrl": "/g/" + sess.Token + "/start", "probeUrl": "/g/" + sess.Token + "/probe",
		"catchup": body.Start > 0, "lineId": chosen.ID, "lines": lines,
	})
}

func (a *App) probeLiveLine(ctx context.Context, ch *LiveChannel, line LiveLine) LiveHealth {
	result := LiveHealth{ChannelID: ch.ID, LineID: line.ID, Quality: line.Quality, At: time.Now()}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	if (!strings.HasPrefix(line.URL, "http://") && !strings.HasPrefix(line.URL, "https://")) || line.Kind == "flv" {
		result.Error = "仅支持 HTTP(S) HLS"
		return result
	}
	started := time.Now()
	target, err := a.gw.resolveHLSSegment(ctx, line.URL, 0, ch.Headers)
	if err != nil {
		result.Error = "解析清单失败: " + trimErr(err)
		return result
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		result.Error = "媒体地址无效"
		return result
	}
	req.Header.Set("User-Agent", browserUA)
	for k, v := range ch.Headers {
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "host", "connection", "content-length", "accept-encoding", "range", "if-range":
			continue
		}
		req.Header.Set(k, v)
	}
	req.Header.Set("Range", "bytes=0-131071")
	resp, err := a.gw.client.Do(req)
	if err != nil {
		result.Error = trimErr(err)
		return result
	}
	defer resp.Body.Close()
	result.TTFBMs = int(time.Since(started).Milliseconds())
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		result.Error = fmt.Sprintf("媒体 HTTP %d", resp.StatusCode)
		return result
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 131072))
	result.TotalMs = int(time.Since(started).Milliseconds())
	if err != nil {
		result.Error = trimErr(err)
		return result
	}
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if len(body) == 0 || strings.Contains(ct, "text/") || strings.Contains(ct, "json") || strings.HasPrefix(strings.TrimSpace(string(body[:min(len(body), 32)])), "<") {
		result.Error = "没有取得有效媒体分片"
		return result
	}
	result.Bytes = len(body)
	if result.TotalMs > 0 {
		result.Kbps = int(float64(len(body)*8) / time.Since(started).Seconds() / 1000)
	}
	result.OK = true
	return result
}

func (a *App) handleLiveProbe(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ChannelIDs []string `json:"channelIds"`
	}
	if err := decodeJSONBody(r, &body, 1<<16); err != nil || len(body.ChannelIDs) == 0 || len(body.ChannelIDs) > 20 {
		writeErr(w, 400, "请选择 1–20 个频道")
		return
	}
	select {
	case a.live.probing <- struct{}{}:
		defer func() { <-a.live.probing }()
	default:
		writeErr(w, 429, "直播测速正在进行，请稍后再试")
		return
	}
	type job struct {
		ch   *LiveChannel
		line LiveLine
	}
	jobs := []job{}
	seen := map[string]bool{}
	a.live.mu.RLock()
	for _, id := range body.ChannelIDs {
		if seen[id] {
			continue
		}
		seen[id] = true
		var found *LiveChannel
		for _, ch := range a.live.channels {
			if ch.ID == id {
				found = ch
				break
			}
		}
		if found == nil {
			a.live.mu.RUnlock()
			writeErr(w, 404, "频道不存在")
			return
		}
		for _, line := range liveLines(found) {
			jobs = append(jobs, job{found, line})
		}
	}
	a.live.mu.RUnlock()
	if len(jobs) > 60 {
		writeErr(w, 400, "单次测速最多 60 条线路，请减少频道")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 70*time.Second)
	defer cancel()
	stop := context.AfterFunc(a.lifecycleContext(), cancel)
	defer stop()
	results := make([]LiveHealth, len(jobs))
	queue := make(chan int)
	var workers sync.WaitGroup
	for n := 0; n < 8; n++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for i := range queue {
				if ctx.Err() == nil {
					results[i] = a.probeLiveLine(ctx, jobs[i].ch, jobs[i].line)
				}
			}
		}()
	}
	for i := range jobs {
		select {
		case queue <- i:
		case <-ctx.Done():
		}
	}
	close(queue)
	workers.Wait()
	if ctx.Err() != nil {
		writeErr(w, 408, "测速已取消或超时，请减少频道后重试")
		return
	}
	a.live.mu.Lock()
	valid := map[string]bool{}
	for _, ch := range a.live.channels {
		for _, line := range liveLines(ch) {
			valid[ch.ID+"|"+line.ID] = true
		}
	}
	for i := range results {
		result := &results[i]
		key := result.ChannelID + "|" + result.LineID
		if !valid[key] {
			continue
		}
		old := a.live.health[key]
		samples := append([]LiveSample(nil), old.History...)
		sample := LiveSample{At: result.At, OK: result.OK, TTFBMs: result.TTFBMs, Kbps: result.Kbps}
		if n := len(samples); n > 0 && samples[n-1].At.Equal(sample.At) {
			samples[n-1] = sample
		} else {
			samples = append(samples, sample)
		}
		if len(samples) > 16 {
			samples = samples[len(samples)-16:]
		}
		result.History = samples
		a.live.health[key] = *result
	}
	a.live.mu.Unlock()
	writeJSON(w, 200, map[string]any{"results": results})
}

func (a *App) refreshLiveEpg(ctx context.Context) (int, []map[string]string) {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	stop := context.AfterFunc(a.lifecycleContext(), cancel)
	defer stop()
	if !a.skillsMu.TryLock() {
		return 0, []map[string]string{{"name": "节目单", "error": "资源加载或节目单刷新正在进行，请稍后重试"}}
	}
	defer a.skillsMu.Unlock()
	issues := []map[string]string{}
	refreshed := 0
	a.live.mu.RLock()
	sources := make(map[string]liveEpgSource, len(a.live.epgSources))
	for id, src := range a.live.epgSources {
		sources[id] = src
	}
	a.live.mu.RUnlock()
	ids := make([]string, 0, len(sources))
	for id := range sources {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		if ctx.Err() != nil {
			issues = append(issues, map[string]string{"name": sources[id].Name, "error": "刷新已取消或超时"})
			break
		}
		src := sources[id]
		raw, err := a.readLiveEpg(ctx, src.Ref, src.Headers, 12*time.Second)
		var parsed map[string][]EpgProgram
		if err == nil {
			parsed = parseXMLTV(raw)
			if len(parsed) == 0 {
				err = fmt.Errorf("节目单没有有效节目")
			}
		}
		if ctx.Err() != nil {
			issues = append(issues, map[string]string{"name": src.Name, "error": "刷新已取消或超时"})
			break
		}
		a.live.mu.Lock()
		if err != nil {
			src.Error = trimErr(err)
			issues = append(issues, map[string]string{"name": src.Name, "error": src.Error})
		} else {
			for key := range a.live.epg {
				if strings.HasPrefix(key, id+"|") {
					delete(a.live.epg, key)
				}
			}
			if a.live.epg == nil {
				a.live.epg = map[string][]EpgProgram{}
			}
			if a.live.epgAt == nil {
				a.live.epgAt = map[string]time.Time{}
			}
			for channel, programs := range parsed {
				a.live.epg[id+"|"+channel] = programs
			}
			a.live.epgAt[id] = time.Now()
			src.Error = ""
			refreshed++
		}
		a.live.epgSources[id] = src
		a.live.mu.Unlock()
	}
	return refreshed, issues
}

func (a *App) handleLiveEpgRefresh(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	refreshed, issues := a.refreshLiveEpg(ctx)
	writeJSON(w, 200, map[string]any{"ok": len(issues) == 0, "refreshed": refreshed, "issues": issues})
}

func (a *App) handleLiveGuide(w http.ResponseWriter, r *http.Request) {
	day := strings.TrimSpace(r.URL.Query().Get("date"))
	if day == "" {
		day = time.Now().Format("2006-01-02")
	}
	start, err := time.ParseInLocation("2006-01-02", day, time.Local)
	if err != nil {
		writeErr(w, 400, "日期格式应为 YYYY-MM-DD")
		return
	}
	offset, limit := 0, 40
	if value := r.URL.Query().Get("offset"); value != "" {
		offset, err = strconv.Atoi(value)
		if err != nil || offset < 0 {
			writeErr(w, 400, "offset 无效")
			return
		}
	}
	if value := r.URL.Query().Get("limit"); value != "" {
		limit, err = strconv.Atoi(value)
		if err != nil || limit < 1 || limit > 100 {
			writeErr(w, 400, "limit 应为 1–100")
			return
		}
	}
	type channelView struct {
		ID          string       `json:"id"`
		Name        string       `json:"name"`
		Group       string       `json:"group"`
		Programs    []EpgProgram `json:"programs"`
		Catchup     bool         `json:"catchup"`
		CatchupDays int          `json:"catchupDays"`
	}
	a.live.mu.RLock()
	channels := append([]*LiveChannel(nil), a.live.channels...)
	a.live.mu.RUnlock()
	total := len(channels)
	if offset > total {
		offset = total
	}
	end := min(total, offset+limit)
	out := make([]channelView, 0, end-offset)
	for _, ch := range channels[offset:end] {
		item := channelView{ID: ch.ID, Name: ch.Name, Group: ch.Group, Programs: []EpgProgram{}, Catchup: ch.Catchup != "" && (ch.CatchupSource != "" || ch.Catchup == "append" || ch.Catchup == "default"), CatchupDays: ch.CatchupDays}
		for _, p := range a.liveProgramsFor(ch) {
			if p.Stop > start.Unix() && p.Start < start.AddDate(0, 0, 1).Unix() {
				item.Programs = append(item.Programs, p)
			}
		}
		out = append(out, item)
	}
	writeJSON(w, 200, map[string]any{"date": day, "total": total, "channels": out, "now": time.Now().Unix()})
}
