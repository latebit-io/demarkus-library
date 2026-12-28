package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/labstack/echo/v5"
	"github.com/latebit-io/demarkus-library/internal/core/domain"
)

// fakeReading scripts the inbound port for handler tests. called is the
// last method invoked; calls is every invocation in order with its path or
// tag ("Read /x.md"). docs maps a path/tag to its scripted document
// (fallback: doc); errs maps a path/tag to a scripted error.
type fakeReading struct {
	doc           domain.Document
	docs          map[string]domain.Document
	errs          map[string]error
	raw           domain.RawDocument
	contributions domain.Contributions
	raws          map[string]domain.RawDocument // per-path raw sources; nil ⇒ raw/err for every path
	rawsWorld     string                        // when set, raws belong to this world only; others are empty
	trackRaw      bool                          // record Raw calls in calls (branding cache tests)
	gotBodies     map[string]string             // every published body by path
	publishErrFor map[string]error              // publish failure for one path (partial-save tests)
	err           error
	floor         domain.Floor
	floorErr      error

	worldMap    domain.WorldMap
	worldMapErr error

	draft        domain.EditDraft
	editErr      error
	publishErr   error
	publishCand  *domain.MergeCandidate // when set, Publish returns this merge candidate
	mergeFields  domain.MetaFields
	mergeErr     error
	gotBody      string
	gotMeta      domain.PublishMeta
	gotVersion   int
	nameIndex    []domain.IndexEntry
	nameIndexErr error
	indexWorld   string // the last cached name index read's world, "" for every world

	backlink map[string][]domain.Ref // keyed by path; the graph store's reverse edges
	neighbor map[string]domain.Neighborhood
	recorded map[string][]domain.Ref // path → links RecordLinks captured
	called   string
	calls    []string
	gotTag   string
}

func (f *fakeReading) record(method, key string) (domain.Document, error) {
	f.called = method
	f.calls = append(f.calls, method+" "+key)
	if err, ok := f.errs[key]; ok {
		return domain.Document{}, err
	}
	if doc, ok := f.docs[key]; ok {
		return doc, nil
	}
	return f.doc, f.err
}

func (f *fakeReading) Read(_ context.Context, _, path string) (domain.Document, error) {
	return f.record("Read", path)
}

func (f *fakeReading) Browse(_ context.Context, _, path string) (domain.Document, error) {
	return f.record("Browse", path)
}

func (f *fakeReading) History(_ context.Context, _, path string) (domain.Document, error) {
	return f.record("History", path)
}

func (f *fakeReading) Contributors(_ context.Context, ref domain.Ref, through int, progress func(int, int)) (domain.Contributions, error) {
	_, err := f.record("Contributors", ref.Path)
	progress(0, through)
	return f.contributions, err
}

func (f *fakeReading) Search(_ context.Context, _, _, q string) (domain.Document, error) {
	return f.record("Search", q)
}

func (f *fakeReading) Tag(_ context.Context, _, tag string) (domain.Document, error) {
	f.gotTag = tag
	return f.record("Tag", tag)
}

func (f *fakeReading) Raw(_ context.Context, world, path string) (domain.RawDocument, error) {
	f.called = "Raw"
	if f.trackRaw {
		f.calls = append(f.calls, "Raw "+path)
	}
	if f.raws != nil {
		if f.rawsWorld != "" && world != f.rawsWorld {
			return domain.RawDocument{}, domain.ErrNotFound
		}
		// Per-path sources (the in-world branding documents); a path not
		// present is a missing document.
		r, ok := f.raws[path]
		if !ok {
			return domain.RawDocument{}, domain.ErrNotFound
		}
		return r, nil
	}
	return f.raw, f.err
}

func (f *fakeReading) NameIndex(_ context.Context, _ string) ([]domain.IndexEntry, error) {
	f.called = "NameIndex"
	f.calls = append(f.calls, "NameIndex")
	return f.nameIndex, f.nameIndexErr
}

func (f *fakeReading) NameIndexCached(_ context.Context, world string) ([]domain.IndexEntry, error) {
	f.calls = append(f.calls, "NameIndexCached")
	f.indexWorld = world
	return f.nameIndex, f.nameIndexErr
}

func (f *fakeReading) ReadCached(_ context.Context, _, path string) (domain.Document, error) {
	return f.record("ReadCached", path)
}

func (f *fakeReading) BrowseCached(_ context.Context, _, path string) (domain.Document, error) {
	return f.record("BrowseCached", path)
}

func (f *fakeReading) TagCached(_ context.Context, _, tag string) (domain.Document, error) {
	f.gotTag = tag
	return f.record("TagCached", tag)
}

// Open/OpenCached mirror the service: dispatch to Read/Browse by path shape, so
// tests that assert the recorded Read/Browse calls still hold after the handler
// addresses resources through Open.
func (f *fakeReading) Open(ctx context.Context, world, path string) (domain.Document, error) {
	if domain.IsListingPath(path) {
		return f.Browse(ctx, world, path)
	}
	return f.Read(ctx, world, path)
}

func (f *fakeReading) OpenCached(ctx context.Context, world, path string) (domain.Document, error) {
	if domain.IsListingPath(path) {
		return f.BrowseCached(ctx, world, path)
	}
	return f.ReadCached(ctx, world, path)
}

// RecordLinks is a write, not a read: it stays out of calls/called so the
// focused-live read-budget assertions keep measuring only world reads.
func (f *fakeReading) RecordLinks(_, path string, targets []domain.Ref) {
	if f.recorded == nil {
		f.recorded = map[string][]domain.Ref{}
	}
	f.recorded[path] = targets
}

func (f *fakeReading) Backlinks(_ context.Context, _, path string) []domain.Ref {
	return f.backlink[path]
}

func (f *fakeReading) Neighborhood(_ context.Context, _, path string) domain.Neighborhood {
	return f.neighbor[path]
}

func (f *fakeReading) Floor(context.Context) (domain.Floor, error) {
	f.called = "Floor"
	f.calls = append(f.calls, "Floor")
	return f.floor, f.floorErr
}

func (f *fakeReading) FloorCached(context.Context) (domain.Floor, error) {
	f.called = "FloorCached"
	f.calls = append(f.calls, "FloorCached")
	return f.floor, f.floorErr
}

func (f *fakeReading) WorldMap(_ context.Context, _ string) (domain.WorldMap, error) {
	f.called = "WorldMap"
	f.calls = append(f.calls, "WorldMap")
	return f.worldMap, f.worldMapErr
}

func (f *fakeReading) WorldMapCached(_ context.Context, _ string) (domain.WorldMap, error) {
	f.called = "WorldMapCached"
	f.calls = append(f.calls, "WorldMapCached")
	return f.worldMap, f.worldMapErr
}

func (f *fakeReading) WorldNames(context.Context) ([]string, error) { return nil, nil }

func (f *fakeReading) EditDraft(_ context.Context, _, path string) (domain.EditDraft, error) {
	f.called = "EditDraft"
	f.calls = append(f.calls, "EditDraft "+path)
	if f.editErr != nil {
		return domain.EditDraft{}, f.editErr
	}
	return f.draft, nil
}

func (f *fakeReading) Preview(markdown string) (domain.Rendered, error) {
	f.called = "Preview"
	f.gotBody = markdown
	// Mimic the real renderer's contract: a leading H1 is lifted out of the
	// body into Title (the preview handler is responsible for restoring it).
	var title string
	if rest, ok := strings.CutPrefix(markdown, "# "); ok {
		title, markdown, _ = strings.Cut(rest, "\n")
		markdown = strings.TrimLeft(markdown, "\n")
	}
	return domain.Rendered{Title: title, HTML: "<p>" + markdown + "</p>"}, nil
}

func (f *fakeReading) MergeFields(context.Context, domain.PublishRequest, int) (domain.MetaFields, error) {
	return f.mergeFields, f.mergeErr
}

func (f *fakeReading) Publish(_ context.Context, req domain.PublishRequest) (domain.Document, *domain.MergeCandidate, error) {
	path, body := req.Path, req.Body
	f.called = "Publish"
	f.calls = append(f.calls, "Publish "+path)
	f.gotBody = body
	f.gotMeta = req.Meta
	f.gotVersion = req.ExpectedVersion
	if e := f.publishErrFor[path]; e != nil {
		return domain.Document{}, nil, e
	}
	if f.gotBodies == nil {
		f.gotBodies = map[string]string{}
	}
	f.gotBodies[path] = body
	if f.raws != nil {
		// A published document becomes readable, like a real world — so a
		// handler that re-reads after a write sees what it just stored.
		f.raws[path] = domain.RawDocument{Body: body}
	}
	if f.publishErr != nil {
		return domain.Document{}, nil, f.publishErr
	}
	if f.publishCand != nil {
		return domain.Document{}, f.publishCand, nil
	}
	return f.doc, nil, nil
}

func (f *fakeReading) Append(_ context.Context, _, path, body string) (domain.Document, error) {
	f.called = "Append"
	f.calls = append(f.calls, "Append "+path)
	f.gotBody = body
	if f.publishErr != nil {
		return domain.Document{}, f.publishErr
	}
	return f.doc, nil
}

func readingApp(t *testing.T, svc *fakeReading) *echo.Echo {
	t.Helper()
	return roomApp(t, NewRoom(svc, "soul.demarkus.io", "/index.md"))
}

func roomApp(t *testing.T, room Room, mw ...echo.MiddlewareFunc) *echo.Echo {
	t.Helper()
	app := viewApp(t)
	app.HTTPErrorHandler = HTMLErrorHandler
	RoomRoutes(app, room, mw...)
	return app
}

// viewApp is an Echo app rendering with the room's templates.
func viewApp(t *testing.T) *echo.Echo {
	t.Helper()
	app := echo.New()
	view, err := NewView()
	if err != nil {
		t.Fatalf("NewView: %v", err)
	}
	app.Renderer = view
	return app
}

func get(app *echo.Echo, target string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, http.NoBody))
	return rec
}

// getFrom is get as htmx sends it from a page: HX-Current-URL carries the
// reader's trail, which overlay fragments extend.
func getFrom(app *echo.Echo, target, current string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, target, http.NoBody)
	req.Header.Set("HX-Current-URL", current)
	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, req)
	return rec
}

func TestReadingRoutesAreNoStore(t *testing.T) {
	// Authed, per-session pages must not be held by any shared cache (a
	// corporate proxy served the work PC a frozen floor that incognito could
	// not bypass). Static assets are registered separately and stay cacheable.
	svc := &fakeReading{doc: domain.Document{Title: "X", Path: "/x.md", HTML: "<p>x</p>"}}
	for _, path := range []string{"/t/w.io/d/x.md", "/w/w.io/d/x.md"} {
		rec := get(readingApp(t, svc), path)
		if cc := rec.Header().Get("Cache-Control"); cc != "private, no-store" {
			t.Errorf("%s: Cache-Control = %q, want \"private, no-store\"", path, cc)
		}
	}
}

func TestPaletteHtmxRendersHTMLFragmentWithTrailLinks(t *testing.T) {
	svc := &fakeReading{nameIndex: []domain.IndexEntry{
		{Title: "Mission", Path: "/nib/mission.md", World: "world-a", Status: "accepted"},
	}}
	req := httptest.NewRequest(http.MethodGet, "/palette?q=mission", http.NoBody)
	req.Header.Set("HX-Request", "true")
	req.Header.Set("HX-Current-URL", "http://x/t/world-a/d/nib/index.md")
	rec := httptest.NewRecorder()
	readingApp(t, svc).ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	// SSR/htmx contract (ADR 0003): HTML, never JSON.
	if ct := rec.Header().Get("Content-Type"); strings.Contains(ct, "application/json") {
		t.Errorf("Content-Type = %q, must not be JSON", ct)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "Mission") || !strings.Contains(body, "accepted") {
		t.Errorf("fragment missing title/status: %s", body)
	}
	// The row link extends the current trail (push) — computed server-side.
	if !strings.Contains(body, `href="/t/world-a/d/nib/index.md/~/world-a/d/nib/mission.md"`) {
		t.Errorf("fragment missing trail-extending link: %s", body)
	}
	// The cached index, scoped to the reader's world: a keystroke costs no
	// catalog read.
	if !slices.Contains(svc.calls, "NameIndexCached") || svc.indexWorld != "world-a" {
		t.Errorf("calls = %v (%q), want the cached index of world-a", svc.calls, svc.indexWorld)
	}
}

func TestPaletteRendersPartialLookupWarning(t *testing.T) {
	svc := &fakeReading{
		nameIndex:    []domain.IndexEntry{{Title: "Mission", Path: "/mission.md", World: "root"}},
		nameIndexErr: &domain.PartialLookupError{Failed: 1, Worlds: 3},
	}
	req := httptest.NewRequest(http.MethodGet, "/palette?q=mission&scope=universe", http.NoBody)
	req.Header.Set("HX-Request", "true")
	rec := httptest.NewRecorder()
	readingApp(t, svc).ServeHTTP(rec, req)

	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "lookup incomplete: 1 of 3 worlds failed") ||
		!strings.Contains(rec.Body.String(), "Mission") {
		t.Errorf("partial palette = (%d, %q)", rec.Code, rec.Body.String())
	}
}

func TestSearchWithoutQueryRendersIndexWithMetadata(t *testing.T) {
	svc := &fakeReading{doc: domain.Document{
		Path: "/index.md", Title: "Team index", HTML: "<p>Welcome</p>",
		Status: "accepted", Version: "7", Modified: "2026-12-01",
	}}
	rec := get(readingApp(t, svc), "/w/soul.demarkus.io/search")
	if rec.Code != http.StatusOK {
		t.Fatalf("empty search returned %d, want the index", rec.Code)
	}
	for _, want := range []string{"Team index", "<p>Welcome</p>", `<details class="meta-fold">`,
		`href="/w/soul.demarkus.io/versions/index.md">7</a>`} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("standalone index missing %q", want)
		}
	}
}

func TestPaletteNonHtmxDegradesToSearch(t *testing.T) {
	// No JS / direct hit: the palette is an enhancement, so it redirects to the
	// durable server-rendered /search surface.
	rec := get(readingApp(t, &fakeReading{}), "/palette?q=mission")
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "/search?q=mission" {
		t.Errorf("Location = %q, want /search?q=mission", loc)
	}
}

func TestPaletteEmptyQueryShowsRecentTrail(t *testing.T) {
	// Empty query → recent: the trail in reverse, active pane excluded, no catalog read.
	svc := &fakeReading{}
	req := httptest.NewRequest(http.MethodGet, "/palette", http.NoBody)
	req.Header.Set("HX-Request", "true")
	req.Header.Set("HX-Current-URL", "http://x/t/world-a/d/nib/index.md/~/world-a/d/nib/mission.md")
	rec := httptest.NewRecorder()
	readingApp(t, svc).ServeHTTP(rec, req)

	body := rec.Body.String()
	if !strings.Contains(body, "index") { // the non-focused pane shows as recent
		t.Errorf("recent view missing prior pane: %s", body)
	}
	if !strings.Contains(body, `href="/t/world-a/d/nib/index.md/~/world-a/d/nib/mission.md?focus=0"`) {
		t.Errorf("recent row should rewind via focus: %s", body)
	}
	if len(svc.calls) != 0 {
		t.Errorf("empty query must not read the catalog: %v", svc.calls)
	}
}

func TestDocRendersMargin(t *testing.T) {
	svc := &fakeReading{doc: domain.Document{
		Title:      "ADR 7",
		Source:     "soul.demarkus.io:6309",
		Path:       "/adr/0007.md",
		HTML:       "<p>body</p>",
		Status:     "accepted",
		Tags:       []string{"adr", "decision"},
		Properties: []domain.Property{{Key: "author", Value: "fritz"}},
		Modified:   "2026-06-12T10:00:00Z",
		Version:    "7",
		Agent:      "claude-code",
	},
		// The graph affordance is gated on real references, so the margin needs
		// a neighborhood to offer one.
		neighbor: map[string]domain.Neighborhood{
			"/adr/0007.md": {Center: domain.Ref{World: "soul.demarkus.io", Path: "/adr/0007.md"},
				Out: []domain.Ref{{World: "soul.demarkus.io", Path: "/adr/0002.md"}}},
		},
	}
	body := get(readingApp(t, svc), "/t/soul.demarkus.io/d/adr/0007.md").Body.String()

	for _, want := range []string{
		`class="status status-accepted"`,
		`href="/w/soul.demarkus.io/tags/adr"`,
		`href="/w/soul.demarkus.io/tags/decision"`,
		`<dt>author</dt><dd>fritz</dd>`,
		"2026-06-12T10:00:00Z",
		"claude-code",
		"mark://soul.demarkus.io/adr/0007.md",
		// The copy icon (#94) sits in the pane head and ships hidden; islands.js
		// wakes it, so JS off leaves the address plain text. The article names
		// its address so heading clones can compose mark://…#anchor.
		`<article class="doc-body" data-mark="mark://soul.demarkus.io/adr/0007.md">`,
		// The pane head carries the button, so the escape row stays plain.
		"<code>mark://soul.demarkus.io/adr/0007.md</code>\n",
		`<code>soul.demarkus.io/adr/0007.md</code></a><button type="button" class="copy-mark" data-copy="mark://soul.demarkus.io/adr/0007.md" title="Copy mark:// address (c)" aria-label="Copy mark:// address" hidden>`,
		`href="/w/soul.demarkus.io/raw/adr/0007.md"`,
		`href="/w/soul.demarkus.io/versions/adr/0007.md"`,
		// hx-boost off so islands.js intercepts to the overlay instead of htmx
		// boosting the permalink into a pane (the fix this asserts).
		`href="/w/soul.demarkus.io/g/adr/0007.md" class="graph-open" hx-boost="false"`,
		`href="/w/soul.demarkus.io/u" class="map-open" hx-boost="false"`,
		// The hotkeys are named on the affordance, and the graph carries its
		// reference count — the "is there anything here" signal.
		`graph <kbd>g</kbd> <span class="degree">1</span>`,
		`map <kbd>m</kbd>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("doc page missing %q", want)
		}
	}
	// ADR 0006 supersedes ADR 0005 d5: the command palette IS the global search
	// now — an SSR htmx active-search overlay rendered into every shell.
	if !strings.Contains(body, `id="palette"`) || !strings.Contains(body, `hx-get="/palette"`) {
		t.Errorf("command palette overlay must be present (ADR 0006)")
	}
}

func TestDocMarginRendersOKFGroupAndMetadata(t *testing.T) {
	svc := &fakeReading{doc: domain.Document{
		Path:     "/x.md",
		Status:   "accepted",
		Type:     "Reference",
		Tags:     []string{"adr"},
		Modified: "2026-06-12T10:00:00Z",
		Version:  "7",
		Agent:    "claude-code",
		User:     "ada@example.com",
		Meta: []domain.Property{
			{Key: "content-hash", Value: "sha256-deadbeef"},
			{Key: "importance", Value: "0.8"},
		},
	}}
	body := get(readingApp(t, svc), "/t/soul.demarkus.io/d/x.md").Body.String()

	// OKF group carries the Open Knowledge Format fields: type, tags, timestamp.
	for _, want := range []string{
		`class="okf"`,
		`<dt>type</dt><dd>Reference</dd>`,
		`<dt>timestamp</dt><dd>2026-06-12T10:00:00Z</dd>`,
		`href="/w/soul.demarkus.io/tags/adr"`,
		// the complete metadata block surfaces every other catalog key, sorted.
		`class="meta-extra"`,
		`<dt>content-hash</dt><dd>sha256-deadbeef</dd>`,
		`<dt>importance</dt><dd>0.8</dd>`,
		// demarkus provenance stays outside the OKF group.
		`<dt>user</dt><dd>ada@example.com</dd>`,
		`<dt>agent</dt><dd>claude-code</dd>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("doc margin missing %q", want)
		}
	}
	// The OKF caption must precede the metadata caption (group order).
	if okf, meta := strings.Index(body, `class="okf"`), strings.Index(body, `class="meta-extra"`); okf < 0 || meta < 0 || okf > meta {
		t.Errorf("OKF group must render before the metadata block (okf=%d meta=%d)", okf, meta)
	}
}

func TestDocMarginOmitsStatusAxisTag(t *testing.T) {
	svc := &fakeReading{doc: domain.Document{
		Path: "/x.md", Status: "accepted", Tags: []string{"status:accepted", "adr"},
	}}
	body := get(readingApp(t, svc), "/t/soul.demarkus.io/d/x.md").Body.String()
	if strings.Contains(body, "tags/status") {
		t.Errorf("status: axis tag must not appear in the tag list (the badge carries it)")
	}
	if !strings.Contains(body, "/tags/adr") {
		t.Errorf("ordinary tag missing from tag list")
	}
}

func TestBrowseRendersWithoutMargin(t *testing.T) {
	svc := &fakeReading{doc: domain.Document{Title: "Index of /plans/", Path: "/plans/", HTML: "<ul></ul>"}}
	body := get(readingApp(t, svc), "/t/soul.demarkus.io/d/plans/").Body.String()
	// Listing routes through Browse (then NameIndex enriches the rich index).
	if len(svc.calls) == 0 || !strings.HasPrefix(svc.calls[0], "Browse") {
		t.Fatalf("routed to %v, want Browse first", svc.calls)
	}
	if strings.Contains(body, `class="doc-meta"`) {
		t.Errorf("listing must not render the margin metadata block")
	}
	if !strings.Contains(body, `<div class="listing"><ul></ul></div>`) {
		t.Errorf("listing should carry the .listing wrapper the stylesheet keys on")
	}
}

func TestTagPageRoutesToTag(t *testing.T) {
	svc := &fakeReading{doc: domain.Document{Title: "Tagged: adr", HTML: "<table></table>"}}
	rec := get(readingApp(t, svc), "/t/soul.demarkus.io/tags/adr")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if svc.called != "Tag" || svc.gotTag != "adr" {
		t.Errorf("called %s(%q), want Tag(adr)", svc.called, svc.gotTag)
	}
}

func TestTagPageUnescapesTag(t *testing.T) {
	svc := &fakeReading{doc: domain.Document{}}
	get(readingApp(t, svc), "/t/soul.demarkus.io/tags/category%3Areference")
	if svc.gotTag != "category:reference" {
		t.Errorf("tag = %q, want category:reference", svc.gotTag)
	}
}

func TestRawSourceServesPlainText(t *testing.T) {
	src := "---\nstatus: draft\n---\n# Raw\n<script>x</script>"
	svc := &fakeReading{raw: domain.RawDocument{Body: src}}
	rec := get(readingApp(t, svc), "/w/soul.demarkus.io/raw/x.md")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
		t.Errorf("content-type = %q, want text/plain (never HTML — the body is untrusted)", ct)
	}
	if rec.Body.String() != src {
		t.Errorf("raw body altered: %q", rec.Body.String())
	}
}

func TestRawSourceMapsErrors(t *testing.T) {
	svc := &fakeReading{err: domain.ErrNotFound}
	if rec := get(readingApp(t, svc), "/w/soul.demarkus.io/raw/x.md"); rec.Code != http.StatusNotFound {
		t.Errorf("status = %d, want 404", rec.Code)
	}
	svc = &fakeReading{err: domain.ErrUnauthorized}
	if rec := get(readingApp(t, svc), "/w/soul.demarkus.io/raw/x.md"); rec.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401", rec.Code)
	}
}

func TestPageHasNoSearchBox(t *testing.T) {
	svc := &fakeReading{doc: domain.Document{Title: "Home", Path: "/index.md"}}
	body := get(readingApp(t, svc), "/").Body.String()
	if strings.Contains(body, "input") {
		t.Errorf("no input elements expected on the page chrome: search box was removed")
	}
}

// A pinned edition renders in full but must never enter the observed-links
// map: its links are the document's links at an earlier moment, so recording
// them listed every edition a reader opened as its own "referenced by" entry.
func TestVersionViewRendersButRecordsNoLinks(t *testing.T) {
	doc := domain.Document{
		Title:   "The Reading Room",
		Source:  "soul.demarkus.io:6309",
		Path:    "/demarkus-library/plans/reading-room.md/v17",
		HTML:    `<p>see <a href="/demarkus-library/adr/0005-reading-room-spatial-trail.md">ADR 5</a></p>`,
		Status:  "draft",
		Version: "17",
	}
	svc := &fakeReading{doc: doc}
	body := get(readingApp(t, svc), "/t/soul.demarkus.io/d/demarkus-library/plans/reading-room.md/v17").Body.String()

	if !strings.Contains(body, "The Reading Room") {
		t.Error("an edition must still render its document")
	}
	if len(svc.recorded) != 0 {
		t.Errorf("edition recorded observed links: %v", svc.recorded)
	}
}

// The document itself is still an edge source; the fix must not silence it.
func TestDocViewStillRecordsLinks(t *testing.T) {
	doc := domain.Document{
		Title:  "The Reading Room",
		Source: "soul.demarkus.io:6309",
		Path:   "/demarkus-library/plans/reading-room.md",
		HTML:   `<p>see <a href="/demarkus-library/adr/0005-reading-room-spatial-trail.md">ADR 5</a></p>`,
	}
	svc := &fakeReading{doc: doc}
	get(readingApp(t, svc), "/t/soul.demarkus.io/d/demarkus-library/plans/reading-room.md")

	if _, ok := svc.recorded["/demarkus-library/plans/reading-room.md"]; !ok {
		t.Errorf("document must still record its outbound links: %v", svc.recorded)
	}
}

// The standalone doc route redirects an edition to the canvas, so the trail
// renderer is where recording is decided. The guard in the standalone path
// stays for canvas-off deployments; this pins the redirect so a future change
// that stops redirecting cannot silently reintroduce edition edges untested.
func TestVersionViewOnStandaloneRouteRedirectsToCanvas(t *testing.T) {
	svc := &fakeReading{doc: domain.Document{
		Title: "The Reading Room",
		Path:  "/demarkus-library/plans/reading-room.md/v17",
		HTML:  "<p>body</p>",
	}}
	rec := get(readingApp(t, svc), "/w/soul.demarkus.io/d/demarkus-library/plans/reading-room.md/v17")

	if rec.Code != 303 {
		t.Fatalf("status = %d, want 303 (canvas redirect); if this route now renders, assert svc.recorded is empty instead", rec.Code)
	}
	if len(svc.recorded) != 0 {
		t.Errorf("a redirect must not record links: %v", svc.recorded)
	}
}

// htmx 4 history restores (back/forward) re-fetch the page with
// HX-History-Restore-Request and swap the whole body: they must get the
// full page like a boosted navigation, never the bare fragment.
func TestWantsFragmentDistinguishesTargetedSwaps(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		hdrs map[string]string
		want bool
	}{
		{"plain browser", nil, false},
		{"targeted htmx swap", map[string]string{"HX-Request": "true"}, true},
		{"boosted navigation", map[string]string{"HX-Request": "true", "HX-Boosted": "true"}, false},
		{"history restore", map[string]string{"HX-Request": "true", "HX-History-Restore-Request": "true"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/w/w/d/x.md", http.NoBody)
			for k, v := range tc.hdrs {
				req.Header.Set(k, v)
			}
			if got := wantsFragment(req); got != tc.want {
				t.Errorf("wantsFragment = %v, want %v", got, tc.want)
			}
		})
	}
}

// Where no pane head exists (the permalink fragment, the reader overlay) the
// escape row carries the copy button instead (#94).
func TestEscapeRowCopiesWhereNoPaneHead(t *testing.T) {
	svc := &fakeReading{docs: map[string]domain.Document{
		"/x.md": {Title: "X", TitleAnchor: "x", Path: "/x.md", HTML: "<p>x</p>"},
	}}
	app := readingApp(t, svc)
	want := `<code>mark://w.io/x.md</code><button type="button" class="copy-mark" data-copy="mark://w.io/x.md"`
	// The lifted H1's anchor lands on the rendered title, so #x has a target.
	wantTitle := `<h1 id="x">X</h1>`

	req := httptest.NewRequest(http.MethodGet, "/w/w.io/d/x.md", http.NoBody)
	req.Header.Set("HX-Request", "true")
	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, req)
	for _, w := range []string{want, wantTitle} {
		if !strings.Contains(rec.Body.String(), w) {
			t.Errorf("permalink fragment missing %q", w)
		}
	}

	body := get(app, "/t/w.io/d/x.md?reader=0").Body.String()
	if !strings.Contains(body, want) {
		t.Errorf("reader overlay escape row missing %q", want)
	}
	if n := strings.Count(body, wantTitle); n != 2 { // the canvas pane and the reader overlay
		t.Errorf("anchored title appears %d times, want 2", n)
	}
}
