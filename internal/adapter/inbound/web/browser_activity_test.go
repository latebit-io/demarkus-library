//go:build browser && unix

package web

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/latebit-io/demarkus-library/internal/core/domain"
)

// Hold the second list until the reader is in the middle of a search.
type activityWatcher struct {
	*fakeWatcher
	changed <-chan struct{}
}

func (w activityWatcher) WatchPulse(context.Context) <-chan struct{} { return w.changed }

func TestBrowserActivityLiveFilter(t *testing.T) {
	first := pulseOf(domain.OpAppend, "w.io", "/notes.md", 1)
	first.User = "sam+docs@example.org"
	other := pulseOf(domain.OpPublish, "w.io", "/guide.md", 2)
	next := pulseOf(domain.OpAppend, "w.io", "/index.md", 3)
	next.User = first.User
	old := []domain.Pulse{first, other}
	revised := other
	revised.Version++
	live := &fakeWatcher{pulses: [][]domain.Pulse{old, old, {next, first, other}, {revised, next, first}}}
	change := make(chan struct{}, 1)
	// The pulse stays open alongside the initial page and static requests.
	// Only the synchronized watcher handles the stream.
	app := roomApp(t, pulseRoom(live).WithLiveEditions(activityWatcher{live, change}))
	StaticRoutes(app, "")
	srv := httptest.NewServer(app)
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(change) })
	b := launchBrowser(t)
	b.navigate(t, srv.URL+"/t/v")
	b.waitFor(t, `document.querySelector(".pulse-state[data-live]")`)
	b.eval(t, `window.visible = () => document.querySelectorAll(".pulse-entry:not([hidden])").length;
		window.finder = document.querySelector(".pulse-search input");
		document.querySelector('[data-activity-filter="append"]').click();
		finder.focus(); finder.value = "sam+docs"; finder.dispatchEvent(new Event("input"))`)
	b.waitFor(t, `visible() === 1`)
	change <- struct{}{}
	b.waitFor(t, `visible() === 2 && document.activeElement === finder && finder.value === "sam+docs" &&
		document.querySelectorAll(".pulse-new").length === 1 &&
		document.querySelector('.pulse-filters [aria-pressed="true"]').textContent === "Appended 2" &&
		document.querySelector(".pulse-what a").pathname === "/t/v/~/w.io/d/index.md/v3"`)

	b.eval(t, `finder.value = "no matches"; finder.dispatchEvent(new Event("input"))`)
	b.waitFor(t, `!visible() && !document.querySelector(".pulse-day:not([hidden])") &&
		document.querySelector(".pulse-empty button").offsetWidth`)
	b.eval(t, `document.querySelector(".pulse-empty button").click()`)
	b.waitFor(t, `visible() === 3 && !finder.value && document.activeElement === finder`)

	b.eval(t, `document.querySelector(".pulse-what a").focus()`)
	change <- struct{}{}
	b.waitFor(t, `document.querySelector(".pulse-new").dataset.path === "w.io/guide.md" &&
		document.activeElement.pathname === "/t/v/~/w.io/d/index.md/v3"`)
}

func TestBrowserActivityBylineAndTrail(t *testing.T) {
	a := pulseOf(domain.OpAppend, "w.io", "/x.md", 3)
	both := pulseOf(domain.OpPublish, "w.io", "/other.md", 4)
	both.Agent += "-other"
	archive := pulseOf(domain.OpArchive, "w.io", "/old.md", 1)
	archive.User = ""
	live := &fakeWatcher{signals: signalsThenClose(0), pulses: [][]domain.Pulse{{a, both, archive}}}
	srv := browserServer(t, roomApp(t, pulseRoom(live).WithPaneScroll()))
	b := launchBrowser(t)
	b.navigate(t, srv.URL+"/t/u")
	b.eval(t, `window.entries = () => Array.from(document.querySelectorAll(".pulse-entry:not([hidden])"), el => el.dataset.path).join(",");
		document.querySelector("a.nav-activity").click()`)
	b.waitFor(t, `location.pathname === "/t/u/~/v" && document.querySelector(".pulse-filters").offsetWidth`)
	b.eval(t, `document.querySelector('[data-activity-by="agent"]').click()`)
	b.waitFor(t, `entries() === "w.io/x.md,w.io/old.md" && !document.querySelector(".pulse-entry[data-op=archive] a")`)
	b.eval(t, `document.querySelector('[data-activity-by="person"]').click()`)
	b.waitFor(t, `entries() === "w.io/x.md,w.io/other.md"`)
	b.eval(t, `document.querySelector(".pulse-title a").click()`)
	b.waitFor(t, `location.pathname === "/t/u/~/v/~/w.io/d/x.md" && entries() === "w.io/x.md,w.io/other.md" &&
		document.querySelector(".pulse-person-filter bdi").textContent === "ana@example.org"`)
	b.eval(t, `document.querySelector(".pulse-person-filter").click()`)
	b.waitFor(t, `entries() === "w.io/x.md,w.io/other.md,w.io/old.md" && document.activeElement.matches(".pulse-search input")`)
}

// A saved trail can contain two activity panes, though clicking the door
// normally refocuses the existing one. Each list has its own controls.
func TestBrowserActivityPanesFilterIndependently(t *testing.T) {
	live := &fakeWatcher{pulses: [][]domain.Pulse{{
		pulseOf(domain.OpPublish, "w.io", "/a.md", 2),
		pulseOf(domain.OpAppend, "w.io", "/b.md", 4),
	}}}
	srv := browserServer(t, roomApp(t, pulseRoom(live).WithPaneScroll()))
	b := launchBrowser(t)
	b.navigate(t, srv.URL+"/t/v/~/v")
	b.waitFor(t, `document.querySelectorAll(".pulse-tools:not([hidden])").length === 2`)
	b.eval(t, `document.querySelector('[data-activity-filter="append"]').click();
		document.querySelector('.focused [data-activity-filter="publish"]').click()`)
	b.eval(t, `window.ops = () => Array.from(document.querySelectorAll(".pulse-entry:not([hidden])"), row => row.dataset.op).join()`)
	b.waitFor(t, `ops() === "append,publish"`)
	b.eval(t, `document.querySelector(".focused .pulse-entry:not([hidden]) .pulse-title a").click()`)
	b.waitFor(t, `location.pathname === "/t/v/~/v/~/w.io/d/a.md" && ops() === "publish"`)
	b.eval(t, `document.querySelector(".canvas > .spine").click()`)
	b.waitFor(t, `ops() === "append,publish"`)
}
