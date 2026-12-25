package app

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const browserUA = "Mozilla/5.0 (iPad; CPU OS 18_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.0 Mobile/15E148 Safari/604.1"

type Session struct {
	Token        string
	SourceID     string
	Kind         string
	URL          string
	Headers      map[string]string
	EpisodeIndex int
	EpisodeName  string
	Expires      time.Time
	Live         bool
	Transient    bool
}

type probeTargetEntry struct {
	URL string
	Err string
	At  time.Time
}

type Gateway struct {
	app         *App
	mu          sync.Mutex
	sessions    map[string]*Session
	secret      []byte
	client      *http.Client
	ptMu        sync.Mutex
	ptCache     map[string]probeTargetEntry
	cacheMu     sync.Mutex
	flights     map[string]chan struct{}
	cacheDiskMu sync.Mutex
	cacheDir    string
	cacheBytes  int64
	cacheKnown  bool
}

const maxGatewaySessions = 2048

// Bound each blocked upstream Read, not the lifetime of a streaming response.
// Cancelling the request interrupts HTTP/1 and HTTP/2 reads without dedicating
// a goroutine to every read or imposing a total video duration limit.
type idleReadTransport struct {
	base http.RoundTripper
	idle time.Duration
}

func (t *idleReadTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	ctx, cancel := context.WithCancelCause(req.Context())
	resp, err := t.base.RoundTrip(req.Clone(ctx))
	if err != nil {
		cancel(nil)
		return nil, err
	}
	resp.Body = &idleReadBody{ReadCloser: resp.Body, ctx: ctx, cancel: cancel, idle: t.idle}
	return resp, nil
}

type idleReadBody struct {
	io.ReadCloser
	ctx    context.Context
	cancel context.CancelCauseFunc
	idle   time.Duration
}

func (b *idleReadBody) Read(p []byte) (int, error) {
	if b.ctx.Err() != nil {
		return 0, context.Cause(b.ctx)
	}
	timer := time.AfterFunc(b.idle, func() {
		b.cancel(fmt.Errorf("upstream idle read timeout: %w", context.DeadlineExceeded))
	})
	n, err := b.ReadCloser.Read(p)
	timer.Stop()
	if b.ctx.Err() != nil {
		return n, context.Cause(b.ctx)
	}
	if err != nil {
		b.cancel(nil)
	}
	return n, err
}

func (b *idleReadBody) Close() error {
	b.cancel(nil)
	return b.ReadCloser.Close()
}

func upstreamCacheKey(target string, headers map[string]string) string {
	// JSON map encoding is deterministic and includes authentication headers.
	raw, _ := json.Marshal(headers)
	sum := sha256.Sum256(append(append([]byte(target), 0), raw...))
	return hex.EncodeToString(sum[:])
}

// Caller holds g.mu. Used on creation, access and the existing scheduler tick.
func (g *Gateway) cleanSessionsLocked(now time.Time) {
	for token, s := range g.sessions {
		if s == nil || !now.Before(s.Expires) {
			delete(g.sessions, token)
		}
	}
}

func (g *Gateway) cleanupSessions(now time.Time) {
	g.mu.Lock()
	g.cleanSessionsLocked(now)
	g.mu.Unlock()
}

func (g *Gateway) addSession(s *Session) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.cleanSessionsLocked(time.Now())
	// Keep the existing live/casting API: evict the earliest-expiring session
	// when full rather than returning nil to callers that dereference it.
	if len(g.sessions) >= maxGatewaySessions {
		var oldest string
		var expires time.Time
		for token, existing := range g.sessions {
			if oldest == "" || existing.Expires.Before(expires) {
				oldest, expires = token, existing.Expires
			}
		}
		delete(g.sessions, oldest)
	}
	if g.sessions == nil {
		g.sessions = map[string]*Session{}
	}
	g.sessions[s.Token] = s
}

func NewGateway(app *App) *Gateway {
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		panic(err)
	}
	tr := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           app.safeDialContext,
		TLSHandshakeTimeout:   8 * time.Second,
		ResponseHeaderTimeout: 12 * time.Second,
		ForceAttemptHTTP2:     true,
		DisableCompression:    true,
		MaxIdleConnsPerHost:   16,
		IdleConnTimeout:       60 * time.Second,
	}
	return &Gateway{
		app:      app,
		sessions: map[string]*Session{},
		secret:   secret,
		client:   &http.Client{Transport: &idleReadTransport{base: tr, idle: 30 * time.Second}},
		ptCache:  map[string]probeTargetEntry{},
	}
}

func randomToken() string {
	return randomHex(16)
}

func (g *Gateway) CreateSession(sourceID string) (*Session, error) {
	return g.CreateSessionTarget(sourceID, "", "", nil, -1, "")
}

// CreateSessionTarget creates a playback session pinned to a specific episode
// target. Empty targetURL/kind falls back to the source defaults.
func (g *Gateway) CreateSessionTarget(sourceID, kind, targetURL string, headers map[string]string, episodeIndex int, episodeName string) (*Session, error) {
	src := g.app.db.GetSource(sourceID)
	if src == nil || !src.Enabled {
		return nil, fmt.Errorf("资源不存在或未启用")
	}
	targetURL = strings.TrimSpace(targetURL)
	if targetURL == "" {
		targetURL = src.URL
	}
	if kind == "" {
		if targetURL != src.URL {
			kind = detectKind(targetURL)
		} else {
			kind = src.Kind
		}
	}
	if len(headers) == 0 {
		headers = src.Headers
	}
	now := time.Now()
	s := &Session{
		Token: randomToken(), SourceID: sourceID, Kind: kind, URL: targetURL,
		Headers: headers, EpisodeIndex: episodeIndex, EpisodeName: episodeName,
		Expires: now.Add(6 * time.Hour),
	}
	g.addSession(s)
	return s, nil
}

// CreateLiveSession creates a signed playback session for an IPTV channel
// (live or catchup URL); it does not reference a DB source.
func (g *Gateway) CreateLiveSession(name, target, kind string, headers map[string]string) *Session {
	if kind == "" {
		kind = liveKind(target)
	}
	now := time.Now()
	s := &Session{
		Token: randomToken(), SourceID: "", Kind: kind, URL: target,
		Headers: headers, EpisodeIndex: -1, EpisodeName: name,
		Expires: now.Add(12 * time.Hour), Live: true,
	}
	g.addSession(s)
	return s
}

// CreateTransientSession creates a VOD playback session for an external URL
// (for example a Quark Drive link) without registering a DB source.
func (g *Gateway) CreateTransientSession(name, target, kind string, headers map[string]string) *Session {
	if kind == "" {
		kind = detectKind(target)
	}
	now := time.Now()
	s := &Session{
		Token: randomToken(), SourceID: "", Kind: kind, URL: target,
		Headers: headers, EpisodeIndex: -1, EpisodeName: name,
		Expires: now.Add(6 * time.Hour), Transient: true,
	}
	g.addSession(s)
	return s
}

func (g *Gateway) getSession(token string) *Session {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.cleanSessionsLocked(time.Now())
	s := g.sessions[token]
	if s == nil {
		return nil
	}
	cp := *s
	return &cp
}

func (g *Gateway) sign(token, b64 string) string {
	m := hmac.New(sha256.New, g.secret)
	m.Write([]byte(token))
	m.Write([]byte("|"))
	m.Write([]byte(b64))
	return hex.EncodeToString(m.Sum(nil))[:20]
}

func (g *Gateway) signedPath(token, absURL string) string {
	b64 := base64.RawURLEncoding.EncodeToString([]byte(absURL))
	return "/g/" + token + "/r/" + b64 + "?sig=" + g.sign(token, b64)
}

var uriAttrRe = regexp.MustCompile(`URI="([^"]*)"`)

func adBlockEnabled(cfg PlaybackConfig) bool {
	return cfg.AdBlock == nil || *cfg.AdBlock
}

type hlsAdBlock struct {
	tags []string
	uri  string
	abs  string
	host string
}

func hostWhitelisted(host string, list []string) bool {
	h := strings.ToLower(host)
	for _, w := range list {
		w = strings.ToLower(strings.TrimSpace(w))
		if w == "" {
			continue
		}
		if h == w || strings.HasSuffix(h, "."+w) {
			return true
		}
	}
	return false
}

// filterAdSegments removes ad segments from an HLS media playlist:
//  1. segments whose URL/host matches a user rule regexp are dropped;
//  2. within groups of N consecutive segments, if one host owns at least
//     minKeep of the group (default 80%), minority-host segments (AD pods
//     stitched from another domain) are dropped.
//
// If filtering would remove every segment the original lines are returned.
func filterAdSegments(lines []string, base *url.URL, cfg PlaybackConfig) []string {
	groups := cfg.AdBlockGroups
	if groups < 2 {
		groups = 6
	}
	if groups > 20 {
		groups = 20
	}
	minKeep := cfg.AdBlockMinKeep
	if minKeep <= 0.5 || minKeep > 1 {
		minKeep = 0.8
	}
	var rules []*regexp.Regexp
	for _, r := range cfg.AdBlockRules {
		r = strings.TrimSpace(r)
		if r == "" {
			continue
		}
		re, err := regexp.Compile("(?i)" + r)
		if err == nil {
			rules = append(rules, re)
		}
	}
	whitelist := cfg.AdBlockWhitelist
	// Parse into header tags, segment blocks and trailing tags.
	var head, trailer, pending []string
	var blocks []*hlsAdBlock
	seenExtinf := false
	for _, l := range lines {
		if strings.HasPrefix(l, "#") {
			if !seenExtinf && !strings.HasPrefix(l, "#EXTINF") {
				head = append(head, l)
				continue
			}
			if strings.HasPrefix(l, "#EXTINF") {
				seenExtinf = true
			}
			pending = append(pending, l)
			continue
		}
		ref, err := url.Parse(l)
		abs := l
		host := ""
		if err == nil {
			abs = base.ResolveReference(ref).String()
			if ref.Host != "" {
				host = strings.ToLower(ref.Host)
			} else if u2, e2 := url.Parse(abs); e2 == nil {
				host = strings.ToLower(u2.Host)
			}
		}
		blocks = append(blocks, &hlsAdBlock{tags: pending, uri: l, abs: abs, host: host})
		pending = nil
	}
	trailer = pending
	if len(blocks) == 0 {
		return lines
	}
	drop := make([]bool, len(blocks))
	dropped := 0
	for i, b := range blocks {
		if hostWhitelisted(b.host, whitelist) {
			continue
		}
		for _, re := range rules {
			if re.MatchString(b.host) || re.MatchString(b.abs) {
				drop[i] = true
				dropped++
				break
			}
		}
	}
	if groups > 1 && len(blocks) >= groups {
		for start := 0; start < len(blocks); start += groups {
			end := start + groups
			if end > len(blocks) {
				end = len(blocks)
			}
			if end-start < 2 {
				continue
			}
			counts := map[string]int{}
			total := 0
			for i := start; i < end; i++ {
				b := blocks[i]
				if drop[i] || b.host == "" || hostWhitelisted(b.host, whitelist) {
					continue
				}
				counts[b.host]++
				total++
			}
			if total == 0 {
				continue
			}
			topHost, topCount := "", 0
			for h, n := range counts {
				if n > topCount {
					topHost, topCount = h, n
				}
			}
			if topCount == 0 || float64(topCount)/float64(total) < minKeep {
				continue
			}
			for i := start; i < end; i++ {
				b := blocks[i]
				if drop[i] || b.host == "" || b.host == topHost || hostWhitelisted(b.host, whitelist) {
					continue
				}
				drop[i] = true
				dropped++
			}
		}
	}
	if dropped == 0 || dropped >= len(blocks) {
		return lines
	}
	// Rebuild, marking gaps with EXT-X-DISCONTINUITY and adjusting MEDIA-SEQUENCE.
	out := make([]string, 0, len(lines))
	seqShift := 0
	firstKept := -1
	for i := range blocks {
		if !drop[i] {
			firstKept = i
			break
		}
	}
	if firstKept < 0 {
		return lines
	}
	seqShift = firstKept // segments dropped before the first kept one
	for _, h := range head {
		if strings.HasPrefix(h, "#EXT-X-MEDIA-SEQUENCE:") {
			if n, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(h, "#EXT-X-MEDIA-SEQUENCE:"))); err == nil {
				h = fmt.Sprintf("#EXT-X-MEDIA-SEQUENCE:%d", n+seqShift)
			}
		}
		out = append(out, h)
	}
	prevIdx := -1
	for i, b := range blocks {
		if drop[i] {
			continue
		}
		if prevIdx >= 0 && i != prevIdx+1 {
			last := ""
			if len(out) > 0 {
				last = out[len(out)-1]
			}
			hasDisc := last == "#EXT-X-DISCONTINUITY"
			for _, t := range b.tags {
				if t == "#EXT-X-DISCONTINUITY" {
					hasDisc = true
				}
			}
			if !hasDisc {
				out = append(out, "#EXT-X-DISCONTINUITY")
			}
		}
		for _, t := range b.tags {
			// Drop byte-range/media-sequence tags tied to removed segments; keep the rest.
			if strings.HasPrefix(t, "#EXT-X-BYTERANGE") {
				continue
			}
			out = append(out, t)
		}
		out = append(out, b.uri)
		prevIdx = i
	}
	out = append(out, trailer...)
	return out
}

func (g *Gateway) rewritePlaylist(body []byte, base *url.URL, token string) []byte {
	rawLines := strings.Split(strings.ReplaceAll(string(body), "\r\n", "\n"), "\n")
	lines := make([]string, 0, len(rawLines))
	for _, raw := range rawLines {
		if line := strings.TrimSpace(raw); line != "" {
			lines = append(lines, line)
		}
	}
	// Ad-segment filtering for media playlists (not master playlists).
	if adBlockEnabled(g.app.db.GetPlayback()) && g.app.db.FeatureOn("adblock") {
		isMaster, isMedia := false, false
		for _, l := range lines {
			if strings.HasPrefix(l, "#EXT-X-STREAM-INF") {
				isMaster = true
			}
			if strings.HasPrefix(l, "#EXTINF") {
				isMedia = true
			}
		}
		if !isMaster && isMedia {
			lines = filterAdSegments(lines, base, g.app.db.GetPlayback())
		}
	}
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		if strings.HasPrefix(line, "#") {
			line = uriAttrRe.ReplaceAllStringFunc(line, func(m string) string {
				sub := uriAttrRe.FindStringSubmatch(m)
				if len(sub) < 2 || sub[1] == "" {
					return m
				}
				ref, err := url.Parse(sub[1])
				if err != nil {
					return m
				}
				abs := base.ResolveReference(ref).String()
				return `URI="` + g.signedPath(token, abs) + `"`
			})
			out = append(out, line)
			continue
		}
		ref, err := url.Parse(line)
		if err != nil {
			continue
		}
		abs := base.ResolveReference(ref).String()
		out = append(out, g.signedPath(token, abs))
	}
	return []byte(strings.Join(out, "\n") + "\n")
}

func isPlaylistResponse(targetURL string, resp *http.Response) bool {
	lu := strings.ToLower(targetURL)
	if i := strings.IndexAny(lu, "?#"); i >= 0 {
		lu = lu[:i]
	}
	if strings.HasSuffix(lu, ".m3u8") || strings.HasSuffix(lu, ".m3u") {
		return true
	}
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	return strings.Contains(ct, "mpegurl")
}

func (g *Gateway) newUpstreamRequest(ctx context.Context, target string, r *http.Request, extra map[string]string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	if r != nil {
		if rg := r.Header.Get("Range"); rg != "" {
			req.Header.Set("Range", rg)
		}
		if ir := r.Header.Get("If-Range"); ir != "" {
			req.Header.Set("If-Range", ir)
		}
	}
	req.Header.Set("User-Agent", browserUA)
	req.Header.Set("Accept", "*/*")
	for k, v := range extra {
		kl := strings.ToLower(strings.TrimSpace(k))
		if kl == "" || kl == "host" || kl == "content-length" || kl == "connection" || kl == "range" || kl == "if-range" || kl == "accept-encoding" {
			continue
		}
		if strings.TrimSpace(v) == "" {
			continue
		}
		req.Header.Set(k, v)
	}
	return req, nil
}

func (g *Gateway) serveUpstream(w http.ResponseWriter, r *http.Request, target, token string, rewrite bool, headers map[string]string) {
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	req, err := g.newUpstreamRequest(ctx, target, r, headers)
	if err != nil {
		http.Error(w, "bad upstream url", http.StatusBadGateway)
		return
	}
	resp, err := g.client.Do(req)
	if err != nil {
		http.Error(w, "upstream error: "+err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	g.serveUpstreamResponse(w, r, target, token, rewrite, resp)
}

func (g *Gateway) serveUpstreamResponse(w http.ResponseWriter, r *http.Request, target, token string, rewrite bool, resp *http.Response) {
	if rewrite && resp.StatusCode < 400 && isPlaylistResponse(target, resp) {
		body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		if err != nil {
			http.Error(w, "read playlist failed", http.StatusBadGateway)
			return
		}
		if strings.HasPrefix(strings.TrimSpace(string(body)), "#EXTM3U") {
			finalURL := resp.Request.URL
			out := g.rewritePlaylist(body, finalURL, token)
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(out)
			return
		}
		// Not actually a playlist; fall through is not possible after reading, so return raw.
		w.Header().Set("Content-Type", "application/octet-stream")
		w.WriteHeader(resp.StatusCode)
		_, _ = w.Write(body)
		return
	}

	if r != nil && r.Method == http.MethodGet && resp.StatusCode == http.StatusOK && resp.ContentLength > 0 {
		if spec := strings.TrimSpace(r.Header.Get("Range")); spec != "" {
			if start, end, ok := parseByteRange(spec, resp.ContentLength); ok {
				ct := resp.Header.Get("Content-Type")
				if ct == "" {
					ct = "application/octet-stream"
				}
				w.Header().Set("Content-Type", ct)
				w.Header().Set("Accept-Ranges", "bytes")
				w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, resp.ContentLength))
				w.Header().Set("Content-Length", strconv.FormatInt(end-start+1, 10))
				w.Header().Set("Cache-Control", "no-store")
				for _, k := range []string{"Last-Modified", "ETag"} {
					if v := resp.Header.Get(k); v != "" {
						w.Header().Set(k, v)
					}
				}
				w.WriteHeader(http.StatusPartialContent)
				if start > 0 {
					if _, err := io.CopyN(io.Discard, resp.Body, start); err != nil {
						return
					}
				}
				copyFlushLimit(w, resp.Body, end-start+1)
				return
			}
		}
	}

	for _, k := range []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges", "Last-Modified", "ETag"} {
		if v := resp.Header.Get(k); v != "" {
			w.Header().Set(k, v)
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(resp.StatusCode)
	copyFlush(w, resp.Body)
}

func parseByteRange(spec string, size int64) (int64, int64, bool) {
	if size <= 0 || !strings.HasPrefix(spec, "bytes=") {
		return 0, 0, false
	}
	rest := strings.TrimSpace(strings.TrimPrefix(spec, "bytes="))
	if rest == "" || strings.Contains(rest, ",") {
		return 0, 0, false
	}
	parts := strings.SplitN(rest, "-", 2)
	if len(parts) != 2 {
		return 0, 0, false
	}
	startStr, endStr := strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
	if startStr == "" {
		n, err := strconv.ParseInt(endStr, 10, 64)
		if err != nil || n <= 0 {
			return 0, 0, false
		}
		if n > size {
			n = size
		}
		return size - n, size - 1, true
	}
	start, err := strconv.ParseInt(startStr, 10, 64)
	if err != nil || start < 0 || start >= size {
		return 0, 0, false
	}
	end := size - 1
	if endStr != "" {
		end, err = strconv.ParseInt(endStr, 10, 64)
		if err != nil || end < start {
			return 0, 0, false
		}
		if end >= size {
			end = size - 1
		}
	}
	return start, end, true
}

func copyFlush(dst http.ResponseWriter, src io.Reader) {
	buf := make([]byte, 32*1024)
	fl, _ := dst.(http.Flusher)
	for {
		n, err := src.Read(buf)
		if n > 0 {
			if _, werr := dst.Write(buf[:n]); werr != nil {
				return
			}
			if fl != nil {
				fl.Flush()
			}
		}
		if err != nil {
			return
		}
	}
}

func copyFlushLimit(dst http.ResponseWriter, src io.Reader, limit int64) {
	if limit <= 0 {
		return
	}
	buf := make([]byte, 32*1024)
	fl, _ := dst.(http.Flusher)
	remaining := limit
	for remaining > 0 {
		n := int64(len(buf))
		if n > remaining {
			n = remaining
		}
		read, err := src.Read(buf[:n])
		if read > 0 {
			if _, werr := dst.Write(buf[:read]); werr != nil {
				return
			}
			if fl != nil {
				fl.Flush()
			}
			remaining -= int64(read)
		}
		if err != nil {
			return
		}
	}
}

func (g *Gateway) serveLocal(w http.ResponseWriter, r *http.Request, src *Source) {
	p, ok := mediaPath(g.app.mediaDir, src.URL)
	if !ok {
		http.Error(w, "bad local path", http.StatusBadRequest)
		return
	}
	f, err := os.Open(p)
	if err != nil {
		http.Error(w, "本地文件不存在: "+filepath.Base(p), http.StatusNotFound)
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		http.Error(w, "stat failed", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	http.ServeContent(w, r, filepath.Base(p), st.ModTime(), f)
}

func (g *Gateway) serveStart(w http.ResponseWriter, r *http.Request, sess *Session) {
	if sess.Live || sess.Transient {
		if !strings.HasPrefix(sess.URL, "http://") && !strings.HasPrefix(sess.URL, "https://") {
			http.Error(w, "bad live url", http.StatusBadRequest)
			return
		}
		g.serveUpstream(w, r, sess.URL, sess.Token, true, sess.Headers)
		return
	}
	src := g.app.db.GetSource(sess.SourceID)
	if src == nil || !src.Enabled {
		http.Error(w, "source unavailable", http.StatusNotFound)
		return
	}
	target := strings.TrimSpace(sess.URL)
	if target == "" {
		target = src.URL
	}
	kind := sess.Kind
	if kind == "" {
		kind = src.Kind
	}
	headers := sess.Headers
	if len(headers) == 0 {
		headers = src.Headers
	}
	if kind == "local" && target == src.URL {
		g.serveLocal(w, r, src)
		return
	}
	g.serveUpstream(w, r, target, sess.Token, true, headers)
}

// ---- probe target resolution (first playable media segment for HLS, file itself for mp4) ----

var bwRe = regexp.MustCompile(`BANDWIDTH=(\d+)`)

func (g *Gateway) fetchText(ctx context.Context, u string, headers map[string]string) (body string, finalURL string, err error) {
	ctx, cancel := context.WithTimeout(ctx, 9*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", "", err
	}
	req.Header.Set("User-Agent", browserUA)
	req.Header.Set("Accept", "*/*")
	for k, v := range headers {
		kl := strings.ToLower(strings.TrimSpace(k))
		if kl == "" || kl == "host" || kl == "content-length" || kl == "connection" || kl == "accept-encoding" || kl == "range" {
			continue
		}
		if strings.TrimSpace(v) != "" {
			req.Header.Set(k, v)
		}
	}
	resp, err := g.client.Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return "", "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return "", "", err
	}
	return string(b), resp.Request.URL.String(), nil
}

func (g *Gateway) resolveHLSSegment(ctx context.Context, playlistURL string, depth int, headers map[string]string) (string, error) {
	if depth > 4 {
		return "", fmt.Errorf("HLS 清单嵌套过深")
	}
	body, finalURL, err := g.fetchText(ctx, playlistURL, headers)
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(strings.TrimSpace(body), "#EXTM3U") {
		return "", fmt.Errorf("不是有效的 HLS 清单")
	}
	base, err := url.Parse(finalURL)
	if err != nil {
		return "", err
	}
	type variant struct {
		bw  int
		uri string
	}
	var variants []variant
	var segs []string
	expectVariant := false
	curBW := 0
	for _, raw := range strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "#EXT-X-STREAM-INF") {
			curBW = 0
			if m := bwRe.FindStringSubmatch(line); m != nil {
				curBW, _ = strconv.Atoi(m[1])
			}
			expectVariant = true
			continue
		}
		if strings.HasPrefix(line, "#") {
			continue
		}
		if expectVariant {
			variants = append(variants, variant{bw: curBW, uri: line})
			expectVariant = false
			continue
		}
		segs = append(segs, line)
	}
	if len(variants) > 0 {
		best := variants[0]
		for _, v := range variants[1:] {
			if v.bw > best.bw {
				best = v
			}
		}
		ref, err := url.Parse(best.uri)
		if err != nil {
			return "", err
		}
		return g.resolveHLSSegment(ctx, base.ResolveReference(ref).String(), depth+1, headers)
	}
	if len(segs) == 0 {
		return "", fmt.Errorf("清单中没有媒体分片")
	}
	idx := len(segs) / 3
	ref, err := url.Parse(segs[idx])
	if err != nil {
		return "", err
	}
	return base.ResolveReference(ref).String(), nil
}

func (g *Gateway) probeTargetFor(ctx context.Context, cacheKey, kind, rawURL string, headers map[string]string) (string, error) {
	if kind == "local" {
		return "", nil
	}
	if kind != "hls" {
		return rawURL, nil
	}
	cacheKey = upstreamCacheKey(cacheKey+"|"+rawURL, headers)
	g.ptMu.Lock()
	if e, ok := g.ptCache[cacheKey]; ok && time.Since(e.At) < 5*time.Minute && (e.Err == "" || time.Since(e.At) < time.Minute) {
		g.ptMu.Unlock()
		if e.Err != "" {
			return "", fmt.Errorf("%s", e.Err)
		}
		return e.URL, nil
	}
	g.ptMu.Unlock()

	u, err := g.resolveHLSSegment(ctx, rawURL, 0, headers)
	ent := probeTargetEntry{URL: u, At: time.Now()}
	if err != nil {
		ent.Err = err.Error()
	}
	g.ptMu.Lock()
	g.ptCache[cacheKey] = ent
	g.ptMu.Unlock()
	if err != nil {
		return "", err
	}
	return u, nil
}

func (g *Gateway) probeTargetForSource(ctx context.Context, src *Source) (string, error) {
	return g.probeTargetFor(ctx, src.ID+"|"+src.URL, src.Kind, src.URL, src.Headers)
}

func (g *Gateway) serveProbe(w http.ResponseWriter, r *http.Request, sess *Session) {
	if sess.Live || sess.Transient {
		g.serveUpstream(w, r, sess.URL, sess.Token, false, sess.Headers)
		return
	}
	src := g.app.db.GetSource(sess.SourceID)
	if src == nil || !src.Enabled {
		http.Error(w, "source unavailable", http.StatusNotFound)
		return
	}
	target := strings.TrimSpace(sess.URL)
	kind := sess.Kind
	headers := sess.Headers
	if target == "" {
		target = src.URL
	}
	if kind == "" {
		kind = src.Kind
	}
	if len(headers) == 0 {
		headers = src.Headers
	}
	if kind == "local" && target == src.URL {
		g.serveLocal(w, r, src)
		return
	}
	if kind == "hls" {
		t, err := g.probeTargetFor(r.Context(), sess.Token+"|"+target, kind, target, headers)
		if err != nil {
			http.Error(w, "probe target: "+err.Error(), http.StatusBadGateway)
			return
		}
		target = t
	}
	g.serveUpstream(w, r, target, "", false, headers)
}

func (g *Gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !g.app.acquireStream() {
		http.Error(w, "并发播放连接数已达上限，请稍后重试", http.StatusTooManyRequests)
		return
	}
	defer g.app.releaseStream()
	rest := strings.TrimPrefix(r.URL.Path, "/g/")
	parts := strings.SplitN(rest, "/", 2)
	if len(parts) < 2 || parts[0] == "" {
		http.NotFound(w, r)
		return
	}
	token, action := parts[0], parts[1]
	sess := g.getSession(token)
	if sess == nil {
		http.Error(w, "session expired", http.StatusUnauthorized)
		return
	}
	switch {
	case action == "start":
		g.serveStart(w, r, sess)
	case action == "transcode":
		g.serveTranscode(w, r, sess)
	case action == "probe":
		g.serveProbe(w, r, sess)
	case strings.HasPrefix(action, "r/"):
		b64 := strings.TrimPrefix(action, "r/")
		sig := r.URL.Query().Get("sig")
		if sig == "" || !hmac.Equal([]byte(sig), []byte(g.sign(token, b64))) {
			http.Error(w, "bad signature", http.StatusForbidden)
			return
		}
		raw, err := base64.RawURLEncoding.DecodeString(b64)
		if err != nil {
			http.Error(w, "bad url", http.StatusBadRequest)
			return
		}
		target := string(raw)
		u, err := url.Parse(target)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
			http.Error(w, "bad url", http.StatusBadRequest)
			return
		}
		var headers map[string]string
		if len(sess.Headers) > 0 {
			headers = sess.Headers
		} else if src := g.app.db.GetSource(sess.SourceID); src != nil {
			headers = src.Headers
		}
		if g.serveCachedSegmentToken(w, r, target, token, headers) {
			return
		}
		g.serveUpstream(w, r, target, token, true, headers)
	default:
		http.NotFound(w, r)
	}
}

// serveCachedSegment serves a proxied HLS segment / small media file from the
// disk cache when enabled, downloading and caching it on miss. Only plain GET
// requests without Range and responses up to 8 MB are cached.
func (g *Gateway) serveCachedSegment(w http.ResponseWriter, r *http.Request, target string, headers map[string]string) bool {
	return g.serveCachedSegmentToken(w, r, target, "", headers)
}

func (g *Gateway) serveCachedSegmentToken(w http.ResponseWriter, r *http.Request, target, token string, headers map[string]string) bool {
	path := strings.ToLower(strings.SplitN(strings.SplitN(target, "?", 2)[0], "#", 2)[0])
	if strings.HasSuffix(path, ".m3u8") || strings.HasSuffix(path, ".m3u") {
		return false
	}
	cfg := g.app.db.GetPlayback()
	limitMB := cfg.segmentCacheMB()
	if limitMB <= 0 || r.Method != http.MethodGet || r.Header.Get("Range") != "" {
		return false
	}
	dir := filepath.Join(g.app.root, "cache", "segments")
	key := upstreamCacheKey(target, headers)
	// A bounded in-flight table deduplicates concurrent cache misses. Followers
	// can still stop immediately when their client disconnects.
	var releaseFlight func()
	for {
		g.cacheMu.Lock()
		if done := g.flights[key]; done != nil {
			g.cacheMu.Unlock()
			select {
			case <-done:
				continue
			case <-r.Context().Done():
				return true
			}
		}
		if len(g.flights) >= 128 {
			g.cacheMu.Unlock()
			return false
		}
		if g.flights == nil {
			g.flights = map[string]chan struct{}{}
		}
		done := make(chan struct{})
		g.flights[key] = done
		g.cacheMu.Unlock()
		var once sync.Once
		releaseFlight = func() {
			once.Do(func() {
				g.cacheMu.Lock()
				delete(g.flights, key)
				close(done)
				g.cacheMu.Unlock()
			})
		}
		defer releaseFlight()
		break
	}
	base := filepath.Join(dir, key)
	binPath := base + ".bin"
	ctPath := base + ".ct"
	if b, err := os.ReadFile(binPath); err == nil && len(b) > 0 {
		ct := "application/octet-stream"
		if c, cerr := os.ReadFile(ctPath); cerr == nil && len(c) > 0 {
			ct = string(c)
		}
		if strings.Contains(strings.ToLower(ct), "mpegurl") {
			_ = os.Remove(binPath)
			_ = os.Remove(ctPath)
		} else {
			w.Header().Set("Content-Type", ct)
			w.Header().Set("Content-Length", strconv.Itoa(len(b)))
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("X-QQTV-Segment-Cache", "hit")
			w.WriteHeader(200)
			_, _ = w.Write(b)
			return true
		}
	}
	req, err := g.newUpstreamRequest(r.Context(), target, r, headers)
	if err != nil {
		http.Error(w, "bad upstream url", http.StatusBadGateway)
		return true
	}
	resp, err := g.client.Do(req)
	if err != nil {
		http.Error(w, "upstream error: "+err.Error(), http.StatusBadGateway)
		return true
	}
	defer resp.Body.Close()
	if isPlaylistResponse(target, resp) {
		releaseFlight()
		g.serveUpstreamResponse(w, r, target, token, true, resp)
		return true
	}
	if resp.StatusCode != 200 {
		releaseFlight()
		for _, k := range []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges"} {
			if v := resp.Header.Get(k); v != "" {
				w.Header().Set(k, v)
			}
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
		return true
	}
	ct := resp.Header.Get("Content-Type")
	if ct == "" {
		ct = "application/octet-stream"
	}
	if resp.ContentLength < 0 || resp.ContentLength > 8<<20 {
		// Do not serialize viewers behind a large or unbounded live stream.
		releaseFlight()
		w.Header().Set("Content-Type", ct)
		if resp.ContentLength >= 0 {
			w.Header().Set("Content-Length", strconv.FormatInt(resp.ContentLength, 10))
		}
		w.WriteHeader(200)
		copyFlush(w, resp.Body)
		return true
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Content-Length", strconv.FormatInt(resp.ContentLength, 10))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-QQTV-Segment-Cache", "miss")
	w.WriteHeader(200)
	flusher, _ := w.(http.Flusher)
	var cached bytes.Buffer
	cacheable := resp.ContentLength > 0
	if cacheable {
		grow := resp.ContentLength
		if grow > 2<<20 {
			grow = 2 << 20
		}
		cached.Grow(int(grow))
	}
	readBuf := make([]byte, 32*1024)
	var total int64
	for {
		n, rerr := resp.Body.Read(readBuf)
		if n > 0 {
			total += int64(n)
			if cacheable {
				if total > resp.ContentLength || len(cached.Bytes())+n > 8<<20 {
					cacheable = false
					cached.Reset()
				} else {
					cached.Write(readBuf[:n])
				}
			}
			if _, werr := w.Write(readBuf[:n]); werr != nil {
				return true
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return true
		}
	}
	if cacheable && total == resp.ContentLength && total > 0 {
		g.storeSegmentCache(dir, binPath, ctPath, ct, cached.Bytes(), int64(limitMB)<<20)
	}
	return true
}

func (g *Gateway) storeSegmentCache(dir, binPath, ctPath, ct string, body []byte, maxBytes int64) {
	if maxBytes <= 0 || len(body) == 0 {
		return
	}
	g.cacheDiskMu.Lock()
	defer g.cacheDiskMu.Unlock()
	if g.cacheDir != dir || !g.cacheKnown {
		g.cacheDir = dir
		g.cacheBytes = dirFileSize(dir)
		g.cacheKnown = true
	}
	newBytes := int64(len(body) + len(ct))
	if g.cacheBytes+newBytes > maxBytes && newBytes > maxBytes/2 {
		return
	}
	_ = os.MkdirAll(dir, 0755)
	if err := writeCacheFile(binPath, body); err != nil {
		return
	}
	if err := writeCacheFile(ctPath, []byte(ct)); err != nil {
		_ = os.Remove(binPath)
		return
	}
	g.cacheBytes += newBytes
	if g.cacheBytes > maxBytes {
		evictDir(dir, maxBytes)
		g.cacheBytes = dirFileSize(dir)
	}
}

func writeCacheFile(path string, b []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0644); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func dirFileSize(dir string) int64 {
	var total int64
	if entries, err := os.ReadDir(dir); err == nil {
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			if info, err := e.Info(); err == nil {
				total += info.Size()
			}
		}
	}
	return total
}

func hasRoomInDir(dir string, maxBytes, newBytes int64) bool {
	if maxBytes <= 0 {
		return false
	}
	return dirFileSize(dir)+newBytes <= maxBytes || newBytes <= maxBytes/2
}

func evictDir(dir string, maxBytes int64) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type fi struct {
		path string
		mod  time.Time
		size int64
	}
	var files []fi
	var total int64
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".bin") {
			continue
		}
		if info, err := e.Info(); err == nil {
			files = append(files, fi{path: filepath.Join(dir, e.Name()), mod: info.ModTime(), size: info.Size()})
			total += info.Size()
		}
	}
	if total <= maxBytes {
		return
	}
	sort.Slice(files, func(i, j int) bool { return files[i].mod.Before(files[j].mod) })
	for _, f := range files {
		if total <= maxBytes*4/5 {
			break
		}
		_ = os.Remove(f.path)
		_ = os.Remove(strings.TrimSuffix(f.path, ".bin") + ".ct")
		total -= f.size
	}
}
