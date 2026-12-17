package main

import (
	"bufio"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// An idle upstream stream must still deliver a body byte right away, so that
// intermediaries that hold headers until the first body byte (the Vite dev
// proxy) let EventSource reach "open".
func TestProxyEventsSendsInitialCommentWhileUpstreamIdle(t *testing.T) {
	release := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer upstream.Close()
	defer close(release)

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("<html><head></head></html>"), 0o600); err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(upstream.URL)
	dash, err := newDashboard(config{
		CoordinatorURL: u, CoordinatorToken: "t", StaticDir: dir,
		Environment: "test", MaxSSEClients: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(dash)
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/api/v1/monitor/events")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	lines := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(resp.Body).ReadString('\n')
		lines <- line
	}()
	select {
	case line := <-lines:
		if line != ": connected\n" {
			t.Fatalf("first line = %q, want %q", line, ": connected\n")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no body byte while the upstream stream is idle")
	}
}
