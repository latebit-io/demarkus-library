package web

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/latebit-io/demarkus-library/internal/core/domain"
)

var pulseAt = time.Date(2026, 10, 30, 12, 36, 0, 0, time.UTC)

func pulseOf(op, world, path string, version int) domain.Pulse {
	return domain.Pulse{At: pulseAt, Heard: pulseAt, World: world, Path: path, Op: op, Version: version,
		Agent: "claude-code", User: "ana@example.org"}
}

var activityTrail = trail{Panes: []paneAddr{{Kind: paneActivity}}, Reader: -1, Meta: -1}

// The focused activity pane lists the reader's pulse, its links continuing the trail,
// and connects the stream that keeps it current.
func TestActivityListsThePulse(t *testing.T) {
	live := &fakeWatcher{pulses: [][]domain.Pulse{{
		pulseOf(domain.OpPublish, "team-a", "/plans/q4.md", 3),
		pulseOf(domain.OpArchive, "team-a", "/old.md", 0),
	}}}
	body := get(roomApp(t, pulseRoom(live)), "/t/v").Body.String()
	for _, want := range []string{
		`<section class="pulse" aria-label="Recent activity" hx-sse:connect=`,
		`<h2 class="pulse-head">Recent activity</h2>`,
		`data-activity-by="person"`, `data-activity-by="agent"`,
		`Friday, 30 October 2026 <span>UTC</span>`,
		`<time datetime="2026-10-30T12:36:00Z" title="2026-10-30T12:36:00Z">12:36</time>`,
		`href="/t/v/~/team-a/d/plans/q4.md"`, `>Q4</a>`,
		`<span class="pulse-what">Published <a href="/t/v/~/team-a/d/plans/q4.md/v3"`,
		`<bdi>ana<wbr>@example.org</bdi>`, `<bdi>claude-code</bdi>`,
		`<span class="pulse-gone" title="/old.md">Old</span>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("activity missing %q", want)
		}
	}
	if strings.Contains(body, `href="/t/v/~/team-a/d/old.md`) {
		t.Error("activity links to an archive")
	}
	if got, want := streamURL(body), livePulseURL(activityTrail, 0); got != want {
		t.Errorf("stream = %q, want %q", got, want)
	}
}

// The universe has its own world data. It must not list edits or start
// the Activity stream, even when it has focus or the feed fails.
func TestUniverseSkipsActivity(t *testing.T) {
	for _, url := range []string{"/t/u", "/t/u?view=map", "/t/u/~/w.io/d/x.md", "/t/w.io/d/x.md/~/u"} {
		t.Run(url, func(t *testing.T) {
			live := &fakeWatcher{pulses: [][]domain.Pulse{{pulseOf(domain.OpPublish, "team-a", "/a.md", 1)}}}
			rec := get(roomApp(t, pulseRoom(live)), url)
			body := rec.Body.String()
			if rec.Code != http.StatusOK || live.pulseCalls != 0 || pulseStreamURL(body) != "" ||
				strings.Contains(body, `aria-label="Recent activity"`) || strings.Contains(body, "All activity") {
				t.Errorf("universe requested or rendered activity (status %d, reads %d)", rec.Code, live.pulseCalls)
			}
		})
	}
}

// A failed list says so and still mounts the stream, whose retry swaps the
// list in.
func TestActivityPulseOnAFailedList(t *testing.T) {
	body := get(roomApp(t, pulseRoom(&fakeWatcher{pulseFails: 1})), "/t/v").Body.String()
	for _, want := range []string{
		`<li class="pulse-quiet">Recent activity is unavailable right now</li>`,
		`hx-sse:connect="`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("activity missing %q", want)
		}
	}
	if strings.Contains(body, "No recent changes") {
		t.Error("a failed list reads as a quiet room")
	}
}

// A refused activity list must not prevent browsing the universe.
func TestUniverseIgnoresRefusedActivity(t *testing.T) {
	rec := get(roomApp(t, pulseRoom(&fakeWatcher{pulseErr: domain.ErrUnauthorized})), "/t/u")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `class="worlds"`) {
		t.Errorf("status = %d, want the world cards", rec.Code)
	}
}

func pulseRoom(live *fakeWatcher) Room {
	svc := &fakeReading{floor: testFloor(), doc: domain.Document{Title: "Doc", Path: "/x.md", HTML: "<p>x</p>"}}
	return NewRoom(svc, "soul.demarkus.io", "/index.md").WithLiveEditions(live)
}

func TestLivePulseStream(t *testing.T) {
	t.Parallel()
	a, b := pulseOf(domain.OpPublish, "team-a", "/a.md", 1), pulseOf(domain.OpAppend, "team-a", "/b.md", 2)
	tests := []struct {
		name       string
		pulses     [][]domain.Pulse
		err        error
		fails      int
		signals    int
		wantFrames int
		wantDone   bool
	}{
		{name: "the first list goes out at connect", pulses: [][]domain.Pulse{{a}}, wantFrames: 1},
		{name: "an empty first list still goes out", pulses: [][]domain.Pulse{{}}, wantFrames: 1},
		{name: "a failed list retries with no write to prompt it", pulses: [][]domain.Pulse{{a}}, fails: 1, wantFrames: 1},
		{name: "a write the reader cannot see sends nothing", pulses: [][]domain.Pulse{{a}, {a}}, signals: 1, wantFrames: 1},
		{name: "a write the reader sees swaps the list", pulses: [][]domain.Pulse{{a}, {b, a}}, signals: 1, wantFrames: 2},
		{name: "refused at connect ends the stream", err: domain.ErrUnauthorized, signals: 1, wantDone: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			live := &fakeWatcher{pulses: tt.pulses, pulseErr: tt.err, pulseFails: tt.fails, pulseSignals: tt.signals}
			rec := get(roomApp(t, pulseRoom(live)), livePulseURL(activityTrail, 0))
			body := rec.Body.String()
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d: %s", rec.Code, body)
			}
			if got := strings.Count(body, `hx-target="find .pulse-list"`); got != tt.wantFrames {
				t.Errorf("frames = %d, want %d:\n%s", got, tt.wantFrames, body)
			}
			if got := strings.Contains(body, "event: done"); got != tt.wantDone {
				t.Errorf("done sent = %v, want %v", got, tt.wantDone)
			}
		})
	}
}

// The stream serves only the focused activity pane.
func TestLivePulseTargets(t *testing.T) {
	t.Parallel()
	live := pulseRoom(&fakeWatcher{})
	floor := trail{Panes: []paneAddr{{Kind: paneFloor}}, Reader: -1, Meta: -1}
	tests := []struct {
		name   string
		room   Room
		target string
		want   int
	}{
		{"the activity pane", live, livePulseURL(activityTrail, 0), http.StatusOK},
		{"the universe", live, livePulseURL(floor, 0), http.StatusBadRequest},
		{"no change feed", NewRoom(&fakeReading{}, "soul.demarkus.io", "/index.md"), livePulseURL(activityTrail, 0), http.StatusNotFound},
		{"a document", live, LivePulsePath + "?trail=w.io%2Fd%2Fx.md&idx=0", http.StatusBadRequest},
		{"junk trail", live, LivePulsePath + "?trail=%2F%2F&idx=0", http.StatusBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if rec := get(roomApp(t, tt.room), tt.target); rec.Code != tt.want {
				t.Errorf("status = %d, want %d", rec.Code, tt.want)
			}
		})
	}
}

func TestActivityEditionLinks(t *testing.T) {
	tests := []struct {
		op      string
		version int
		action  string
		edition string
	}{
		{domain.OpPublish, 3, "Published", "/t/v/~/team-a/d/a.md/v3"},
		{domain.OpAppend, 4, "Appended", "/t/v/~/team-a/d/a.md/v4"},
		{domain.OpArchive, 5, "Archived", ""},
		{"rename", 0, "Written", ""},
	}
	for _, tt := range tests {
		t.Run(tt.op, func(t *testing.T) {
			p := pulseOf(tt.op, "team-a", "/a.md", tt.version)
			got := pulseList([]domain.Pulse{p}, nil, activityTrail, 0).Days[0].Items[0]
			if got.Action != tt.action || got.EditionURL != tt.edition || (got.Link == nil) != (tt.op == domain.OpArchive) {
				t.Errorf("entry = %+v, want %q with edition %q", got, tt.action, tt.edition)
			}
		})
	}
}

// After a list the stream waits pulseSettle before the next, so a burst of
// writes coalesces into the watcher's one pending signal.
func TestLivePulseSettlesBetweenLists(t *testing.T) {
	t.Parallel()
	live := &fakeWatcher{pulses: [][]domain.Pulse{{pulseOf(domain.OpPublish, "team-a", "/a.md", 1)}}, pulseSignals: 1}
	start := time.Now()
	get(roomApp(t, pulseRoom(live)), livePulseURL(activityTrail, 0))
	if elapsed := time.Since(start); elapsed < pulseSettle {
		t.Errorf("stream ended %v after a list, want at least %v", elapsed, pulseSettle)
	}
}
