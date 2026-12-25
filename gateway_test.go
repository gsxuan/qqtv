package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func localIdleClient(idle time.Duration) *http.Client {
	return &http.Client{Transport: &idleReadTransport{base: &http.Transport{Proxy: nil}, idle: idle}}
}

func TestIdleReadCancelsSlowUpstream(t *testing.T) {
	released := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("x"))
		w.(http.Flusher).Flush()
		<-r.Context().Done()
		close(released)
	}))
	defer srv.Close()
	client := localIdleClient(80 * time.Millisecond)
	defer client.CloseIdleConnections()
	resp, err := client.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	_, err = io.ReadAll(resp.Body)
	if err == nil {
		t.Fatal("stalled read was not canceled")
	}
	select {
	case <-released:
	case <-time.After(time.Second):
		t.Fatal("upstream connection not released")
	}
}

func TestIdleReadAllowsContinuousLongResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for i := 0; i < 8; i++ {
			_, _ = w.Write([]byte("x"))
			w.(http.Flusher).Flush()
			select {
			case <-time.After(30 * time.Millisecond):
			case <-r.Context().Done():
				return
			}
		}
	}))
	defer srv.Close()
	client := localIdleClient(150 * time.Millisecond)
	defer client.CloseIdleConnections()
	resp, err := client.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil || len(body) != 8 {
		t.Fatalf("continuous response: %q, %v", body, err)
	}
}

func TestGatewaySessionCleanupAndBound(t *testing.T) {
	g := &Gateway{sessions: map[string]*Session{"expired": {Token: "expired", Expires: time.Now().Add(-time.Second)}}}
	if g.getSession("expired") != nil || len(g.sessions) != 0 {
		t.Fatal("access did not clean expiration")
	}
	g.sessions["expired"] = &Session{Token: "expired", Expires: time.Now().Add(-time.Second)}
	g.CreateLiveSession("test", "http://example.invalid/live", "hls", nil)
	if g.sessions["expired"] != nil {
		t.Fatal("live creation did not clean expiration")
	}
	for i := 0; i < maxGatewaySessions+10; i++ {
		g.addSession(&Session{Token: fmt.Sprint(i), Expires: time.Now().Add(time.Hour)})
	}
	if len(g.sessions) != maxGatewaySessions {
		t.Fatalf("session count %d", len(g.sessions))
	}
	g.cleanupSessions(time.Now().Add(24 * time.Hour))
	if len(g.sessions) != 0 {
		t.Fatal("periodic cleanup failed")
	}
}

func TestUnboundedStreamsDoNotBlockCacheFollowers(t *testing.T) {
	a := newLifecycleTestApp(t)
	started := make(chan struct{}, 2)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("x"))
		w.(http.Flusher).Flush()
		started <- struct{}{}
		<-r.Context().Done()
	}))
	defer srv.Close()
	a.gw.client = localIdleClient(time.Second)
	defer a.gw.client.CloseIdleConnections()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			a.gw.serveCachedSegment(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil).WithContext(ctx), srv.URL, nil)
		}()
		select {
		case <-started:
		case <-time.After(time.Second):
			cancel()
			wg.Wait()
			t.Fatal("stream viewer blocked behind cache flight")
		}
	}
	cancel()
	wg.Wait()
}

func TestSegmentCacheHeadersAndConcurrentMiss(t *testing.T) {
	a := newLifecycleTestApp(t)
	a.db.mu.Lock()
	a.db.data.Settings.Playback.SegmentCacheMB = 16
	a.db.mu.Unlock()
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		body := r.Header.Get("Authorization")
		w.Header().Set("Content-Length", fmt.Sprint(len(body)))
		_, _ = io.WriteString(w, body)
	}))
	defer srv.Close()
	a.gw.client = localIdleClient(time.Second)
	defer a.gw.client.CloseIdleConnections()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := httptest.NewRequest("GET", "/g/test/r/segment", nil)
			w := httptest.NewRecorder()
			if !a.gw.serveCachedSegment(w, r, srv.URL, map[string]string{"Authorization": "first"}) || w.Body.String() != "first" {
				t.Error("bad first cache response")
			}
		}()
	}
	wg.Wait()
	if requests.Load() != 1 {
		t.Fatalf("misses not deduplicated: %d", requests.Load())
	}
	w := httptest.NewRecorder()
	a.gw.serveCachedSegment(w, httptest.NewRequest("GET", "/", nil), srv.URL, map[string]string{"Authorization": "second"})
	if w.Body.String() != "second" || requests.Load() != 2 {
		t.Fatal("different headers reused wrong cache")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	a.gw.cacheMu.Lock()
	a.gw.flights[upstreamCacheKey(srv.URL, nil)] = make(chan struct{})
	a.gw.cacheMu.Unlock()
	if !a.gw.serveCachedSegment(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil).WithContext(ctx), srv.URL, nil) {
		t.Fatal("canceled cache follower not handled")
	}
}

type flushRecorder struct {
	*httptest.ResponseRecorder
	wrote chan struct{}
	once  sync.Once
}

func (f *flushRecorder) Flush() {
	f.once.Do(func() { close(f.wrote) })
	f.ResponseRecorder.Flush()
}

func TestSegmentCacheStreamsBeforeCaching(t *testing.T) {
	a := newLifecycleTestApp(t)
	a.db.mu.Lock()
	a.db.data.Settings.Playback.SegmentCacheMB = 16
	a.db.mu.Unlock()
	release := make(chan struct{})
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "video/mp2t")
		w.Header().Set("Content-Length", "10")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "first")
		w.(http.Flusher).Flush()
		<-release
		_, _ = io.WriteString(w, "12345")
	}))
	defer srv.Close()
	a.gw.client = localIdleClient(time.Second)
	defer a.gw.client.CloseIdleConnections()
	fw := &flushRecorder{ResponseRecorder: httptest.NewRecorder(), wrote: make(chan struct{})}
	done := make(chan struct{})
	go func() {
		defer close(done)
		if !a.gw.serveCachedSegment(fw, httptest.NewRequest("GET", "/", nil), srv.URL, nil) {
			t.Error("segment not served")
		}
	}()
	select {
	case <-fw.wrote:
	case <-time.After(time.Second):
		close(release)
		<-done
		t.Fatal("response was not flushed before upstream finished and cache was written")
	}
	close(release)
	<-done
	if fw.Body.String() != "first12345" || fw.Header().Get("X-QQTV-Segment-Cache") != "miss" || fw.Header().Get("Content-Length") != "10" {
		t.Fatalf("streamed response body=%q headers=%v", fw.Body.String(), fw.Header())
	}
	hit := httptest.NewRecorder()
	if !a.gw.serveCachedSegment(hit, httptest.NewRequest("GET", "/", nil), srv.URL, nil) {
		t.Fatal("cache hit not served")
	}
	if hit.Body.String() != "first12345" || hit.Header().Get("X-QQTV-Segment-Cache") != "hit" || hit.Header().Get("Content-Type") != "video/mp2t" || requests.Load() != 1 {
		t.Fatalf("cache hit body=%q headers=%v upstream=%d", hit.Body.String(), hit.Header(), requests.Load())
	}
}

func TestRangeFallbackWhenUpstreamIgnoresRange(t *testing.T) {
	a := newLifecycleTestApp(t)
	var gotRange string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotRange = r.Header.Get("Range")
		w.Header().Set("Content-Type", "video/mp4")
		w.Header().Set("Content-Length", "10")
		_, _ = w.Write([]byte("0123456789"))
	}))
	defer srv.Close()
	a.gw.client = localIdleClient(time.Second)
	defer a.gw.client.CloseIdleConnections()
	req := httptest.NewRequest(http.MethodGet, "http://qqtv.local/g/tok/start", nil)
	req.Header.Set("Range", "bytes=3-5")
	w := httptest.NewRecorder()
	a.gw.serveUpstream(w, req, srv.URL, "tok", false, nil)
	if w.Code != http.StatusPartialContent || w.Body.String() != "345" {
		t.Fatalf("range fallback status=%d body=%q", w.Code, w.Body.String())
	}
	if gotRange != "bytes=3-5" || w.Header().Get("Content-Range") != "bytes 3-5/10" || w.Header().Get("Content-Length") != "3" {
		t.Fatalf("range headers: upstream=%q resp=%v", gotRange, w.Header())
	}
}
