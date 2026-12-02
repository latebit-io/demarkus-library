//go:build browser && unix

package web

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/latebit-io/demarkus-library/internal/core/domain"
)

// A boosted swap that removes an open SSE connection closes it quietly: the
// extension's cleanup once left an unhandled AbortError on every navigation.
func TestBrowserSwapClosesStreamQuietly(t *testing.T) {
	svc := &fakeReading{docs: map[string]domain.Document{
		"/a.md": {Title: "A", Path: "/a.md", HTML: `<div hx-sse:connect="/sse-open"></div><p><a href="b.md">next</a></p>`},
		"/b.md": {Title: "B", Path: "/b.md", HTML: "<p>b</p>"},
	}}
	app := readingApp(t, svc)
	StaticRoutes(app, "")
	// The stream stays open, so it is served beside the one-at-a-time room.
	opened := make(chan struct{})
	var once sync.Once
	var mu sync.Mutex
	mux := http.NewServeMux()
	mux.HandleFunc("/sse-open", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, ": open\n\n")
		w.(http.Flusher).Flush()
		once.Do(func() { close(opened) })
		<-r.Context().Done()
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		app.ServeHTTP(w, r)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	b := launchBrowser(t)

	b.navigate(t, srv.URL+"/t/w.io/d/a.md")
	select {
	case <-opened:
	case <-time.After(5 * time.Second):
		t.Fatal("the page never opened its stream")
	}
	time.Sleep(200 * time.Millisecond) // the reader is reading
	b.eval(t, `window.__rejections = []; addEventListener("unhandledrejection", e => __rejections.push(String(e.reason)))`)
	x, y := b.centre(t, `.pane.focused .doc-body a[href^="/t/"]`)
	b.click(t, x, y)
	b.waitFor(t, `location.pathname.endsWith("/b.md")`) // the trail redraws a's pane, the old element gone
	time.Sleep(300 * time.Millisecond)
	if got := b.eval(t, `__rejections`); got == nil || len(got.([]any)) != 0 {
		t.Errorf("unhandled rejections on the swap: %v", got)
	}
}
