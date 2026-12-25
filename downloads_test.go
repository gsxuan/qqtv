package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestDownloadQueuedCancellation(t *testing.T) {
	a := newLifecycleTestApp(t)
	for i := 0; i < cap(a.dl.sem); i++ {
		a.dl.sem <- struct{}{}
	}
	task := &DownloadTask{ID: "queued", Status: "queued", URL: "http://example.invalid/video"}
	if err := a.dl.enqueue(task); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	a.handleDownloads(w, httptest.NewRequest("DELETE", "/api/downloads?id=queued", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), "canceled") {
		t.Fatalf("cancel: %d %s", w.Code, w.Body.String())
	}
	waitBackground(t, a)
	if got := a.db.GetDownload(task.ID); got == nil || got.Status != "canceled" {
		t.Fatalf("queued task: %+v", got)
	}
	if len(a.dl.sem) != cap(a.dl.sem) {
		t.Fatal("canceled queue task consumed a slot")
	}
}

func TestDownloadQueueBoundAndHTTP429(t *testing.T) {
	a := newLifecycleTestApp(t)
	for i := 0; i < cap(a.dl.sem); i++ {
		a.dl.sem <- struct{}{}
	}
	for i := 0; i < maxPendingDownloads; i++ {
		if err := a.dl.enqueue(&DownloadTask{ID: fmt.Sprint(i), Status: "queued", URL: "http://example.invalid/video"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.dl.enqueue(&DownloadTask{ID: "overflow"}); !errors.Is(err, errDownloadQueueFull) {
		t.Fatalf("queue error: %v", err)
	}
	if a.db.GetDownload("overflow") != nil {
		t.Fatal("saved rejected task")
	}
	a.db.mu.Lock()
	a.db.data.Sources["source"] = &Source{ID: "source", Enabled: true, URL: "http://example.invalid/video.mp4"}
	a.db.mu.Unlock()
	w := httptest.NewRecorder()
	a.handleDownloads(w, httptest.NewRequest("POST", "/api/downloads", strings.NewReader(`{"sourceId":"source"}`)))
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("queue status: %d %s", w.Code, w.Body.String())
	}
	if len(a.db.ListDownloads()) != maxPendingDownloads {
		t.Fatal("HTTP overflow saved an invalid task")
	}
	a.cancel()
	waitBackground(t, a)
}

func TestDownloadIdleTimeoutReleasesWorker(t *testing.T) {
	a := newLifecycleTestApp(t)
	released := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("x"))
		w.(http.Flusher).Flush()
		<-r.Context().Done()
		close(released)
	}))
	defer srv.Close()
	a.gw.client = localIdleClient(80 * time.Millisecond)
	defer a.gw.client.CloseIdleConnections()
	if err := a.dl.enqueue(&DownloadTask{ID: "slow", Status: "queued", URL: srv.URL, Kind: "mp4"}); err != nil {
		t.Fatal(err)
	}
	waitBackground(t, a)
	if len(a.dl.sem) != 0 || a.dl.isRunning("slow") {
		t.Fatal("stalled download retained worker")
	}
	if task := a.db.GetDownload("slow"); task.Status != "error" {
		t.Fatalf("slow task: %+v", task)
	}
	select {
	case <-released:
	case <-time.After(time.Second):
		t.Fatal("upstream not canceled")
	}
}

func TestDownloadShutdownCancellation(t *testing.T) {
	a := newLifecycleTestApp(t)
	started := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("x"))
		w.(http.Flusher).Flush()
		close(started)
		<-r.Context().Done()
	}))
	defer srv.Close()
	a.gw.client = localIdleClient(time.Second)
	defer a.gw.client.CloseIdleConnections()
	if err := a.dl.enqueue(&DownloadTask{ID: "running", Status: "queued", URL: srv.URL}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("download did not start")
	}
	a.cancel()
	waitBackground(t, a)
	if task := a.db.GetDownload("running"); task.Status != "canceled" {
		t.Fatalf("shutdown task: %+v", task)
	}
	if err := a.dl.enqueue(&DownloadTask{ID: "after-shutdown"}); err == nil {
		t.Fatal("accepted download after shutdown")
	}
}

func TestDirectDownloadFinalProgress(t *testing.T) {
	a := newLifecycleTestApp(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("video")) }))
	defer srv.Close()
	a.gw.client = localIdleClient(time.Second)
	defer a.gw.client.CloseIdleConnections()
	if err := a.dl.enqueue(&DownloadTask{ID: "done", TitleID: "title", TitleName: "video", Status: "queued", URL: srv.URL}); err != nil {
		t.Fatal(err)
	}
	waitBackground(t, a)
	got := a.db.GetDownload("done")
	if got.Status != "done" || got.Bytes != 5 || got.DoneSegments != 1 {
		t.Fatalf("final progress: %+v", got)
	}
	if _, err := a.downloadDirect(context.Background(), &DownloadTask{ID: "invalid", URL: "http://["}); err == nil {
		t.Fatal("invalid URL accepted")
	}
}
