package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// All upstream traffic in these tests is to an explicitly allowed local mock.
func newSearchTestApp(t *testing.T, handler http.HandlerFunc, sites int) (*App, *httptest.Server) {
	t.Helper()
	root := t.TempDir()
	db, err := OpenDB(filepath.Join(root, "store.json"))
	if err != nil {
		t.Fatal(err)
	}
	db.UpdateSecurity(func(config *SecurityConfig) { config.AllowPrivateUpstream = true })
	a := &App{root: root, db: db, xptx: newXptxState()}
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	// No environment proxy is used by the local test client.
	a.gw = &Gateway{client: server.Client()}
	skill := &XptxSkill{ID: "mock", Name: "mock"}
	for i := 0; i < sites; i++ {
		skill.Sites = append(skill.Sites, &XptxSite{
			Key: fmt.Sprintf("mock:%d", i), SkillID: skill.ID, Name: fmt.Sprintf("mock %d", i),
			Type: 1, API: server.URL, TimeoutSec: 5,
			Enabled: true, Supported: true, Searchable: true,
		})
	}
	a.setXptxSkills(map[string]*XptxSkill{skill.ID: skill})
	return a, server
}

func awaitSearchCondition(t *testing.T, condition func() bool) {
	t.Helper()
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for !condition() {
		select {
		case <-deadline.C:
			t.Fatal("timed out waiting for search state")
		case <-ticker.C:
		}
	}
}

func awaitSearchError(t *testing.T, results <-chan error) error {
	t.Helper()
	select {
	case err := <-results:
		return err
	case <-time.After(3 * time.Second):
		t.Fatal("search did not return promptly")
		return nil
	}
}

func TestSearchCancellationStopsUpstream(t *testing.T) {
	started := make(chan struct{}, 1)
	stopped := make(chan struct{}, 1)
	a, _ := newSearchTestApp(t, func(w http.ResponseWriter, r *http.Request) {
		started <- struct{}{}
		<-r.Context().Done()
		stopped <- struct{}{}
	}, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	results := make(chan error, 1)
	go func() { _, err := a.runSearch(ctx, "cancel", nil); results <- err }()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("upstream did not start")
	}
	cancel()
	if err := awaitSearchError(t, results); !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want cancellation", err)
	}
	select {
	case <-stopped:
	case <-time.After(3 * time.Second):
		t.Fatal("disconnected search left upstream running")
	}
	a.xptx.mu.RLock()
	defer a.xptx.mu.RUnlock()
	if len(a.xptx.health) != 0 || len(a.xptx.searchCache) != 0 {
		t.Fatal("cancellation must not poison site health or warm the cache")
	}
}

func TestSearchCMSConcurrencyAcrossRequests(t *testing.T) {
	var active, peak, calls atomic.Int32
	release := make(chan struct{})
	a, _ := newSearchTestApp(t, func(w http.ResponseWriter, r *http.Request) {
		current := active.Add(1)
		defer active.Add(-1)
		for previous := peak.Load(); current > previous && !peak.CompareAndSwap(previous, current); previous = peak.Load() {
		}
		calls.Add(1)
		select {
		case <-release:
			_, _ = w.Write([]byte(`{"list":[{"vod_id":"1","vod_name":"mock"}]}`))
		case <-r.Context().Done():
		}
	}, 30)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	results := make(chan error, 3)
	for i := 0; i < 3; i++ {
		go func(i int) { _, err := a.runSearch(ctx, fmt.Sprint(i), nil); results <- err }(i)
	}
	awaitSearchCondition(t, func() bool { return active.Load() == xptxCMSConcurrency })
	close(release)
	for i := 0; i < 3; i++ {
		if err := awaitSearchError(t, results); err != nil {
			t.Fatal(err)
		}
	}
	if peak.Load() > xptxCMSConcurrency || calls.Load() != 90 {
		t.Fatalf("peak = %d, calls = %d; want <= %d and 90", peak.Load(), calls.Load(), xptxCMSConcurrency)
	}
}

func TestSearchAdmissionAndSSE429(t *testing.T) {
	a := &App{xptx: newXptxState()}
	for i := 0; i < xptxSearchConcurrency; i++ {
		if err := a.admitSearch(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	defer func() {
		for i := 0; i < xptxSearchConcurrency; i++ {
			<-a.xptx.searchSlots
		}
	}()
	if _, err := a.runSearch(context.Background(), "busy", nil); !errors.Is(err, errSearchBusy) {
		t.Fatalf("runSearch error = %v", err)
	}
	for _, handler := range []http.HandlerFunc{a.handleSearch, a.handleSearchStream} {
		response := httptest.NewRecorder()
		handler(response, httptest.NewRequest(http.MethodGet, "/api/search?q=busy", nil))
		if response.Code != http.StatusTooManyRequests || strings.HasPrefix(response.Header().Get("Content-Type"), "text/event-stream") {
			t.Fatalf("busy response = %d, %s", response.Code, response.Header().Get("Content-Type"))
		}
	}
	a.putSearchCache("cached", []byte(`{"query":"cached","groups":[]}`))
	for _, handler := range []http.HandlerFunc{a.handleSearch, a.handleSearchStream} {
		response := httptest.NewRecorder()
		handler(response, httptest.NewRequest(http.MethodGet, "/api/search?q=cached", nil))
		if response.Code != http.StatusOK {
			t.Fatalf("cached search must bypass admission: %d", response.Code)
		}
	}
}

func TestSharedSearchCancellationDoesNotKillOtherWaiter(t *testing.T) {
	var calls atomic.Int32
	release := make(chan struct{})
	a, _ := newSearchTestApp(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		select {
		case <-release:
			_, _ = w.Write([]byte(`{"list":[]}`))
		case <-r.Context().Done():
		}
	}, 1)
	firstCtx, cancelFirst := context.WithCancel(context.Background())
	defer cancelFirst()
	secondCtx, cancelSecond := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelSecond()
	first, second := make(chan error, 1), make(chan error, 1)
	go func() { _, err := a.sharedSearch(firstCtx, "same", "same"); first <- err }()
	awaitSearchCondition(t, func() bool { return calls.Load() == 1 })
	go func() { _, err := a.sharedSearch(secondCtx, "same", "same"); second <- err }()
	awaitSearchCondition(t, func() bool {
		a.xptx.mu.RLock()
		defer a.xptx.mu.RUnlock()
		flight := a.xptx.inflight["same"]
		return flight != nil && flight.users == 2
	})
	cancelFirst()
	if err := awaitSearchError(t, first); !errors.Is(err, context.Canceled) {
		t.Fatalf("first error = %v", err)
	}
	close(release)
	if err := awaitSearchError(t, second); err != nil {
		t.Fatalf("remaining waiter failed: %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("same query invoked %d upstream requests", calls.Load())
	}
	if _, ok := a.getSearchCache("same"); !ok {
		t.Fatal("completed shared result was not cached")
	}
}

func TestSharedSearchLastWaiterCancelsWork(t *testing.T) {
	started, stopped := make(chan struct{}, 1), make(chan struct{}, 1)
	a, _ := newSearchTestApp(t, func(w http.ResponseWriter, r *http.Request) {
		started <- struct{}{}
		<-r.Context().Done()
		stopped <- struct{}{}
	}, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	results := make(chan error, 1)
	go func() { _, err := a.sharedSearch(ctx, "last", "last"); results <- err }()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("shared work did not start")
	}
	cancel()
	if err := awaitSearchError(t, results); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	select {
	case <-stopped:
	case <-time.After(3 * time.Second):
		t.Fatal("last waiter left detached upstream work")
	}
	awaitSearchCondition(t, func() bool { return len(a.xptx.searchSlots) == 0 && len(a.xptx.siteSlots) == 0 })
	if _, ok := a.getSearchCache("last"); ok {
		t.Fatal("cancelled shared search must not prewarm")
	}
}

func TestXptxSlotWaitCancellation(t *testing.T) {
	a := &App{xptx: newXptxState()}
	for i := 0; i < xptxNodeConcurrency; i++ {
		a.xptx.nodeSlots <- struct{}{}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := a.runXptxNode(ctx, map[string]any{"op": "ping"}, time.Second); !errors.Is(err, context.Canceled) {
		t.Fatalf("queued Node error = %v", err)
	}
	if cap(a.xptx.siteSlots) != 10 || cap(a.xptx.nodeSlots) != 2 {
		t.Fatal("unexpected process-wide upstream limits")
	}
}

func TestXptxQueuedSlotsRespectCancellation(t *testing.T) {
	for _, size := range []int{xptxCMSConcurrency, xptxNodeConcurrency} {
		slots := make(chan struct{}, size)
		for i := 0; i < size; i++ {
			slots <- struct{}{}
		}
		ctx, cancel := context.WithCancel(context.Background())
		started := make(chan struct{})
		results := make(chan error, 1)
		go func() {
			close(started)
			results <- acquireXptxSlot(ctx, slots)
		}()
		<-started
		cancel()
		if err := awaitSearchError(t, results); !errors.Is(err, context.Canceled) {
			t.Fatalf("queued slot error = %v", err)
		}
		if len(slots) != size {
			t.Fatal("cancelled waiter changed occupied slots")
		}
	}
}

func TestSearchStreamCancellationStopsUpstream(t *testing.T) {
	started, stopped := make(chan struct{}, 1), make(chan struct{}, 1)
	a, _ := newSearchTestApp(t, func(w http.ResponseWriter, r *http.Request) {
		started <- struct{}{}
		<-r.Context().Done()
		stopped <- struct{}{}
	}, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	results := make(chan error, 1)
	go func() {
		a.handleSearchStream(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/search/stream?q=cancel", nil).WithContext(ctx))
		results <- nil
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("SSE upstream did not start")
	}
	cancel()
	_ = awaitSearchError(t, results)
	select {
	case <-stopped:
	case <-time.After(3 * time.Second):
		t.Fatal("SSE left upstream running after disconnect")
	}
	if _, ok := a.getSearchCache("cancel"); ok {
		t.Fatal("disconnected SSE search must not prewarm")
	}
}

func TestXptxNodeEnvironmentAndOutputLimit(t *testing.T) {
	t.Setenv("QQTV_TEST_SECRET", "do-not-inherit")
	t.Setenv("NODE_OPTIONS", "--require=untrusted.js")
	t.Setenv("NODE_TLS_REJECT_UNAUTHORIZED", "0")
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1234")
	joined := strings.Join(xptxNodeEnv(), "\n")
	for _, forbidden := range []string{"QQTV_TEST_SECRET", "NODE_OPTIONS", "NODE_TLS_REJECT_UNAUTHORIZED", "HTTPS_PROXY"} {
		if strings.Contains(joined, forbidden+"=") {
			t.Fatalf("inherited %s", forbidden)
		}
	}
	buffer := &cappedBuffer{limit: 2}
	_, _ = buffer.Write([]byte("abc"))
	if !buffer.overflow || string(buffer.Bytes()) != "ab" {
		t.Fatal("output overflow was not detected")
	}
}

func TestXptxNodeEnforcesHostPrivatePolicy(t *testing.T) {
	if os.Getenv("XPTX_NODE") == "" {
		t.Skip("set XPTX_NODE to an installed local Node runtime")
	}
	var calls atomic.Int32
	a, server := newSearchTestApp(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = w.Write([]byte(`async function search() { return [{title: "mock"}]; }`))
	}, 0)
	a.db.UpdateSecurity(func(config *SecurityConfig) { config.AllowPrivateUpstream = false })
	req := map[string]any{
		"op": "search", "query": "mock", "cacheDir": a.xptxRunnerCacheDir(),
		// A request cannot override the server's actual security setting.
		"allowPrivateUpstream": true,
		"sites":                []map[string]any{{"key": "mock", "ext": server.URL, "timeoutMs": 2000}},
	}
	result, err := a.runXptxNode(context.Background(), req, 10*time.Second)
	if err != nil || !strings.Contains(string(result), "拦截") || calls.Load() != 0 {
		t.Fatalf("private block = %s, err = %v, calls = %d", result, err, calls.Load())
	}
	a.db.UpdateSecurity(func(config *SecurityConfig) { config.AllowPrivateUpstream = true })
	result, err = a.runXptxNode(context.Background(), req, 10*time.Second)
	if err != nil || !strings.Contains(string(result), `"title":"mock"`) || calls.Load() != 1 {
		t.Fatalf("explicit local allow = %s, err = %v, calls = %d", result, err, calls.Load())
	}
}

func TestXptxEmbeddedRunnerPing(t *testing.T) {
	if os.Getenv("XPTX_NODE") == "" {
		t.Skip("set XPTX_NODE to an installed local Node runtime")
	}
	a := &App{root: t.TempDir(), xptx: newXptxState()}
	result, err := a.runXptxNode(context.Background(), map[string]any{"op": "ping"}, 10*time.Second)
	if err != nil || !strings.Contains(string(result), `"ok":true`) {
		t.Fatalf("embedded bundle ping = %s, error = %v", result, err)
	}
}
