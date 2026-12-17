package web

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/labstack/echo/v5"
	"github.com/latebit-io/demarkus-library/internal/core/domain"
)

func TestTrailRendersModesAndFocusedLive(t *testing.T) {
	svc := &fakeReading{
		docs: map[string]domain.Document{
			"/a.md": {Title: "Pane A", Path: "/a.md", HTML: "<p>a</p>", Status: "accepted"},
			"/b.md": {Title: "Pane B", Path: "/b.md", HTML: "<p>b</p>", Status: "draft"},
			"/c.md": {Title: "Pane C", Path: "/c.md", HTML: "<p>c</p>", Status: "wip",
				Tags: []string{"adr"}, Version: "3"},
		},
	}
	rec := get(readingApp(t, svc), "/t/w.io/d/a.md/~/w.io/d/b.md/~/w.io/d/c.md")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	body := rec.Body.String()

	// Focused-live policy: only the focused pane reads live.
	want := []string{"ReadCached /a.md", "ReadCached /b.md", "Read /c.md"}
	if strings.Join(svc.calls, ",") != strings.Join(want, ",") {
		t.Errorf("calls = %v, want %v", svc.calls, want)
	}

	// Display modes by distance from focus (decision 3).
	for _, wantFrag := range []string{
		`class="pane spine"`,   // pane A
		`class="pane body"`,    // pane B — immediate parent
		`class="pane focused"`, // pane C
	} {
		if !strings.Contains(body, wantFrag) {
			t.Errorf("canvas missing %q", wantFrag)
		}
	}
	// A collapsed pane keeps its trust signal (ADR 0006 §2, amended): pane A is
	// accepted, so its spine carries the status dot.
	if !strings.Contains(body, `class="spine-status status-accepted"`) {
		t.Errorf("spine lost its status dot (ADR 0006 §2, amended)")
	}
	// Only the focused pane renders the margin.
	if got := strings.Count(body, `class="doc-meta"`); got != 1 {
		t.Errorf("doc-meta count = %d, want 1 (focused only)", got)
	}
	// The parent renders its body, the spine does not.
	if !strings.Contains(body, "<p>b</p>") || strings.Contains(body, "<p>a</p>") {
		t.Errorf("pane body rendering wrong: parent body and no spine body expected")
	}
	if !strings.Contains(body, `class="canvas"`) {
		t.Errorf("canvas main missing")
	}
}

func TestTrailLinksCarryPostClickState(t *testing.T) {
	svc := &fakeReading{
		docs: map[string]domain.Document{
			"/a.md": {Title: "A", Path: "/a.md", HTML: `<p><a href="/b.md">to b</a> <a href="/z.md">to z</a></p>`},
			"/b.md": {Title: "B", Path: "/b.md", HTML: "<p>b</p>"},
		},
	}
	body := get(readingApp(t, svc), "/t/w.io/d/a.md/~/w.io/d/b.md?focus=0").Body.String()

	// The link to the pane already open to the right: same path, focus
	// jumps (dedup) — and it is the highlighted breadcrumb. (previewize adds
	// hover attrs between href and class, so assert both, not their adjacency.)
	if !strings.Contains(body, `href="/t/w.io/d/a.md/~/w.io/d/b.md"`) ||
		!strings.Contains(body, `class="active-link"`) {
		t.Errorf("active link to open pane missing: %s", body)
	}
	// A link to a new doc from pane 0 truncates pane 1 away and appends.
	if !strings.Contains(body, `href="/t/w.io/d/a.md/~/w.io/d/z.md"`) {
		t.Errorf("post-click trail URL missing for new target")
	}
}

func TestTrailReaderOverlayRenders(t *testing.T) {
	svc := &fakeReading{docs: map[string]domain.Document{
		"/a.md": {Title: "Pane A", Path: "/a.md", HTML: "<p>a</p>", Status: "accepted", Version: "2"},
	}}
	body := get(readingApp(t, svc), "/t/w.io/d/a.md?reader=0").Body.String()
	for _, want := range []string{
		`class="reader-backdrop"`,
		`class="reader-panel"`,
		`class="reader-close" href="/t/w.io/d/a.md"`,
		`id="ui:reader-details" popover`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("overlay missing %q", want)
		}
	}
	// The canvas still renders behind the overlay — context preserved.
	if !strings.Contains(body, `class="canvas"`) {
		t.Error("canvas should still render behind the reader overlay")
	}
	// The same record is available in Reader and on the focused pane.
	if got := strings.Count(body, `class="doc-meta"`); got != 2 {
		t.Errorf("doc-meta count = %d, want 2 (focused pane + overlay)", got)
	}
}

func TestTrailReaderIsALensNotANavigation(t *testing.T) {
	// Regression: opening reader on a NON-focused pane must not relayout the
	// canvas behind — focus stays put, the overlay just shows that pane's doc.
	svc := &fakeReading{docs: map[string]domain.Document{
		"/a.md": {Title: "Pane A", Path: "/a.md", HTML: "<p>a</p>"},
		"/b.md": {Title: "Pane B", Path: "/b.md", HTML: "<p>b</p>"},
	}}
	// Two-pane trail; focus defaults to the last pane (B). Open reader on A.
	body := get(readingApp(t, svc), "/t/w.io/d/a.md/~/w.io/d/b.md?reader=0").Body.String()

	// The canvas behind is unchanged: B stays the focused (wide) pane, A stays
	// the body parent — A does NOT become focused and B does NOT collapse.
	if !strings.Contains(body, `class="pane body"`) || !strings.Contains(body, `class="pane focused"`) {
		t.Error("opening reader on pane A collapsed the canvas behind it")
	}
	if !strings.Contains(body, `class="reader-backdrop"`) {
		t.Error("overlay missing")
	}
	// Focused-live is preserved: only B (focus) reads live; A (reader) comes
	// from cache — the overlay adds no second world read.
	want := []string{"ReadCached /a.md", "Read /b.md"}
	if strings.Join(svc.calls, ",") != strings.Join(want, ",") {
		t.Errorf("calls = %v, want %v (reader pane stays cached; only focus reads live)", svc.calls, want)
	}
	// Close keeps the original focus (B = last ⇒ bare trail).
	if !strings.Contains(body, `<a class="reader-close" href="/t/w.io/d/a.md/~/w.io/d/b.md"`) {
		t.Error("close URL must preserve focus, not reset it")
	}
}

func TestTrailNoReaderNoOverlay(t *testing.T) {
	svc := &fakeReading{docs: map[string]domain.Document{
		"/a.md": {Title: "A", Path: "/a.md", HTML: "<p>a</p>"},
	}}
	body := get(readingApp(t, svc), "/t/w.io/d/a.md").Body.String()
	// (assert the rendered overlay element, not the always-present CSS rule)
	if strings.Contains(body, `class="reader-backdrop"`) {
		t.Error("no ?reader ⇒ no overlay (no-regression)")
	}
	// The "reader" affordance is still offered, to open it.
	if !strings.Contains(body, `href="/t/w.io/d/a.md?reader=0"`) {
		t.Error("reader affordance link missing")
	}
}

func TestTrailReaderOutOfRangeIgnored(t *testing.T) {
	svc := &fakeReading{docs: map[string]domain.Document{
		"/a.md": {Title: "A", Path: "/a.md", HTML: "<p>a</p>"},
	}}
	body := get(readingApp(t, svc), "/t/w.io/d/a.md?reader=9").Body.String()
	if strings.Contains(body, `class="reader-backdrop"`) {
		t.Error("out-of-range ?reader must be ignored, not overlaid")
	}
}

func TestTrailReaderPersistsOnNavigate(t *testing.T) {
	svc := &fakeReading{docs: map[string]domain.Document{
		"/a.md": {Title: "A", Path: "/a.md", HTML: `<p><a href="/b.md">to b</a></p>`},
	}}
	body := get(readingApp(t, svc), "/t/w.io/d/a.md?reader=0").Body.String()
	// Inside the overlay, a link continues the trail AND stays in reader on
	// the newly focused pane (persist-on-navigate, the feature's point).
	if !strings.Contains(body, `href="/t/w.io/d/a.md/~/w.io/d/b.md?reader=1"`) {
		t.Errorf("reader-persisting link missing: %s", body)
	}
	// The canvas copy of the same pane keeps a plain (overlay-free) link — the
	// trailing quote disambiguates it from the ?reader= variant above.
	if !strings.Contains(body, `href="/t/w.io/d/a.md/~/w.io/d/b.md"`) {
		t.Error("canvas link should not carry the overlay")
	}
}

func TestTrailReaderMarginIsNotADeadEnd(t *testing.T) {
	svc := &fakeReading{docs: map[string]domain.Document{
		"/a.md": {Title: "A", Path: "/a.md", HTML: "<p>a</p>"},
	}}
	body := get(authedApp(t, svc), "/t/w.io/d/a.md?reader=0").Body.String()
	// Reading mode is not a dead-end: the auth-gated write affordances still
	// render in the reader margin so you can branch and act.
	if !strings.Contains(body, "/w/w.io/edit/a.md") || !strings.Contains(body, "/w/w.io/append/a.md") {
		t.Error("auth-gated affordances should still render in the reader margin")
	}
	// The overlay offers no redundant "reader" link to itself: the two that
	// remain are the canvas pane's head + margin affordances.
	if got := strings.Count(body, `href="/t/w.io/d/a.md?reader=0"`); got != 2 {
		t.Errorf("reader affordance count = %d, want 2 (canvas only; overlay offers none)", got)
	}
}

func TestTrailUnfocusedErrorBecomesTombstone(t *testing.T) {
	svc := &fakeReading{
		doc:  domain.Document{Title: "OK", Path: "/b.md", HTML: "<p>b</p>"},
		errs: map[string]error{"/gone.md": domain.ErrNotFound},
	}
	rec := get(readingApp(t, svc), "/t/w.io/d/gone.md/~/w.io/d/b.md")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 — a stale waypoint must not kill the trail", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `class="pane spine gone"`) {
		t.Errorf("tombstone spine missing")
	}
}

// The dead ends a focused read can hit. Each means something different to the
// reader, so each gets its own status and wording, and none may borrow
// another's: "not found" on a retired document sends someone hunting for a
// broken link that was never broken.
func TestTrailFocusedReadErrors(t *testing.T) {
	cases := []struct {
		name    string
		err     error
		status  int
		heading string
		want    string // wording the page must carry
		reject  string // wording that would mean the wrong dead end
	}{
		{
			name: "archived", err: domain.ErrArchived, status: http.StatusGone,
			heading: "Archived", want: "retired", reject: "no document at",
		},
		{
			name: "missing", err: domain.ErrNotFound, status: http.StatusNotFound,
			heading: "Not found", want: "no document at", reject: "retired",
		},
		{
			name: "unreadable world", err: errors.New("dial failed"), status: http.StatusBadGateway,
			heading: "Unreachable", want: "could not reach", reject: "retired",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc := &fakeReading{errs: map[string]error{"/x.md": tc.err}}
			rec := get(readingApp(t, svc), "/t/w.io/d/x.md")
			if rec.Code != tc.status {
				t.Errorf("status = %d, want %d", rec.Code, tc.status)
			}
			// The room answers in HTML, never the JSON Echo's default error
			// handler would emit (ADR 0003).
			if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
				t.Errorf("content-type = %q, want text/html", ct)
			}
			body := rec.Body.String()
			if !strings.Contains(body, "<h1>"+tc.heading+"</h1>") {
				t.Errorf("heading %q missing: %s", tc.heading, body)
			}
			if !strings.Contains(body, tc.want) {
				t.Errorf("body should say %q: %s", tc.want, body)
			}
			if strings.Contains(body, tc.reject) {
				t.Errorf("body must not read as another dead end (%q): %s", tc.reject, body)
			}
		})
	}
}

// An archived waypoint behind the focus still tombstones rather than killing
// the trail: it travels the same path as any unreadable pane.
func TestTrailArchivedWaypointTombstones(t *testing.T) {
	svc := &fakeReading{
		docs: map[string]domain.Document{"/x.md": {Title: "X", Path: "/x.md", HTML: "<p>x</p>"}},
		errs: map[string]error{"/old.md": domain.ErrArchived},
	}
	rec := get(readingApp(t, svc), "/t/w.io/d/old.md/~/w.io/d/x.md")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 — an archived waypoint must not kill the trail", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `class="pane spine gone"`) {
		t.Errorf("tombstone spine missing")
	}
}

func TestTrailMalformedIs400(t *testing.T) {
	svc := &fakeReading{}
	if rec := get(readingApp(t, svc), "/t/w.io/versions/x.md"); rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", rec.Code)
	}
}

func TestTrailPaneKindsRouteToVerbs(t *testing.T) {
	svc := &fakeReading{doc: domain.Document{Title: "x", HTML: "<p>x</p>"}}
	get(readingApp(t, svc), "/t/w.io/d/plans//~/w.io/tags/adr/~/w.io/d/x.md?focus=1")
	// The /plans/ listing is the body pane beside the focus: rendered, so it is
	// enriched from the cached name index (ADR 0009).
	want := []string{"BrowseCached /plans/", "NameIndexCached", "Tag adr", "ReadCached /x.md"}
	if strings.Join(svc.calls, ",") != strings.Join(want, ",") {
		t.Errorf("calls = %v, want %v", svc.calls, want)
	}
}

func TestTrailReadsEscapedSeparatorSegment(t *testing.T) {
	// The escaped segment reaches the handler raw and reads as the real path.
	svc := &fakeReading{doc: domain.Document{Title: "x", HTML: "<p>x</p>"}}
	rec := get(readingApp(t, svc), "/t/w.io/d/a/%7E%7E/b.md")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if !slices.ContainsFunc(svc.calls, func(c string) bool { return strings.HasSuffix(c, " /a/~~/b.md") }) {
		t.Errorf("calls = %v, want a read of /a/~~/b.md", svc.calls)
	}
}

func TestTrailPaneScrollFlag(t *testing.T) {
	svc := &fakeReading{docs: map[string]domain.Document{
		"/a.md": {Title: "A", Path: "/a.md", HTML: "<p>a</p>"},
	}}

	// Default room: no experiment class.
	rec := get(readingApp(t, svc), "/t/w.io/d/a.md")
	// The inline stylesheet always mentions the selector; the body class
	// attribute is the flag's actual surface.
	if strings.Contains(rec.Body.String(), `class="canvas-page pane-scroll"`) {
		t.Errorf("pane-scroll body class should be absent by default")
	}

	// Opted in (WithPaneScroll): the canvas body carries the class; the
	// stylesheet does everything else.
	rec = get(paneScrollApp(t, svc), "/t/w.io/d/a.md")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `class="canvas-page pane-scroll"`) {
		t.Errorf("canvas body missing pane-scroll class")
	}
}

func TestTrailMetadataLens(t *testing.T) {
	svc := &fakeReading{docs: map[string]domain.Document{
		"/a.md": {Title: "A", Path: "/a.md", HTML: "<p>a</p>", Status: "accepted",
			Version: "7", Agent: "claude-code",
			Meta: []domain.Property{{Key: "etag", Value: "abc123"}}},
	}}

	// No Details link when the record is already in the margin.
	body := get(readingApp(t, svc), "/t/w.io/d/a.md").Body.String()
	if strings.Contains(body, ">Details</a>") {
		t.Errorf("meta affordance should be absent outside the pane-scroll room")
	}

	app := paneScrollApp(t, svc)

	// Pane-scroll room: the head offers "Details" with the ?meta= lens URL and
	// carries the status chip — the marginless room's at-rest trust signal.
	body = get(app, "/t/w.io/d/a.md").Body.String()
	if !strings.Contains(body, `href="/t/w.io/d/a.md?meta=0">Details</a>`) {
		t.Errorf("meta affordance missing in the pane-scroll room: %s", body)
	}
	if !strings.Contains(body, `<span class="status status-accepted">accepted</span>`) {
		t.Errorf("head status chip missing in the pane-scroll room: %s", body)
	}
	if strings.Contains(body, "meta-backdrop") {
		t.Errorf("metadata overlay should be closed until summoned")
	}

	// The dialog leads with the readable record. Technical fields remain
	// available on demand, and closing it returns to the bare trail.
	body = get(app, "/t/w.io/d/a.md?meta=0").Body.String()
	for _, want := range []string{
		"meta-backdrop",
		`<details class="meta-fold">`,
		`Technical metadata</summary>`,
		`hx-sse:connect="/w/w.io/contributors/a.md`,
		"abc123",                // the out-of-band record reaches the card
		"claude-code",           // provenance too
		`href="/t/w.io/d/a.md"`, // close = bare trail
	} {
		if !strings.Contains(body, want) {
			t.Errorf("metadata overlay missing %q", want)
		}
	}

	// Junk/non-doc indexes degrade to the plain canvas, never a 400.
	for _, mp := range []string{"9", "-1", "junk"} {
		rec := get(app, "/t/w.io/d/a.md?meta="+mp)
		if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "meta-backdrop") {
			t.Errorf("meta=%q should degrade to the canvas (status %d)", mp, rec.Code)
		}
	}
}

// paneScrollApp is readingApp with the pane-scroll experiment on.
func paneScrollApp(t *testing.T, svc *fakeReading) *echo.Echo {
	t.Helper()
	app := echo.New()
	view, err := NewView()
	if err != nil {
		t.Fatalf("NewView: %v", err)
	}
	app.Renderer = view
	RoomRoutes(app, NewRoom(svc, "soul.demarkus.io", "/index.md").WithPaneScroll())
	return app
}

// Every rendered listing pane is enriched: the focused one from a live name
// index read, the one beside it from the cached index (ADR 0009).
func TestTrailListingPanesReadNameIndexByFocus(t *testing.T) {
	svc := &fakeReading{doc: domain.Document{Title: "Index", HTML: "<ul></ul>"}}
	get(readingApp(t, svc), "/t/w.io/d/plans//~/w.io/d/plans/sub/")
	var index []string
	for _, c := range svc.calls {
		if strings.HasPrefix(c, "NameIndex") {
			index = append(index, c)
		}
	}
	if strings.Join(index, ",") != "NameIndexCached,NameIndex" {
		t.Errorf("name index reads = %v, want the body pane cached then the focus live", index)
	}
}

func TestTrailListingSpinesMatchTheTrail(t *testing.T) {
	svc := &fakeReading{docs: map[string]domain.Document{
		"/":          {Path: "/", Title: "Index of /"},
		"/policies/": {Path: "/policies/", Title: "Index of /policies/"},
		"/a.md":      {Path: "/a.md", Title: "A"},
		"/b.md":      {Path: "/b.md", Title: "B"},
	}}
	const path = "/t/music/d/~~/music/d/policies/~~/music/d/a.md/~/music/d/b.md"
	body := get(readingApp(t, svc), path).Body.String()
	for _, tc := range []struct{ title, href string }{
		{"music", path + "?focus=0"},
		{"policies", path + "?focus=1"},
	} {
		t.Run(tc.title, func(t *testing.T) {
			for _, class := range []string{"spine-title", "dock-title"} {
				want := `class="` + class + `">` + tc.title + `</span>`
				found := false
				for _, link := range strings.Split(body, "<a ")[1:] {
					anchor, _, _ := strings.Cut(link, "</a>")
					if strings.Contains(anchor, `href="`+tc.href+`"`) && strings.Contains(anchor, want) {
						found = true
						break
					}
				}
				if !found {
					t.Errorf("missing %s %q on link to %s", class, tc.title, tc.href)
				}
			}
		})
	}
}
