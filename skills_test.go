package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestReadMaybeLocalRejectsOversizedResponse(t *testing.T) {
	a := newLifecycleTestApp(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, strings.Repeat("x", (8<<20)+1)) }))
	defer srv.Close()
	a.gw.client = localIdleClient(time.Second)
	defer a.gw.client.CloseIdleConnections()
	if _, err := a.readMaybeLocal(context.Background(), srv.URL); err == nil {
		t.Fatal("silently truncated oversized response")
	}
	if _, err := a.readMaybeLocal(context.Background(), "http://["); err == nil {
		t.Fatal("invalid request accepted")
	}
}

func TestReadMaybeLocalUsesGatewayAndCancellation(t *testing.T) {
	a := newLifecycleTestApp(t)
	started := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { close(started); <-r.Context().Done() }))
	defer srv.Close()
	a.gw.client = localIdleClient(time.Second)
	defer a.gw.client.CloseIdleConnections()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, err := a.readMaybeLocal(ctx, srv.URL); done <- err }()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("gateway request did not start")
	}
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("cancellation ignored")
		}
	case <-time.After(time.Second):
		t.Fatal("read did not cancel")
	}
}

func TestConcurrentSkillReloadSerialization(t *testing.T) {
	a := newLifecycleTestApp(t)
	if err := os.WriteFile(filepath.Join(a.skillsDir, "test-skill.json"), []byte(`{"id":"test-skill","name":"test","type":"catalog","items":[]}`), 0644); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := a.LoadSkills(); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	_, _, count := a.db.Counts()
	if count != 1 {
		t.Fatalf("skill count: %d", count)
	}
}
