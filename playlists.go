package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	maxPlaylistsPerDevice = 50
	maxPlaylistItems      = 200
	maxPlaylistNameRunes  = 40
	maxPlaylistDescRunes  = 200
	maxPlaylistTitleID    = 256
)

var (
	errPlaylistNotFound      = errors.New("片单不存在")
	errPlaylistTitleNotFound = errors.New("影片不存在")
)

func validPlaylistText(s string) bool {
	for _, r := range s {
		if r < 32 || r == 127 {
			return false
		}
	}
	return true
}

func normalizePlaylistFields(name, desc string) (string, string, error) {
	name = strings.TrimSpace(name)
	desc = strings.TrimSpace(desc)
	if name == "" {
		return "", "", errors.New("片单名称不能为空")
	}
	if utf8.RuneCountInString(name) > maxPlaylistNameRunes {
		return "", "", fmt.Errorf("片单名称不能超过 %d 个字符", maxPlaylistNameRunes)
	}
	if utf8.RuneCountInString(desc) > maxPlaylistDescRunes {
		return "", "", fmt.Errorf("片单简介不能超过 %d 个字符", maxPlaylistDescRunes)
	}
	if !validPlaylistText(name) || !validPlaylistText(desc) {
		return "", "", errors.New("片单名称或简介包含控制字符")
	}
	return name, desc, nil
}

func normalizePlaylistTitleID(id string) (string, error) {
	id = strings.TrimSpace(id)
	if id == "" || len(id) > maxPlaylistTitleID || !validPlaylistText(id) {
		return "", errors.New("titleId 不合法")
	}
	return id, nil
}

func newPlaylistID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("pl_%d", time.Now().UnixNano())
	}
	return "pl_" + hex.EncodeToString(b[:])
}

func clonePlaylist(p *Playlist) *Playlist {
	if p == nil {
		return nil
	}
	cp := *p
	cp.Items = append([]PlaylistItem{}, p.Items...)
	return &cp
}

func playlistNameTakenLocked(list []*Playlist, name, exceptID string) bool {
	for _, p := range list {
		if p != nil && p.ID != exceptID && strings.EqualFold(strings.TrimSpace(p.Name), name) {
			return true
		}
	}
	return false
}

func truncateRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max])
}

func uniqueImportedNameLocked(list []*Playlist, name string) string {
	if !playlistNameTakenLocked(list, name, "") {
		return name
	}
	for n := 1; n < 1000; n++ {
		suffix := " (导入)"
		if n > 1 {
			suffix = fmt.Sprintf(" (导入 %d)", n)
		}
		base := truncateRunes(name, maxPlaylistNameRunes-utf8.RuneCountInString(suffix))
		candidate := base + suffix
		if !playlistNameTakenLocked(list, candidate, "") {
			return candidate
		}
	}
	return truncateRunes(name, 30) + " " + newPlaylistID()
}

func (db *DB) PlaylistsFor(deviceID string) []*Playlist {
	db.mu.RLock()
	defer db.mu.RUnlock()
	list := db.data.Playlists[deviceID]
	out := make([]*Playlist, 0, len(list))
	for _, p := range list {
		out = append(out, clonePlaylist(p))
	}
	return out
}

func (db *DB) CreatePlaylist(deviceID, name, desc string) (*Playlist, error) {
	name, desc, err := normalizePlaylistFields(name, desc)
	if err != nil {
		return nil, err
	}
	db.mu.Lock()
	defer db.mu.Unlock()
	if db.data.Playlists == nil {
		db.data.Playlists = map[string][]*Playlist{}
	}
	list := db.data.Playlists[deviceID]
	if len(list) >= maxPlaylistsPerDevice {
		return nil, fmt.Errorf("每个设备最多 %d 个片单", maxPlaylistsPerDevice)
	}
	if playlistNameTakenLocked(list, name, "") {
		return nil, errors.New("已有同名片单")
	}
	now := time.Now()
	p := &Playlist{ID: newPlaylistID(), Name: name, Description: desc, Items: []PlaylistItem{}, CreatedAt: now, UpdatedAt: now}
	db.data.Playlists[deviceID] = append([]*Playlist{p}, list...)
	db.saveUserLocked()
	return clonePlaylist(p), nil
}

func (db *DB) UpdatePlaylist(deviceID, playlistID, name, desc string) (*Playlist, error) {
	name, desc, err := normalizePlaylistFields(name, desc)
	if err != nil {
		return nil, err
	}
	db.mu.Lock()
	defer db.mu.Unlock()
	list := db.data.Playlists[deviceID]
	for _, p := range list {
		if p == nil || p.ID != playlistID {
			continue
		}
		if playlistNameTakenLocked(list, name, playlistID) {
			return nil, errors.New("已有同名片单")
		}
		p.Name = name
		p.Description = desc
		p.UpdatedAt = time.Now()
		db.saveUserLocked()
		return clonePlaylist(p), nil
	}
	return nil, errPlaylistNotFound
}

func (db *DB) DeletePlaylist(deviceID, playlistID string) bool {
	db.mu.Lock()
	defer db.mu.Unlock()
	list := db.data.Playlists[deviceID]
	out := make([]*Playlist, 0, len(list))
	found := false
	for _, p := range list {
		if p != nil && p.ID == playlistID {
			found = true
			continue
		}
		out = append(out, p)
	}
	if !found {
		return false
	}
	if len(out) == 0 {
		delete(db.data.Playlists, deviceID)
	} else {
		db.data.Playlists[deviceID] = out
	}
	db.saveUserLocked()
	return true
}

func (db *DB) AddPlaylistItem(deviceID, playlistID, titleID string) (bool, error) {
	titleID, err := normalizePlaylistTitleID(titleID)
	if err != nil {
		return false, err
	}
	db.mu.Lock()
	defer db.mu.Unlock()
	list := db.data.Playlists[deviceID]
	for _, p := range list {
		if p == nil || p.ID != playlistID {
			continue
		}
		if _, ok := db.data.Titles[titleID]; !ok {
			return false, errPlaylistTitleNotFound
		}
		for _, it := range p.Items {
			if it.TitleID == titleID {
				return false, nil
			}
		}
		if len(p.Items) >= maxPlaylistItems {
			return false, fmt.Errorf("单个片单最多 %d 部影片", maxPlaylistItems)
		}
		p.Items = append(p.Items, PlaylistItem{TitleID: titleID, AddedAt: time.Now()})
		p.UpdatedAt = time.Now()
		db.saveUserLocked()
		return true, nil
	}
	return false, errPlaylistNotFound
}

func (db *DB) RemovePlaylistItem(deviceID, playlistID, titleID string) (bool, error) {
	db.mu.Lock()
	defer db.mu.Unlock()
	list := db.data.Playlists[deviceID]
	for _, p := range list {
		if p == nil || p.ID != playlistID {
			continue
		}
		out := make([]PlaylistItem, 0, len(p.Items))
		found := false
		for _, it := range p.Items {
			if it.TitleID == titleID {
				found = true
				continue
			}
			out = append(out, it)
		}
		if !found {
			return false, nil
		}
		p.Items = out
		p.UpdatedAt = time.Now()
		db.saveUserLocked()
		return true, nil
	}
	return false, errPlaylistNotFound
}

func (db *DB) ImportPlaylist(deviceID, name, desc string, titleIDs []string) (*Playlist, int, int, error) {
	name, desc, err := normalizePlaylistFields(name, desc)
	if err != nil {
		return nil, 0, 0, err
	}
	if len(titleIDs) > maxPlaylistItems {
		return nil, 0, 0, fmt.Errorf("单个片单最多 %d 部影片", maxPlaylistItems)
	}
	db.mu.Lock()
	defer db.mu.Unlock()
	if db.data.Playlists == nil {
		db.data.Playlists = map[string][]*Playlist{}
	}
	list := db.data.Playlists[deviceID]
	if len(list) >= maxPlaylistsPerDevice {
		return nil, 0, 0, fmt.Errorf("每个设备最多 %d 个片单", maxPlaylistsPerDevice)
	}
	now := time.Now()
	p := &Playlist{ID: newPlaylistID(), Name: uniqueImportedNameLocked(list, name), Description: desc, Items: []PlaylistItem{}, CreatedAt: now, UpdatedAt: now}
	seen := map[string]bool{}
	added, skipped := 0, 0
	for _, raw := range titleIDs {
		id, err := normalizePlaylistTitleID(raw)
		if err != nil {
			skipped++
			continue
		}
		if seen[id] {
			skipped++
			continue
		}
		seen[id] = true
		if _, ok := db.data.Titles[id]; !ok {
			skipped++
			continue
		}
		p.Items = append(p.Items, PlaylistItem{TitleID: id, AddedAt: now})
		added++
	}
	db.data.Playlists[deviceID] = append([]*Playlist{p}, list...)
	db.saveUserLocked()
	return clonePlaylist(p), added, skipped, nil
}

// ---------- HTTP ----------

type playlistItemView struct {
	TitleID     string    `json:"titleId"`
	AddedAt     time.Time `json:"addedAt"`
	Title       string    `json:"title"`
	Year        int       `json:"year,omitempty"`
	Poster      string    `json:"poster,omitempty"`
	Rating      float64   `json:"rating,omitempty"`
	Dynamic     bool      `json:"dynamic,omitempty"`
	SourceCount int       `json:"sourceCount"`
	Missing     bool      `json:"missing,omitempty"`
	Progress    *Progress `json:"progress,omitempty"`
}

type playlistView struct {
	ID          string             `json:"id"`
	Name        string             `json:"name"`
	Description string             `json:"description,omitempty"`
	Count       int                `json:"count"`
	CreatedAt   time.Time          `json:"createdAt"`
	UpdatedAt   time.Time          `json:"updatedAt"`
	Items       []playlistItemView `json:"items"`
}

func (a *App) playlistViews(deviceID string, list []*Playlist) []playlistView {
	out := make([]playlistView, 0, len(list))
	for _, p := range list {
		if p == nil {
			continue
		}
		v := playlistView{ID: p.ID, Name: p.Name, Description: p.Description, CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt, Items: make([]playlistItemView, 0, len(p.Items))}
		for _, it := range p.Items {
			iv := playlistItemView{TitleID: it.TitleID, AddedAt: it.AddedAt, Title: it.TitleID, Missing: true}
			if t := a.db.GetTitle(it.TitleID); t != nil {
				iv.Missing = false
				iv.Title = t.Title
				iv.Year = t.Year
				iv.Poster = t.Poster
				iv.Rating = t.Rating
				iv.Dynamic = t.Dynamic
				for _, s := range a.db.SourcesForTitle(it.TitleID) {
					if s.Enabled && s.InSkill {
						iv.SourceCount++
					}
				}
				iv.Progress = a.db.GetProgress(deviceID, it.TitleID)
			}
			v.Items = append(v.Items, iv)
		}
		v.Count = len(v.Items)
		out = append(out, v)
	}
	return out
}

func (a *App) handlePlaylists(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		dev := a.scopedDeviceID(r, "")
		if dev == "" {
			writeErr(w, 400, "缺少 deviceId")
			return
		}
		writeJSON(w, 200, map[string]any{"items": a.playlistViews(dev, a.db.PlaylistsFor(dev))})
	case http.MethodPost:
		var body struct {
			DeviceID    string `json:"deviceId"`
			Name        string `json:"name"`
			Description string `json:"description"`
		}
		if err := decodeJSONBody(r, &body, 1<<16); err != nil {
			writeErr(w, 400, "请求格式错误")
			return
		}
		dev := a.scopedDeviceIDFromBody(r, body.DeviceID)
		if dev == "" {
			dev = a.scopedDeviceID(r, "")
		}
		if dev == "" {
			writeErr(w, 400, "缺少 deviceId")
			return
		}
		p, err := a.db.CreatePlaylist(dev, body.Name, body.Description)
		if err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		views := a.playlistViews(dev, []*Playlist{p})
		writeJSON(w, 200, map[string]any{"ok": true, "playlist": views[0]})
	default:
		writeErr(w, 405, "不支持的方法")
	}
}

func (a *App) handlePlaylistUpdate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut {
		writeErr(w, 405, "不支持的方法")
		return
	}
	var body struct {
		DeviceID    string `json:"deviceId"`
		Name        string `json:"name"`
		Description string `json:"description"`
	}
	if err := decodeJSONBody(r, &body, 1<<16); err != nil {
		writeErr(w, 400, "请求格式错误")
		return
	}
	dev := a.scopedDeviceIDFromBody(r, body.DeviceID)
	if dev == "" {
		dev = a.scopedDeviceID(r, "")
	}
	if dev == "" {
		writeErr(w, 400, "缺少 deviceId")
		return
	}
	p, err := a.db.UpdatePlaylist(dev, r.PathValue("id"), body.Name, body.Description)
	if errors.Is(err, errPlaylistNotFound) {
		writeErr(w, 404, err.Error())
		return
	}
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	views := a.playlistViews(dev, []*Playlist{p})
	writeJSON(w, 200, map[string]any{"ok": true, "playlist": views[0]})
}

func (a *App) handlePlaylistDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		writeErr(w, 405, "不支持的方法")
		return
	}
	dev := a.scopedDeviceID(r, "")
	if dev == "" {
		writeErr(w, 400, "缺少 deviceId")
		return
	}
	ok := a.db.DeletePlaylist(dev, r.PathValue("id"))
	if !ok {
		writeErr(w, 404, errPlaylistNotFound.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (a *App) handlePlaylistItems(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost:
		var body struct {
			DeviceID string `json:"deviceId"`
			TitleID  string `json:"titleId"`
		}
		if err := decodeJSONBody(r, &body, 1<<16); err != nil {
			writeErr(w, 400, "请求格式错误")
			return
		}
		dev := a.scopedDeviceIDFromBody(r, body.DeviceID)
		if dev == "" {
			dev = a.scopedDeviceID(r, "")
		}
		if dev == "" {
			writeErr(w, 400, "缺少 deviceId")
			return
		}
		added, err := a.db.AddPlaylistItem(dev, r.PathValue("id"), body.TitleID)
		if errors.Is(err, errPlaylistNotFound) || errors.Is(err, errPlaylistTitleNotFound) {
			writeErr(w, 404, err.Error())
			return
		}
		if err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "added": added})
	case http.MethodDelete:
		dev := a.scopedDeviceID(r, "")
		if dev == "" {
			writeErr(w, 400, "缺少 deviceId")
			return
		}
		removed, err := a.db.RemovePlaylistItem(dev, r.PathValue("id"), r.PathValue("titleId"))
		if errors.Is(err, errPlaylistNotFound) {
			writeErr(w, 404, err.Error())
			return
		}
		if err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "removed": removed})
	default:
		writeErr(w, 405, "不支持的方法")
	}
}

func (a *App) handlePlaylistImport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "不支持的方法")
		return
	}
	var body struct {
		DeviceID string `json:"deviceId"`
		Playlist struct {
			Name        string `json:"name"`
			Description string `json:"description"`
			Items       []struct {
				TitleID string `json:"titleId"`
			} `json:"items"`
		} `json:"playlist"`
	}
	if err := decodeJSONBody(r, &body, 512<<10); err != nil {
		writeErr(w, 400, "请求格式错误")
		return
	}
	dev := a.scopedDeviceIDFromBody(r, body.DeviceID)
	if dev == "" {
		dev = a.scopedDeviceID(r, "")
	}
	if dev == "" {
		writeErr(w, 400, "缺少 deviceId")
		return
	}
	ids := make([]string, 0, len(body.Playlist.Items))
	for _, it := range body.Playlist.Items {
		ids = append(ids, it.TitleID)
	}
	p, added, skipped, err := a.db.ImportPlaylist(dev, body.Playlist.Name, body.Playlist.Description, ids)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "name": p.Name, "id": p.ID, "added": added, "skipped": skipped})
}
