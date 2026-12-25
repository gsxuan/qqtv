package main

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
)

type TVDevice struct {
	ID       string
	Name     string
	Token    string
	LastSeen time.Time
	NowTitle string
	Cmds     []map[string]any
	wake     chan struct{}
}

type DLNADevice struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Model      string `json:"model,omitempty"`
	UDN        string `json:"udn,omitempty"`
	Location   string `json:"location,omitempty"`
	ControlURL string `json:"controlUrl,omitempty"`
	Host       string `json:"host,omitempty"`
}

type TVState struct {
	mu        sync.Mutex
	devices   map[string]*TVDevice
	renderers map[string]*DLNADevice
	renderAt  time.Time
}

func newTVState() *TVState {
	return &TVState{devices: map[string]*TVDevice{}, renderers: map[string]*DLNADevice{}}
}

// ---------- TV mode pairing & remote commands ----------

func (a *App) handleTVRegister(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name   string `json:"name"`
		TVCode string `json:"tvCode"` // existing device code resumes session
	}
	if err := decodeJSONBody(r, &body, 1<<16); err != nil {
		writeErr(w, 400, "请求格式错误")
		return
	}
	a.tv.mu.Lock()
	defer a.tv.mu.Unlock()
	if body.TVCode != "" {
		for id, d := range a.tv.devices {
			if strings.HasSuffix(id, "-"+body.TVCode) {
				d.LastSeen = time.Now()
				if name := strings.TrimSpace(body.Name); name != "" {
					d.Name = name
				}
				writeJSON(w, 200, map[string]any{"ok": true, "tvId": d.ID, "token": d.Token, "code": body.TVCode, "resumed": true})
				return
			}
		}
	}
	if len(a.tv.devices) >= 32 {
		// Prune stale devices.
		for id, d := range a.tv.devices {
			if time.Since(d.LastSeen) > 30*time.Minute {
				delete(a.tv.devices, id)
			}
		}
	}
	id := "tv-" + randomHex(4)
	code := id[len(id)-4:]
	token := randomHex(12)
	name := strings.TrimSpace(body.Name)
	if name == "" {
		name = "电视 " + strings.ToUpper(code)
	}
	d := &TVDevice{ID: id, Name: name, Token: token, LastSeen: time.Now(), wake: make(chan struct{}, 1)}
	a.tv.devices[id] = d
	writeJSON(w, 200, map[string]any{"ok": true, "tvId": id, "token": token, "code": code})
}

func (a *App) findTVDevice(id, token string) *TVDevice {
	a.tv.mu.Lock()
	defer a.tv.mu.Unlock()
	d := a.tv.devices[id]
	if d == nil || (token != "" && d.Token != token) {
		return nil
	}
	return d
}

func (a *App) handleTVPoll(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("tvId")
	token := r.URL.Query().Get("token")
	waitSec := 25
	if s := r.URL.Query().Get("wait"); s != "" {
		if n, err := parseIntSafe(s); err == nil && n > 0 && n <= 30 {
			waitSec = n
		}
	}
	d := a.findTVDevice(id, token)
	if d == nil {
		writeErr(w, 404, "电视端未注册或令牌无效")
		return
	}
	deadline := time.NewTimer(time.Duration(waitSec) * time.Second)
	defer deadline.Stop()
	pop := func() []map[string]any {
		a.tv.mu.Lock()
		defer a.tv.mu.Unlock()
		d.LastSeen = time.Now()
		cmds := append([]map[string]any(nil), d.Cmds...)
		d.Cmds = nil
		return cmds
	}
	// Immediately return queued commands.
	a.tv.mu.Lock()
	hasQueued := len(d.Cmds) > 0
	d.LastSeen = time.Now()
	a.tv.mu.Unlock()
	if hasQueued {
		writeJSON(w, 200, map[string]any{"commands": pop()})
		return
	}
	select {
	case <-d.wake:
		writeJSON(w, 200, map[string]any{"commands": pop()})
	case <-deadline.C:
		writeJSON(w, 200, map[string]any{"commands": []map[string]any{}})
	case <-r.Context().Done():
		// client disconnected
		return
	}
}

func parseIntSafe(s string) (int, error) {
	n := 0
	if s == "" {
		return 0, fmt.Errorf("empty")
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0, fmt.Errorf("bad")
		}
		n = n*10 + int(c-'0')
		if n > 1_000_000 {
			return 0, fmt.Errorf("big")
		}
	}
	return n, nil
}

func (a *App) handleTVHeartbeat(w http.ResponseWriter, r *http.Request) {
	var body struct {
		TVId     string `json:"tvId"`
		Token    string `json:"token"`
		NowTitle string `json:"nowTitle"`
	}
	if err := decodeJSONBody(r, &body, 1<<16); err != nil {
		writeErr(w, 400, "请求格式错误")
		return
	}
	d := a.findTVDevice(body.TVId, body.Token)
	if d == nil {
		writeErr(w, 404, "电视端未注册")
		return
	}
	a.tv.mu.Lock()
	d.LastSeen = time.Now()
	d.NowTitle = trimText(body.NowTitle, 80)
	a.tv.mu.Unlock()
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (a *App) handleTVDevices(w http.ResponseWriter, r *http.Request) {
	now := time.Now()
	type devView struct {
		ID       string `json:"id"`
		Name     string `json:"name"`
		Code     string `json:"code"`
		Online   bool   `json:"online"`
		LastSeen string `json:"lastSeen"`
		NowTitle string `json:"nowTitle,omitempty"`
		Token    string `json:"token,omitempty"`
	}
	a.tv.mu.Lock()
	out := make([]devView, 0, len(a.tv.devices))
	for _, d := range a.tv.devices {
		code := d.ID
		if len(code) > 4 {
			code = code[len(code)-4:]
		}
		out = append(out, devView{
			ID: d.ID, Name: d.Name, Code: code, Online: now.Sub(d.LastSeen) < 90*time.Second,
			LastSeen: d.LastSeen.Format(time.RFC3339), NowTitle: d.NowTitle, Token: d.Token,
		})
	}
	a.tv.mu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].LastSeen > out[j].LastSeen })
	writeJSON(w, 200, map[string]any{"devices": out})
}

func (a *App) handleTVCommand(w http.ResponseWriter, r *http.Request) {
	var body struct {
		TVId    string         `json:"tvId"`
		Command string         `json:"command"`
		Payload map[string]any `json:"payload"`
	}
	if err := decodeJSONBody(r, &body, 1<<16); err != nil {
		writeErr(w, 400, "请求格式错误")
		return
	}
	cmd := strings.TrimSpace(body.Command)
	switch cmd {
	case "open", "search", "home", "back", "pause", "play", "toggle", "seek", "mute", "fullscreen":
	default:
		writeErr(w, 400, "不支持的遥控指令")
		return
	}
	a.tv.mu.Lock()
	d := a.tv.devices[body.TVId]
	if d == nil {
		a.tv.mu.Unlock()
		writeErr(w, 404, "电视端不在线")
		return
	}
	if len(d.Cmds) >= 20 {
		d.Cmds = d.Cmds[1:]
	}
	d.Cmds = append(d.Cmds, map[string]any{"command": cmd, "payload": body.Payload, "at": time.Now().Format(time.RFC3339)})
	a.tv.mu.Unlock()
	select {
	case d.wake <- struct{}{}:
	default:
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// ---------- DLNA / UPnP AVTransport casting ----------

func (a *App) ssdpDiscoverRenderers(timeout time.Duration) []string {
	addr := &net.UDPAddr{IP: net.IPv4zero, Port: 0}
	conn, err := net.ListenUDP("udp4", addr)
	if err != nil {
		return nil
	}
	defer conn.Close()
	msg := "M-SEARCH * HTTP/1.1\r\n" +
		"HOST: 239.255.255.250:1900\r\n" +
		"MAN: \"ssdp:discover\"\r\n" +
		"MX: 2\r\n" +
		"ST: urn:schemas-upnp-org:device:MediaRenderer:1\r\n\r\n"
	dst := &net.UDPAddr{IP: net.IPv4(239, 255, 255, 250), Port: 1900}
	if _, err := conn.WriteToUDP([]byte(msg), dst); err != nil {
		return nil
	}
	_ = conn.SetReadDeadline(time.Now().Add(timeout))
	locations := []string{}
	seen := map[string]bool{}
	buf := make([]byte, 4096)
	for {
		n, _, err := conn.ReadFromUDP(buf)
		if err != nil {
			break
		}
		text := string(buf[:n])
		for _, line := range strings.Split(text, "\r\n") {
			if strings.HasPrefix(strings.ToLower(line), "location:") {
				loc := strings.TrimSpace(line[len("location:"):])
				if loc != "" && !seen[loc] {
					seen[loc] = true
					locations = append(locations, loc)
				}
			}
		}
		if len(locations) >= 12 {
			break
		}
	}
	return locations
}

func (a *App) fetchRendererDesc(loc string) *DLNADevice {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, loc, nil)
	if err != nil {
		return nil
	}
	req.Header.Set("User-Agent", browserUA)
	resp, err := (&http.Client{Timeout: 4 * time.Second}).Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return nil
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil
	}
	var desc struct {
		Device struct {
			DeviceType   string `xml:"deviceType"`
			FriendlyName string `xml:"friendlyName"`
			ModelName    string `xml:"modelName"`
			UDN          string `xml:"UDN"`
			ServiceList  struct {
				Services []struct {
					ServiceType string `xml:"serviceType"`
					ControlURL  string `xml:"controlURL"`
				} `xml:"service"`
			} `xml:"serviceList"`
		} `xml:"device"`
	}
	dec := xml.NewDecoder(bytes.NewReader(raw))
	dec.Strict = false
	if err := dec.Decode(&desc); err != nil {
		return nil
	}
	base, err := url.Parse(loc)
	if err != nil {
		return nil
	}
	ctrl := ""
	for _, s := range desc.Device.ServiceList.Services {
		if strings.Contains(s.ServiceType, "AVTransport") {
			ref, err := url.Parse(s.ControlURL)
			if err == nil {
				ctrl = base.ResolveReference(ref).String()
			}
			break
		}
	}
	if ctrl == "" {
		return nil
	}
	name := strings.TrimSpace(desc.Device.FriendlyName)
	if name == "" {
		name = strings.TrimSpace(desc.Device.ModelName)
	}
	if name == "" {
		name = "DLNA 设备"
	}
	udn := strings.TrimSpace(desc.Device.UDN)
	if udn == "" {
		udn = loc
	}
	return &DLNADevice{
		ID: "dlna-" + configHash([]byte(udn)), Name: name, Model: strings.TrimSpace(desc.Device.ModelName),
		UDN: udn, Location: loc, ControlURL: ctrl, Host: base.Host,
	}
}

func (a *App) discoverRenderers(force bool) []*DLNADevice {
	a.tv.mu.Lock()
	fresh := time.Since(a.tv.renderAt) < 45*time.Second && len(a.tv.renderers) >= 0
	if !force && fresh {
		out := make([]*DLNADevice, 0, len(a.tv.renderers))
		for _, d := range a.tv.renderers {
			cp := *d
			out = append(out, &cp)
		}
		a.tv.mu.Unlock()
		sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
		return out
	}
	a.tv.mu.Unlock()
	locs := a.ssdpDiscoverRenderers(1200 * time.Millisecond)
	found := make([]*DLNADevice, 0, len(locs))
	seen := map[string]bool{}
	for _, loc := range locs {
		if d := a.fetchRendererDesc(loc); d != nil && !seen[d.ID] {
			seen[d.ID] = true
			found = append(found, d)
		}
	}
	a.tv.mu.Lock()
	a.tv.renderers = map[string]*DLNADevice{}
	for _, d := range found {
		a.tv.renderers[d.ID] = d
	}
	a.tv.renderAt = time.Now()
	a.tv.mu.Unlock()
	sort.Slice(found, func(i, j int) bool { return found[i].Name < found[j].Name })
	return found
}

func (a *App) getRenderer(id string) *DLNADevice {
	a.tv.mu.Lock()
	d := a.tv.renderers[id]
	a.tv.mu.Unlock()
	if d != nil {
		cp := *d
		return &cp
	}
	for _, d := range a.discoverRenderers(true) {
		if d.ID == id {
			cp := *d
			return &cp
		}
	}
	return nil
}

func xmlEscapeStr(s string) string {
	var buf bytes.Buffer
	_ = xml.EscapeText(&buf, []byte(s))
	return buf.String()
}

func soapAVTransport(ctx context.Context, controlURL, action, bodyInner string) error {
	envelope := `<?xml version="1.0" encoding="utf-8"?>` +
		`<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/">` +
		`<s:Body><u:` + action + ` xmlns:u="urn:schemas-upnp-org:service:AVTransport:1">` + bodyInner + `</u:` + action + `></s:Body></s:Envelope>`
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, controlURL, strings.NewReader(envelope))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", `text/xml; charset="utf-8"`)
	req.Header.Set("SOAPAction", `"urn:schemas-upnp-org:service:AVTransport:1#`+action+`"`)
	resp, err := (&http.Client{Timeout: 6 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 8192))
	if resp.StatusCode >= 400 {
		return fmt.Errorf("DLNA 设备返回 HTTP %d", resp.StatusCode)
	}
	return nil
}

func (a *App) handleCastDevices(w http.ResponseWriter, r *http.Request) {
	force := r.URL.Query().Get("refresh") == "1"
	list := a.discoverRenderers(force)
	writeJSON(w, 200, map[string]any{"devices": list})
}

func (a *App) handleCastPlay(w http.ResponseWriter, r *http.Request) {
	var body struct {
		RendererID    string `json:"rendererId"`
		SourceID      string `json:"sourceId"`
		EpisodeIndex  *int   `json:"episodeIndex"`
		LiveChannelID string `json:"liveChannelId"`
	}
	if err := decodeJSONBody(r, &body, 1<<16); err != nil {
		writeErr(w, 400, "请求格式错误")
		return
	}
	dev := a.getRenderer(strings.TrimSpace(body.RendererID))
	if dev == nil {
		writeErr(w, 404, "找不到该 DLNA 投屏设备，请刷新设备列表")
		return
	}
	var playPath string
	var title string
	if body.LiveChannelID != "" {
		a.live.mu.RLock()
		var ch *LiveChannel
		for _, c := range a.live.channels {
			if c.ID == body.LiveChannelID {
				ch = c
				break
			}
		}
		a.live.mu.RUnlock()
		if ch == nil {
			writeErr(w, 404, "直播频道不存在")
			return
		}
		sess := a.gw.CreateLiveSession(ch.Name, ch.URL, ch.Kind, ch.Headers)
		playPath = "/g/" + sess.Token + "/start"
		title = ch.Name
	} else {
		src := a.db.GetSource(strings.TrimSpace(body.SourceID))
		if src == nil || !src.Enabled {
			writeErr(w, 404, "资源不存在或未启用")
			return
		}
		idx := len(src.Episodes) - 1
		if idx < 0 {
			idx = 0
		}
		if body.EpisodeIndex != nil {
			idx = *body.EpisodeIndex
			if idx < 0 {
				idx = 0
			}
			if len(src.Episodes) > 0 && idx >= len(src.Episodes) {
				idx = len(src.Episodes) - 1
			}
		}
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		target, kind, headers, epName, err := a.resolveEpisodeTarget(ctx, src, idx)
		cancel()
		if err != nil {
			writeErr(w, 502, err.Error())
			return
		}
		if !strings.HasPrefix(target, "http://") && !strings.HasPrefix(target, "https://") && !strings.HasPrefix(target, "local:") {
			writeErr(w, 400, "该资源地址无法投屏")
			return
		}
		sess, err := a.gw.CreateSessionTarget(src.ID, kind, target, headers, idx, epName)
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		playPath = "/g/" + sess.Token + "/start"
		title = src.Label
	}
	scheme := "http"
	if r.Header.Get("X-Forwarded-Proto") == "https" || r.TLS != nil {
		scheme = "https"
	}
	absURL := scheme + "://" + r.Host + playPath
	mime := "video/mp4"
	if strings.Contains(playPath, "/start") {
		mime = "application/vnd.apple.mpegurl"
	}
	meta := `<DIDL-Lite xmlns="urn:schemas-upnp-org:metadata-1-0/DIDL-Lite/" xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:upnp="urn:schemas-upnp-org:metadata-1-0/upnp/">` +
		`<item id="0" parentID="-1" restricted="1"><dc:title>` + xmlEscapeStr(title) + `</dc:title>` +
		`<upnp:class>object.item.videoItem</upnp:class>` +
		`<res protocolInfo="http-get:*:` + mime + `:*">` + xmlEscapeStr(absURL) + `</res></item></DIDL-Lite>`
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	if err := soapAVTransport(ctx, dev.ControlURL, "SetAVTransportURI",
		`<InstanceID>0</InstanceID><CurrentURI>`+xmlEscapeStr(absURL)+`</CurrentURI><CurrentURIMetaData>`+xmlEscapeStr(meta)+`</CurrentURIMetaData>`); err != nil {
		writeErr(w, 502, "投屏失败："+err.Error())
		return
	}
	_ = soapAVTransport(ctx, dev.ControlURL, "Play", `<InstanceID>0</InstanceID><Speed>1</Speed>`)
	writeJSON(w, 200, map[string]any{"ok": true, "device": dev.Name, "playUrl": absURL, "title": title})
}

func (a *App) handleCastControl(w http.ResponseWriter, r *http.Request) {
	var body struct {
		RendererID string `json:"rendererId"`
		Action     string `json:"action"`
	}
	if err := decodeJSONBody(r, &body, 1<<16); err != nil {
		writeErr(w, 400, "请求格式错误")
		return
	}
	dev := a.getRenderer(strings.TrimSpace(body.RendererID))
	if dev == nil {
		writeErr(w, 404, "找不到该 DLNA 投屏设备")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	var err error
	switch body.Action {
	case "play":
		err = soapAVTransport(ctx, dev.ControlURL, "Play", `<InstanceID>0</InstanceID><Speed>1</Speed>`)
	case "pause":
		err = soapAVTransport(ctx, dev.ControlURL, "Pause", `<InstanceID>0</InstanceID>`)
	case "stop":
		err = soapAVTransport(ctx, dev.ControlURL, "Stop", `<InstanceID>0</InstanceID>`)
	default:
		writeErr(w, 400, "不支持的投屏控制指令")
		return
	}
	if err != nil {
		writeErr(w, 502, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}
