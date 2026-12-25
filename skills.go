package main

import (
	"bufio"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

type SkillSource struct {
	Label       string `json:"label"`
	URL         string `json:"url"`
	Quality     string `json:"quality,omitempty"`
	BitrateKbps int    `json:"bitrateKbps,omitempty"`
	Notes       string `json:"notes,omitempty"`
}

type SkillItem struct {
	ID            string        `json:"id,omitempty"`
	Title         string        `json:"title"`
	OriginalTitle string        `json:"originalTitle,omitempty"`
	Year          int           `json:"year,omitempty"`
	Description   string        `json:"description,omitempty"`
	License       string        `json:"license,omitempty"`
	Tags          []string      `json:"tags,omitempty"`
	Poster        string        `json:"poster,omitempty"`
	Rating        float64       `json:"rating,omitempty"`
	Genres        []string      `json:"genres,omitempty"`
	Regions       []string      `json:"regions,omitempty"`
	DurationSec   int           `json:"durationSec,omitempty"`
	Sources       []SkillSource `json:"sources"`
}

type SkillFile struct {
	ID           string            `json:"id"`
	Name         string            `json:"name"`
	Description  string            `json:"description,omitempty"`
	Type         string            `json:"type"` // catalog | m3u | directory | xptx
	Items        []SkillItem       `json:"items,omitempty"`
	Playlist     string            `json:"playlist,omitempty"`
	PlaylistText string            `json:"playlistText,omitempty"`
	Path         string            `json:"path,omitempty"`
	URL          string            `json:"url,omitempty"`
	Epg          string            `json:"epg,omitempty"`
	IncludeAdult bool              `json:"includeAdult,omitempty"`
	TimeoutSec   int               `json:"timeoutSec,omitempty"`
	Headers      map[string]string `json:"headers,omitempty"`
	Sites        []xptxRawSite     `json:"sites,omitempty"`
	Disabled     bool              `json:"disabled,omitempty"`
}

var skillIDRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,40}$`)

func (a *App) seedDefaultSkills() {
	entries, err := os.ReadDir(a.skillsDir)
	if err == nil {
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(e.Name(), ".json") {
				return
			}
		}
	}
	des, err := fs.ReadDir(defaultSkillsFS, "default_skills")
	if err != nil {
		return
	}
	for _, de := range des {
		b, err := fs.ReadFile(defaultSkillsFS, "default_skills/"+de.Name())
		if err != nil {
			continue
		}
		_ = os.WriteFile(filepath.Join(a.skillsDir, de.Name()), b, 0644)
	}
}

func slugify(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	lastDash := false
	for _, r := range s {
		isAlnum := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')
		if isAlnum {
			b.WriteRune(r)
			lastDash = false
		} else if !lastDash && b.Len() > 0 {
			b.WriteByte('-')
			lastDash = true
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		h := sha1.Sum([]byte(s))
		out = "x" + hex.EncodeToString(h[:4])
	}
	if len(out) > 48 {
		out = strings.Trim(out[:48], "-")
	}
	return out
}

func detectKind(u string) string {
	if strings.HasPrefix(u, "local:") {
		return "local"
	}
	lu := strings.ToLower(u)
	if i := strings.IndexAny(lu, "?#"); i >= 0 {
		lu = lu[:i]
	}
	switch {
	case strings.HasSuffix(lu, ".m3u8"):
		return "hls"
	case strings.HasSuffix(lu, ".mp4"), strings.HasSuffix(lu, ".m4v"), strings.HasSuffix(lu, ".mov"):
		return "mp4"
	}
	return "mp4"
}

func titleEpisodeStamp(sources map[string]*Source, titleID string) string {
	parts := make([]string, 0, 4)
	for id, src := range sources {
		if src == nil || src.TitleID != titleID || !src.InSkill || !src.Enabled {
			continue
		}
		latest := ""
		if n := len(src.Episodes); n > 0 {
			latest = src.Episodes[n-1].Name
		}
		parts = append(parts, fmt.Sprintf("%s:%d:%s", id, len(src.Episodes), latest))
	}
	sort.Strings(parts)
	return strings.Join(parts, "|")
}

// LoadSkills rescans the skills directory and rebuilds titles/sources, preserving runtime stats.
func (a *App) LoadSkills() error {
	return a.loadSkillsContext(a.lifecycleContext())
}

func (a *App) loadSkillsContext(ctx context.Context) error {
	a.skillsMu.Lock()
	defer a.skillsMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	entries, err := os.ReadDir(a.skillsDir)
	if err != nil {
		return err
	}
	names := []string{}
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".json") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)

	type built struct {
		titles  map[string]*Title
		sources map[string]*Source
		skills  map[string]*SkillInfo
	}
	b := built{titles: map[string]*Title{}, sources: map[string]*Source{}, skills: map[string]*SkillInfo{}}
	xskills := map[string]*XptxSkill{}
	var liveChans []*LiveChannel
	liveEpg := map[string][]EpgProgram{}
	liveEpgAt := map[string]time.Time{}
	liveEpgSources := map[string]liveEpgSource{}

	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return err
		}
		full := filepath.Join(a.skillsDir, name)
		raw, err := os.ReadFile(full)
		if err != nil {
			continue
		}
		var sf SkillFile
		if err := json.Unmarshal(raw, &sf); err != nil {
			info := &SkillInfo{ID: strings.TrimSuffix(name, ".json"), Name: name, File: name, Error: "JSON 解析失败: " + err.Error(), LoadedAt: time.Now()}
			b.skills[info.ID] = info
			continue
		}
		if !skillIDRe.MatchString(sf.ID) {
			info := &SkillInfo{ID: strings.TrimSuffix(name, ".json"), Name: name, File: name, Error: "skill id 不合法（需小写字母/数字/连字符）", LoadedAt: time.Now()}
			b.skills[info.ID] = info
			continue
		}
		if sf.Name == "" {
			sf.Name = sf.ID
		}
		if sf.Type == "live" {
			info := &SkillInfo{
				ID: sf.ID, Name: sf.Name, Description: sf.Description, Type: "live", File: name,
				URL: sf.URL, TimeoutSec: sf.TimeoutSec, LoadedAt: time.Now(),
			}
			if sf.Disabled {
				info.Error = "直播 Skill 已禁用"
				b.skills[sf.ID] = info
				continue
			}
			chans, epg, at, lerr := a.loadLiveSkill(ctx, &sf)
			if lerr != nil {
				info.Error = lerr.Error()
			} else {
				info.ChannelCount = len(chans)
				for _, list := range epg {
					info.EpgCount += len(list)
				}
				liveChans = append(liveChans, chans...)
				for k, v := range epg {
					liveEpg[k] = v
				}
				liveEpgAt[sf.ID] = at
				if strings.TrimSpace(sf.Epg) != "" {
					src := liveEpgSource{Name: sf.Name, Ref: sf.Epg, Headers: sf.Headers}
					if at.IsZero() {
						src.Error = "节目单加载失败或没有有效节目，可单独刷新重试"
					}
					liveEpgSources[sf.ID] = src
				}
			}
			b.skills[sf.ID] = info
			continue
		}
		if sf.Type == "xptx" {
			info := &SkillInfo{
				ID: sf.ID, Name: sf.Name, Description: sf.Description, Type: "xptx", File: name,
				URL: sf.URL, IncludeAdult: sf.IncludeAdult, TimeoutSec: sf.TimeoutSec, LoadedAt: time.Now(),
			}
			xs, xerr := a.loadXptxSkill(ctx, &sf)
			if xerr != nil {
				info.Error = xerr.Error()
			} else {
				info.SiteCount = len(xs.Sites)
				info.TimeoutSec = xs.TimeoutSec
				info.Version = xs.Version
				for _, s := range xs.Sites {
					if s.Adult {
						info.AdultSiteCount++
					}
				}
				xskills[sf.ID] = xs
			}
			b.skills[sf.ID] = info
			continue
		}
		items, err := a.skillItemsContext(ctx, &sf)
		info := &SkillInfo{ID: sf.ID, Name: sf.Name, Description: sf.Description, Type: sf.Type, File: name, LoadedAt: time.Now()}
		if err != nil {
			info.Error = err.Error()
		}
		titleSeen := map[string]bool{}
		for _, it := range items {
			itemKey := it.ID
			if itemKey == "" {
				itemKey = slugify(it.Title)
			}
			tid := sf.ID + "-" + itemKey
			if titleSeen[tid] {
				continue
			}
			titleSeen[tid] = true
			t := &Title{
				ID: tid, Title: it.Title, OriginalTitle: it.OriginalTitle, Year: it.Year, Description: it.Description,
				License: it.License, Tags: it.Tags, DurationSec: it.DurationSec, Poster: it.Poster,
				Rating: it.Rating, Genres: it.Genres, Regions: it.Regions,
				SkillID: sf.ID, SkillName: sf.Name,
			}
			b.titles[tid] = t
			info.ItemCount++
			for i, ss := range it.Sources {
				if strings.TrimSpace(ss.URL) == "" {
					continue
				}
				label := ss.Label
				if label == "" {
					label = fmt.Sprintf("源 %d", i+1)
				}
				sid := fmt.Sprintf("%s#%d", tid, i)
				b.sources[sid] = &Source{
					ID: sid, TitleID: tid, SkillID: sf.ID, Label: label,
					Kind: detectKind(ss.URL), URL: ss.URL, Quality: ss.Quality,
					BitrateKbps: ss.BitrateKbps, Notes: ss.Notes, Enabled: true, InSkill: true,
				}
				info.SourceCount++
			}
		}
		b.skills[sf.ID] = info
	}

	if err := ctx.Err(); err != nil {
		return err
	}
	a.setXptxSkills(xskills)
	a.setLiveData(liveChans, liveEpg, liveEpgAt)
	a.live.mu.Lock()
	a.live.epgSources = liveEpgSources
	a.live.mu.Unlock()

	// Merge with DB, preserving probe stats and probe results for surviving sources,
	// and keeping removed sources (marked InSkill=false) so history/stats remain valid.
	a.db.mu.Lock()
	oldSources := a.db.data.Sources
	oldTitles := a.db.data.Titles
	oldStamps := map[string]string{}
	for id, old := range oldTitles {
		if old == nil || old.Dynamic || old.SkillID == xptvSearchSkillID || old.SkillID == hotSkillID || old.SkillID == "downloads" {
			continue
		}
		oldStamps[id] = titleEpisodeStamp(oldSources, id)
	}
	for id, ns := range b.sources {
		if old, ok := oldSources[id]; ok {
			ns.Stats = old.Stats
			ns.LastProbe = old.LastProbe
		}
	}
	for id, old := range oldSources {
		if old.SkillID == xptvSearchSkillID {
			if _, ok := b.sources[id]; !ok {
				b.sources[id] = old
			}
			continue
		}
		if old.SkillID == "downloads" {
			if _, ok := b.sources[id]; !ok {
				b.sources[id] = old
			}
			continue
		}
		if old.SkillID == hotSkillID {
			if _, ok := b.sources[id]; !ok {
				b.sources[id] = old
			}
			continue
		}
		if _, ok := b.sources[id]; !ok {
			cp := *old
			cp.InSkill = false
			cp.Enabled = false
			b.sources[id] = &cp
		}
	}
	// Drop orphaned titles that no longer have a skill, unless history references them.
	referenced := map[string]bool{}
	for _, p := range a.db.data.Progress {
		referenced[p.TitleID] = true
	}
	for _, s := range b.sources {
		if s.SkillID == "downloads" {
			referenced[s.TitleID] = true
		}
	}
	for id, old := range oldTitles {
		if _, ok := b.titles[id]; !ok && (old.Dynamic || referenced[id]) {
			b.titles[id] = old
		}
	}
	nowStamp := time.Now()
	for id, nt := range b.titles {
		if nt == nil || nt.Dynamic || nt.SkillID == xptvSearchSkillID || nt.SkillID == hotSkillID || nt.SkillID == "downloads" {
			continue
		}
		if nt.UpdatedAt.IsZero() {
			if old, ok := oldTitles[id]; ok && !old.UpdatedAt.IsZero() && oldStamps[id] == titleEpisodeStamp(b.sources, id) {
				nt.UpdatedAt = old.UpdatedAt
			} else {
				nt.UpdatedAt = nowStamp
			}
		}
	}
	type verChange struct{ name, oldV, newV string }
	var changes []verChange
	for id, ns := range b.skills {
		if ns.Type == "xptx" && ns.Version != "" {
			if old, ok := a.db.data.Skills[id]; ok && old.Version != "" && old.Version != ns.Version {
				changes = append(changes, verChange{name: ns.Name, oldV: old.Version, newV: ns.Version})
			}
		}
	}
	a.db.data.Titles = b.titles
	a.db.data.Sources = b.sources
	a.db.data.Skills = b.skills
	a.db.saveLocked()
	a.db.mu.Unlock()
	for _, c := range changes {
		log.Printf("skill subscription updated: %s %s -> %s", c.name, c.oldV, c.newV)
		a.notify("订阅已更新："+c.name, fmt.Sprintf("配置版本 %s → %s", c.oldV, c.newV))
	}
	return nil
}

func (a *App) skillItems(sf *SkillFile) ([]SkillItem, error) {
	return a.skillItemsContext(a.lifecycleContext(), sf)
}

func (a *App) skillItemsContext(ctx context.Context, sf *SkillFile) ([]SkillItem, error) {
	switch sf.Type {
	case "", "catalog":
		return sf.Items, nil
	case "m3u":
		return a.m3uItemsContext(ctx, sf)
	case "directory":
		return a.directoryItems(sf)
	default:
		return nil, fmt.Errorf("不支持的 skill 类型: %s", sf.Type)
	}
}

func (a *App) readMaybeLocal(ctx context.Context, ref string) ([]byte, error) {
	var r io.Reader
	if strings.HasPrefix(ref, "local:") {
		p, ok := mediaPath(a.mediaDir, ref)
		if !ok {
			return nil, fmt.Errorf("非法本地路径")
		}
		f, err := os.Open(p)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		r = f
	} else {
		if _, err := url.ParseRequestURI(ref); err != nil {
			return nil, fmt.Errorf("非法地址: %s", ref)
		}
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, ref, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", browserUA)
		resp, err := a.gw.client.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode >= 400 {
			return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
		}
		r = resp.Body
	}
	b, err := io.ReadAll(io.LimitReader(r, (8<<20)+1))
	if err != nil {
		return nil, err
	}
	if len(b) > 8<<20 {
		return nil, fmt.Errorf("响应内容超过 8 MiB")
	}
	return b, nil
}

var extinfRe = regexp.MustCompile(`(?i)([^,]*),(.*)$`)

func (a *App) m3uItems(sf *SkillFile) ([]SkillItem, error) {
	return a.m3uItemsContext(a.lifecycleContext(), sf)
}

func (a *App) m3uItemsContext(ctx context.Context, sf *SkillFile) ([]SkillItem, error) {
	raw, err := a.readMaybeLocal(ctx, sf.Playlist)
	if err != nil {
		return nil, fmt.Errorf("读取播放列表失败: %v", err)
	}
	var items []SkillItem
	sc := bufio.NewScanner(strings.NewReader(string(raw)))
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	var pending *SkillItem
	idx := 0
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "#EXTINF") {
			name := ""
			if m := extinfRe.FindStringSubmatch(line); m != nil {
				name = strings.TrimSpace(m[2])
			}
			if name == "" {
				idx++
				name = fmt.Sprintf("未命名 %d", idx)
			}
			pending = &SkillItem{ID: slugify(name), Title: name}
			continue
		}
		if strings.HasPrefix(line, "#") {
			continue
		}
		if pending == nil {
			idx++
			u, _ := url.Parse(line)
			name := fmt.Sprintf("未命名 %d", idx)
			if u != nil && u.Path != "" {
				name = strings.TrimSuffix(filepath.Base(u.Path), filepath.Ext(u.Path))
			}
			pending = &SkillItem{ID: slugify(name), Title: name}
		}
		pending.Sources = []SkillSource{{Label: sf.Name, URL: line}}
		items = append(items, *pending)
		pending = nil
	}
	if len(items) == 0 {
		return nil, fmt.Errorf("播放列表为空或格式无法识别")
	}
	return items, nil
}

var (
	qualityRe = regexp.MustCompile(`(?i)(2160p|4k|1080p|720p|480p|360p)`)
	yearRe    = regexp.MustCompile(`(19\d{2}|20\d{2})`)
)

func (a *App) directoryItems(sf *SkillFile) ([]SkillItem, error) {
	ref := sf.Path
	if ref == "" {
		ref = "local:"
	}
	dir, ok := mediaPath(a.mediaDir, ref)
	if !ok {
		return nil, fmt.Errorf("非法目录")
	}
	type group struct {
		item SkillItem
		qual map[string]bool
	}
	groups := map[string]*group{}
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		ext := strings.ToLower(filepath.Ext(p))
		if ext != ".mp4" && ext != ".m4v" && ext != ".mov" && ext != ".m3u8" {
			return nil
		}
		name := strings.TrimSuffix(filepath.Base(p), filepath.Ext(p))
		clean := strings.NewReplacer("_", " ", ".", " ").Replace(name)
		clean = strings.Join(strings.Fields(clean), " ")
		quality := ""
		if m := qualityRe.FindString(clean); m != "" {
			quality = strings.ToLower(m)
			clean = strings.Join(strings.Fields(qualityRe.ReplaceAllString(clean, " ")), " ")
		}
		clean = strings.Join(strings.Fields(yearRe.ReplaceAllString(clean, " ")), " ")
		if clean == "" {
			clean = name
		}
		key := strings.ToLower(clean)
		g := groups[key]
		if g == nil {
			g = &group{item: SkillItem{ID: slugify(clean), Title: clean}, qual: map[string]bool{}}
			groups[key] = g
		}
		rel, _ := filepath.Rel(a.mediaDir, p)
		label := "NAS 本地"
		if quality != "" {
			label += " " + quality
		}
		g.item.Sources = append(g.item.Sources, SkillSource{
			Label: label, URL: "local:" + filepath.ToSlash(rel), Quality: quality,
			BitrateKbps: 0,
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	items := make([]SkillItem, 0, len(keys))
	for _, k := range keys {
		items = append(items, groups[k].item)
	}
	return items, nil
}
