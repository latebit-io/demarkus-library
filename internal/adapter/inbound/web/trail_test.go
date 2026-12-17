package web

import (
	"net/url"
	"slices"
	"strings"
	"testing"
)

func doc(world, path string) paneAddr   { return paneAddr{Kind: paneDoc, World: world, Value: path} }
func tag(world, t string) paneAddr      { return paneAddr{Kind: paneTag, World: world, Value: t} }
func graph(world, path string) paneAddr { return paneAddr{Kind: paneGraph, World: world, Value: path} }

func TestTrailFieldAcrossLibraryVersions(t *testing.T) {
	for _, tc := range []struct {
		name, path, field string
	}{
		{"raw path for old replicas", "/café #1?%.md", "café #1?%.md"},
		{"literal escape", "/a%23b.md", "a%23b.md"},
		{"reserved separators", "/~/~~/a & b.md", "%7E/%7E%7E/a & b.md"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := trail{Panes: []paneAddr{graph("w", tc.path), doc("w", tc.path)}, Focus: 1}
			query, err := url.ParseQuery(trailQuery(state, 1).Encode())
			if err != nil {
				t.Fatal(err)
			}
			want := "w/g/" + tc.field + "/~/w/d/" + tc.field
			if got := query.Get("trail"); got != want {
				t.Fatalf("legacy field = %q, want %q", got, want)
			}
			got, err := trailFromQuery(query)
			if err != nil || !slices.Equal(got.Panes, state.Panes) || got.Focus != state.Focus {
				t.Errorf("field round trip = %+v, %v", got, err)
			}
		})
	}
}

func TestTrailFieldDistinguishesLiteralSeparatorEscapes(t *testing.T) {
	state := trail{Panes: []paneAddr{doc("w", "/%7E/%7E%7E/~/x.md")}}
	field := trailRest(state)
	got, err := parseTrailField(field, "0")
	if err != nil || !strings.HasPrefix(field, "/t/") || !slices.Equal(got.Panes, state.Panes) {
		t.Errorf("field = %q, decoded as %+v, %v", field, got, err)
	}
}

func TestTrailRoundTrip(t *testing.T) {
	cases := []struct {
		name  string
		trail trail
		url   string
	}{
		{"single doc", trail{Panes: []paneAddr{doc("soul.demarkus.io", "/index.md")}, Focus: 0},
			"/t/soul.demarkus.io/d/index.md"},
		{"doc with nested path", trail{Panes: []paneAddr{doc("root", "/adr/0005-x.md")}, Focus: 0},
			"/t/root/d/adr/0005-x.md"},
		{"listing pane (trailing slash)", trail{Panes: []paneAddr{doc("root", "/plans/")}, Focus: 0},
			"/t/root/d/plans/"},
		{"world-root listing (path /)", trail{Panes: []paneAddr{doc("world-a", "/")}, Focus: 0},
			"/t/world-a/d/"},
		{"multi pane mixed kinds", trail{Panes: []paneAddr{
			doc("soul.demarkus.io", "/index.md"), tag("root", "adr"), doc("root", "/adr/1.md")}, Focus: 2},
			"/t/soul.demarkus.io/d/index.md/~/root/tags/adr/~/root/d/adr/1.md"},
		{"non-default focus", trail{Panes: []paneAddr{
			doc("a.io", "/x.md"), doc("a.io", "/y.md")}, Focus: 0},
			"/t/a.io/d/x.md/~/a.io/d/y.md?focus=0"},
		{"host world with port", trail{Panes: []paneAddr{doc("w.example.org:6310", "/x.md")}, Focus: 0},
			"/t/w.example.org:6310/d/x.md"},
		{"graph neighborhood pane (R3)", trail{Panes: []paneAddr{graph("root", "/adr/0005-x.md")}, Focus: 0},
			"/t/root/g/adr/0005-x.md"},
		{"doc then its graph", trail{Panes: []paneAddr{
			doc("root", "/x.md"), graph("root", "/x.md")}, Focus: 1},
			"/t/root/d/x.md/~/root/g/x.md"},
		{"universe floor (bare u)", trail{Panes: []paneAddr{{Kind: paneFloor}}, Focus: 0},
			"/t/u"},
		{"world map (world-scoped u)", trail{Panes: []paneAddr{{Kind: paneFloor, World: "world-a"}}, Focus: 0},
			"/t/world-a/u/"},
		{"floor then world map", trail{Panes: []paneAddr{
			{Kind: paneFloor}, {Kind: paneFloor, World: "root"}}, Focus: 1},
			"/t/u/~/root/u/"},
		{"activity beside a doc", trail{Panes: []paneAddr{
			doc("w", "/x.md"), {Kind: paneActivity}}, Focus: 1},
			"/t/w/d/x.md/~/v"},
		{"listings mid-trail (no //)", trail{Panes: []paneAddr{
			{Kind: paneFloor}, doc("w", "/"), doc("w", "/an/"), doc("w", "/an/x.md")}, Focus: 3},
			"/t/u/~/w/d/~~/w/d/an/~~/w/d/an/x.md"},
		{"world map mid-trail", trail{Panes: []paneAddr{
			{Kind: paneFloor, World: "w"}, doc("w", "/x.md")}, Focus: 1},
			"/t/w/u/~~/w/d/x.md"},
		{"separator-named path segments escaped", trail{Panes: []paneAddr{
			doc("w", "/a/~~/b.md"), graph("w", "/a/~/b.md")}, Focus: 1},
			"/t/w/d/a/%7E%7E/b.md/~/w/g/a/%7E/b.md"},
		{"escaped once, with literal percent escapes and separators", trail{Panes: []paneAddr{
			doc("w", "/a #b?.md"), graph("w", "/café/%7E/%%.md"), tag("w", "~~"), tag("w", "%23")}, Focus: 3},
			"/t/w/d/a%20%23b%3F.md/~/w/g/caf%C3%A9/%257E/%25%25.md/~/w/tags/%7E%7E/~/w/tags/%2523"},
		{"extensionless doc mid-trail stays a doc", trail{Panes: []paneAddr{
			doc("w", "/x.md/v12"), doc("w", "/an/")}, Focus: 1},
			"/t/w/d/x.md/v12/~/w/d/an/"},
	}
	for _, tc := range cases {
		if got := trailURL(tc.trail); got != tc.url {
			t.Errorf("%s: trailURL = %q, want %q", tc.name, got, tc.url)
		}
		rest, focus, _ := strings.Cut(strings.TrimPrefix(tc.url, "/t/"), "?focus=")
		parsed, err := parseTrail(rest, focus, "")
		if err != nil {
			t.Fatalf("%s: parseTrail(%q): %v", tc.name, rest, err)
		}
		if len(parsed.Panes) != len(tc.trail.Panes) || parsed.Focus != tc.trail.Focus {
			t.Fatalf("%s: parsed %+v, want %+v", tc.name, parsed, tc.trail)
		}
		for i := range parsed.Panes {
			if parsed.Panes[i] != tc.trail.Panes[i] {
				t.Errorf("%s: pane %d = %+v, want %+v", tc.name, i, parsed.Panes[i], tc.trail.Panes[i])
			}
		}
	}
}

func TestParseTrailFloorToWorldRootListing(t *testing.T) {
	// Regression: the floor's world node links to the world-root listing,
	// producing the chunk "<world>/d/" (path "/"). This whole trail must
	// parse — an empty doc value is a root listing, not malformed.
	tr, err := parseTrail("u/~/world-a/d/", "", "")
	if err != nil {
		t.Fatalf("parseTrail(floor→world-root): %v", err)
	}
	if len(tr.Panes) != 2 {
		t.Fatalf("panes = %d, want 2", len(tr.Panes))
	}
	if tr.Panes[0].Kind != paneFloor {
		t.Errorf("pane 0 = %+v, want floor", tr.Panes[0])
	}
	if tr.Panes[1] != (paneAddr{Kind: paneDoc, World: "world-a", Value: "/"}) {
		t.Errorf("pane 1 = %+v, want world-a root listing", tr.Panes[1])
	}
}

func TestParseTrailLegacyDoubleSlash(t *testing.T) {
	// URLs minted before `~~` put the separator after an empty segment;
	// shared links of that form must keep opening the same panes.
	tr, err := parseTrail("u/~/w/d//~/w/d/an//~/w/d/an/x.md", "", "")
	if err != nil {
		t.Fatalf("parseTrail(legacy //): %v", err)
	}
	want := []paneAddr{{Kind: paneFloor}, doc("w", "/"), doc("w", "/an/"), doc("w", "/an/x.md")}
	if !slices.Equal(tr.Panes, want) {
		t.Fatalf("panes = %+v, want %+v", tr.Panes, want)
	}
	if got := trailURL(tr); got != "/t/u/~/w/d/~~/w/d/an/~~/w/d/an/x.md" {
		t.Errorf("re-minted = %q, want the ~~ form", got)
	}
}

func TestPaneAddrFromRouteWorldRoot(t *testing.T) {
	// The trailize pass (/w/ route decode) must agree with parsePaneChunk
	// (/t/ chunk parse) on the world-root listing, or a doc linking to a
	// world root renders an un-trailized link.
	got, frag, ok := paneAddrFromRoute("/w/world-a/d/")
	if !ok || frag != "" {
		t.Fatalf("paneAddrFromRoute(/w/world-a/d/) = (_, %q, %v)", frag, ok)
	}
	want := paneAddr{Kind: paneDoc, World: "world-a", Value: "/"}
	if got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
	// A subdir route still decodes (regression guard for the non-empty case).
	if a, _, ok := paneAddrFromRoute("/w/world-a/d/plans/"); !ok || a.Value != "/plans/" {
		t.Errorf("subdir route = %+v ok=%v", a, ok)
	}
	// An empty tag route is still rejected.
	if _, _, ok := paneAddrFromRoute("/w/world-a/tags/"); ok {
		t.Errorf("empty tag route should be rejected")
	}
}

func TestTagSlashRejectedAfterUnescape(t *testing.T) {
	// A raw "foo%2Fbar" has no literal slash but unescapes to "foo/bar" —
	// it must be rejected as a multi-segment tag by BOTH decoders, not
	// silently accepted because the check ran before unescaping.
	if _, err := parseTrail("root/tags/foo%2Fbar", "", ""); err == nil {
		t.Errorf("chunk parser accepted escaped-slash tag")
	}
	if _, _, ok := paneAddrFromRoute("/w/root/tags/foo%2Fbar"); ok {
		t.Errorf("route decoder accepted escaped-slash tag")
	}
	// A legitimately escaped tag (no slash) still decodes — e.g. the axis
	// colon in "category:reference".
	a, err := parseTrail("root/tags/category%3Areference", "", "")
	if err != nil || a.Panes[0] != (paneAddr{Kind: paneTag, World: "root", Value: "category:reference"}) {
		t.Errorf("escaped non-slash tag = %+v, err=%v", a.Panes, err)
	}
}

func TestParseTrailRejectsMalformed(t *testing.T) {
	for _, rest := range []string{
		"",                   // no panes
		"soul",               // no kind
		"soul/d",             // no path
		"soul/versions/x.md", // unknown pane kind
		"soul/tags/a/b",      // tag with a slash
		"/d/x.md",            // empty world
		"~/d/x.md",           // separator as world
		"soul/d/x.md/~/",     // trailing separator → empty chunk
		"soul/d/x.md/~/soul", // second chunk malformed
		"soul/u/junk",        // world map takes no value (spec: <world>/u/)
		"~~/d/x.md",          // listing separator as world
		"soul/d/~~/",         // trailing listing separator → empty chunk
	} {
		if _, err := parseTrail(rest, "", ""); err == nil {
			t.Errorf("parseTrail(%q) accepted", rest)
		}
	}
}

func TestParseTrailCapAndFocusClamp(t *testing.T) {
	chunks := make([]string, 0, maxPanes+1)
	for range maxPanes + 1 {
		chunks = append(chunks, "w.io/d/x.md")
	}
	if _, err := parseTrail(strings.Join(chunks, "/~/"), "", ""); err == nil {
		t.Error("over-cap trail accepted")
	}

	tr, err := parseTrail("a.io/d/x.md/~/a.io/d/y.md", "99", "")
	if err != nil {
		t.Fatalf("parseTrail: %v", err)
	}
	if tr.Focus != 1 {
		t.Errorf("focus = %d, want clamped to 1", tr.Focus)
	}
	if tr, _ = parseTrail("a.io/d/x.md", "-3", ""); tr.Focus != 0 {
		t.Errorf("negative focus = %d, want 0", tr.Focus)
	}
	if tr, _ = parseTrail("a.io/d/x.md/~/a.io/d/y.md", "junk", ""); tr.Focus != 1 {
		t.Errorf("junk focus = %d, want default last", tr.Focus)
	}
}

func TestTrailAfterClickTruncatesAndAppends(t *testing.T) {
	start := trail{Panes: []paneAddr{doc("w", "/a.md"), doc("w", "/b.md"), doc("w", "/c.md")}, Focus: 2}

	// Click in pane 1 (B): C is off the path and does not survive.
	got := trailAfterClick(start, 1, doc("w", "/d.md"))
	want := []paneAddr{doc("w", "/a.md"), doc("w", "/b.md"), doc("w", "/d.md")}
	if len(got.Panes) != 3 || got.Focus != 2 {
		t.Fatalf("got %+v", got)
	}
	for i := range want {
		if got.Panes[i] != want[i] {
			t.Errorf("pane %d = %+v, want %+v", i, got.Panes[i], want[i])
		}
	}
}

func TestTrailAfterClickDedupsToFocus(t *testing.T) {
	start := trail{Panes: []paneAddr{doc("w", "/a.md"), doc("w", "/b.md"), doc("w", "/c.md")}, Focus: 2}
	// C links back to A: no duplicate, no truncation — focus jumps.
	got := trailAfterClick(start, 2, doc("w", "/a.md"))
	if len(got.Panes) != 3 || got.Focus != 0 {
		t.Errorf("circular reference mishandled: %+v", got)
	}
}

// docs mints n distinct document panes under prefix.
func docs(prefix string, n int) []paneAddr {
	panes := make([]paneAddr, 0, n)
	for i := range n {
		panes = append(panes, doc("w", prefix+strings.Repeat("x", i)+".md"))
	}
	return panes
}

func TestTrailAfterClickDropsOldestPastCap(t *testing.T) {
	full := trail{Panes: docs("/p", maxPanes), Focus: maxPanes - 1}
	got := trailAfterClick(full, maxPanes-1, doc("w", "/new.md"))
	if len(got.Panes) != maxPanes {
		t.Fatalf("len = %d, want %d", len(got.Panes), maxPanes)
	}
	if got.Panes[0] == full.Panes[0] {
		t.Error("oldest pane should have been dropped")
	}
	if got.Panes[maxPanes-1] != doc("w", "/new.md") || got.Focus != maxPanes-1 {
		t.Errorf("append/focus wrong: %+v", got)
	}
}

func TestTrailLayout(t *testing.T) {
	lib := paneAddr{Kind: paneLibrarian}
	// Librarian at the cap's last slot, beside maxPanes-1 documents.
	full := trail{Panes: append(docs("/p", maxPanes-1), lib), Focus: maxPanes - 1}
	cases := []struct {
		name      string
		start     trail
		idx       int
		targets   []paneAddr
		wantPanes []paneAddr
		wantFocus int
	}{
		{
			// A is open, so B and C append; focus on B keeps the librarian expanded beside.
			name:      "fresh targets append and focus the first",
			start:     trail{Panes: []paneAddr{doc("w", "/a.md"), lib}, Focus: 1},
			idx:       1,
			targets:   []paneAddr{doc("w", "/a.md"), doc("w", "/b.md"), doc("w", "/c.md")},
			wantPanes: []paneAddr{doc("w", "/a.md"), lib, doc("w", "/b.md"), doc("w", "/c.md")},
			wantFocus: 2,
		},
		{
			name:    "nothing fresh yields an empty trail",
			start:   trail{Panes: []paneAddr{doc("w", "/a.md"), lib, doc("w", "/b.md")}, Focus: 2},
			idx:     1,
			targets: []paneAddr{doc("w", "/a.md")},
		},
		{
			// More targets than the cap: the librarian survives at 0, maxPanes-1 open after it.
			name:      "cap keeps the librarian",
			start:     full,
			idx:       maxPanes - 1,
			targets:   docs("/n", maxPanes+2),
			wantPanes: append([]paneAddr{lib}, docs("/n", maxPanes-1)...),
			wantFocus: 1,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := trailLayout(tc.start, tc.idx, tc.targets)
			if !slices.Equal(got.Panes, tc.wantPanes) || got.Focus != tc.wantFocus {
				t.Errorf("got %+v\nwant panes %+v focus %d", got, tc.wantPanes, tc.wantFocus)
			}
		})
	}
}

func TestParseTrailReaderOverlay(t *testing.T) {
	// A valid reader index opens the overlay WITHOUT moving focus — the
	// overlay is a lens, not a navigation, so the canvas behind is unchanged.
	tr, err := parseTrail("w.io/d/a.md/~/w.io/d/b.md", "", "0")
	if err != nil {
		t.Fatalf("parseTrail: %v", err)
	}
	if tr.Reader != 0 || tr.Focus != 1 {
		t.Errorf("reader=%d focus=%d, want reader=0 focus=1 (focus untouched)", tr.Reader, tr.Focus)
	}
	// reader and focus are orthogonal: both honored independently.
	if tr, _ = parseTrail("w.io/d/a.md/~/w.io/d/b.md", "1", "0"); tr.Reader != 0 || tr.Focus != 1 {
		t.Errorf("reader/focus must be independent: reader=%d focus=%d, want 0/1", tr.Reader, tr.Focus)
	}
	// A tag page is prose — it overlays.
	if tr, _ = parseTrail("w.io/tags/adr", "", "0"); tr.Reader != 0 {
		t.Errorf("tag pane should overlay: reader=%d", tr.Reader)
	}
	// Out-of-range, negative, junk, and absent all ⇒ no overlay (-1) — a
	// stale shared link degrades to the canvas, never a 400.
	for _, rp := range []string{"5", "-1", "junk", ""} {
		if tr, _ := parseTrail("w.io/d/a.md/~/w.io/d/b.md", "", rp); tr.Reader != -1 {
			t.Errorf("reader=%q: Reader = %d, want -1", rp, tr.Reader)
		}
	}
	// Non-prose panes (floor, graph) do not overlay in v1 — they're just a
	// bigger SVG. The index is in range but the kind is rejected.
	if tr, _ = parseTrail("u/~/w.io/d/a.md", "", "0"); tr.Reader != -1 {
		t.Errorf("floor pane should not overlay: reader=%d", tr.Reader)
	}
	if tr, _ = parseTrail("w.io/g/a.md", "", "0"); tr.Reader != -1 {
		t.Errorf("graph pane should not overlay: reader=%d", tr.Reader)
	}
}

func TestTrailReaderURLRoundTrip(t *testing.T) {
	// Focus is the default (last pane), so it is omitted; only reader rides.
	tr := trail{Panes: []paneAddr{doc("w.io", "/a.md"), doc("w.io", "/b.md")}, Focus: 1, Reader: -1}
	if got := trailReaderURL(tr, 0); got != "/t/w.io/d/a.md/~/w.io/d/b.md?reader=0" {
		t.Fatalf("trailReaderURL (default focus) = %q", got)
	}
	// A non-default focus is preserved alongside reader — the overlay must not
	// relayout the canvas behind it.
	tr2 := trail{Panes: []paneAddr{doc("w.io", "/a.md"), doc("w.io", "/b.md")}, Focus: 0, Reader: -1}
	u := trailReaderURL(tr2, 1)
	if u != "/t/w.io/d/a.md/~/w.io/d/b.md?focus=0&reader=1" {
		t.Fatalf("trailReaderURL (focus preserved) = %q", u)
	}
	rest, q, _ := strings.Cut(strings.TrimPrefix(u, "/t/"), "?")
	focusParam := strings.TrimPrefix(strings.Split(q, "&")[0], "focus=")
	readerParam := strings.TrimPrefix(strings.Split(q, "&")[1], "reader=")
	parsed, err := parseTrail(rest, focusParam, readerParam)
	if err != nil || parsed.Reader != 1 || parsed.Focus != 0 {
		t.Errorf("round-trip: reader=%d focus=%d err=%v, want reader=1 focus=0", parsed.Reader, parsed.Focus, err)
	}
	// Back to trail and Escape return to the bare trail.
	if got := trailReaderURL(tr, -1); got != "/t/w.io/d/a.md/~/w.io/d/b.md" {
		t.Errorf("close URL = %q", got)
	}
}

// Two panes stay open: the focus and its left neighbour, or its right
// neighbour when the focus is pane zero and has none on the left.
func TestPaneModeKeepsTwoPanesOpen(t *testing.T) {
	panes := make([]paneAddr, 4)
	for _, tt := range []struct {
		focus int
		want  string
	}{
		{focus: 0, want: "focused body spine spine"},
		{focus: 1, want: "body focused spine spine"},
		{focus: 3, want: "spine spine body focused"},
	} {
		modes := make([]string, len(panes))
		for i := range panes {
			modes[i] = paneMode(trail{Panes: panes, Focus: tt.focus}, i)
		}
		if got := strings.Join(modes, " "); got != tt.want {
			t.Errorf("focus %d: modes = %q, want %q", tt.focus, got, tt.want)
		}
	}
}

func TestHomeTrailSeatsLibrarianWhenOnDuty(t *testing.T) {
	if got := trailURL(homeTrail(false)); got != "/t/u" {
		t.Errorf("home without a librarian = %q", got)
	}
	if got := trailURL(homeTrail(true)); got != "/t/u/~/a?focus=0" {
		t.Errorf("home with a librarian = %q", got)
	}
}

func TestTrailFocusedMovesAttentionOnly(t *testing.T) {
	start := trail{Panes: []paneAddr{doc("w", "/a.md"), doc("w", "/b.md")}, Focus: 1}
	got := trailFocused(start, 0)
	if got.Focus != 0 || len(got.Panes) != 2 {
		t.Errorf("spine click must not change the path: %+v", got)
	}
	if trailURL(got) != "/t/w/d/a.md/~/w/d/b.md?focus=0" {
		t.Errorf("url = %q", trailURL(got))
	}
}
