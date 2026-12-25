package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func newLifecycleTestApp(t *testing.T) *App {
	t.Helper()
	root := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	a := &App{root: root, mediaDir: filepath.Join(root, "media"), skillsDir: filepath.Join(root, "skills"), ctx: ctx, cancel: cancel}
	for _, dir := range []string{a.mediaDir, a.skillsDir} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	db, err := OpenDB(filepath.Join(root, "store.json"))
	if err != nil {
		t.Fatal(err)
	}
	a.db = db
	a.xptx = newXptxState()
	a.live = newLiveState()
	a.dl = newDownloadManager(a)
	a.gw = NewGateway(a)
	t.Cleanup(func() {
		a.stopBackground()
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	return a
}

func waitBackground(t *testing.T, a *App) {
	t.Helper()
	done := make(chan struct{})
	go func() { a.background.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("background work did not stop")
	}
}

func TestSchedulerLifecycleCancellation(t *testing.T) {
	a := newLifecycleTestApp(t)
	a.startScheduler()
	a.cancel()
	waitBackground(t, a)
	if a.beginBackground() {
		a.background.Done()
		t.Fatal("accepted work after shutdown")
	}
}

func TestProbeBackgroundLifecycleAndLimit(t *testing.T) {
	a := newLifecycleTestApp(t)
	started := make(chan struct{}, 12)
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("x"))
		w.(http.Flusher).Flush()
		started <- struct{}{}
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer srv.Close()
	defer close(release)
	a.gw.client = localIdleClient(time.Second)
	defer a.gw.client.CloseIdleConnections()
	a.db.mu.Lock()
	for i := 0; i < 12; i++ {
		id := fmt.Sprintf("probe-%d", i)
		a.db.data.Sources[id] = &Source{ID: id, TitleID: t.Name(), URL: srv.URL, Kind: "mp4", Enabled: true, InSkill: true}
	}
	a.db.mu.Unlock()
	if !a.kickServerProbes(t.Name()) {
		t.Fatal("probe was not admitted")
	}
	for i := 0; i < 4; i++ {
		select {
		case <-started:
		case <-time.After(time.Second):
			a.cancel()
			t.Fatal("probe worker did not start")
		}
	}
	select {
	case <-started:
		a.cancel()
		t.Fatal("more than four probes ran concurrently")
	case <-time.After(50 * time.Millisecond):
	}
	a.cancel()
	waitBackground(t, a)
	for _, s := range a.db.SourcesForTitle(t.Name()) {
		if s.LastProbe != nil {
			t.Fatal("canceled probe wrote a result")
		}
	}
	if a.kickServerProbes(t.Name()) {
		t.Fatal("accepted probe after shutdown")
	}
}

func TestProbeWaitsForRestore(t *testing.T) {
	a := newLifecycleTestApp(t)
	a.db.mu.Lock()
	a.db.data.Sources["restore-probe"] = &Source{ID: "restore-probe", TitleID: t.Name(), URL: "local:missing.mp4", Kind: "local", Enabled: true, InSkill: true}
	a.db.mu.Unlock()
	a.maintenanceMu.Lock()
	accepted := a.kickServerProbes(t.Name())
	time.Sleep(50 * time.Millisecond)
	written := a.db.GetSource("restore-probe").LastProbe != nil
	a.maintenanceMu.Unlock()
	if !accepted || written {
		t.Fatal("probe did not wait for restore lock")
	}
	waitBackground(t, a)
	if a.db.GetSource("restore-probe").LastProbe == nil {
		t.Fatal("probe did not resume after restore")
	}
}

func TestManualTaskCancellation(t *testing.T) {
	a := newLifecycleTestApp(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	item := a.runTaskContext(ctx, "check-follows")
	if item.LastOK {
		t.Fatal("canceled manual task succeeded")
	}
	a.cancel()
	item = a.runTask("check-follows")
	if item.LastOK || item.LastMessage != "应用正在退出" {
		t.Fatalf("shutdown task: %+v", item)
	}
	waitBackground(t, a)
}
