package web

import (
	"context"
	"strings"
	"testing"

	"github.com/latebit-io/demarkus-library/internal/core/domain"
)

func TestBuildDock(t *testing.T) {
	// universe → world-a/index.md (jump) → world-a/mission.md (walk; index links
	// to mission in the observed graph). Focus is the last pane.
	svc := &fakeReading{neighbor: map[string]domain.Neighborhood{
		"/index.md":   {Out: []domain.Ref{{World: "world-a", Path: "/mission.md"}}},
		"/mission.md": {Out: []domain.Ref{{World: "world-a", Path: "/vision.md"}}},
	}}
	h := NewRoom(svc, "world-a", "/index.md").readingHandler()
	tr := trail{Panes: []paneAddr{
		{Kind: paneFloor},
		{Kind: paneDoc, World: "world-a", Value: "/index.md"},
		{Kind: paneDoc, World: "world-a", Value: "/mission.md"},
	}, Focus: 2, Reader: -1}

	panes := []paneVM{
		{Title: "Universe"},
		{Title: "Our project"},
		{Title: "The mission", FocusURL: trailURL(tr)},
	}
	d := h.buildDock(context.Background(), tr, panes)

	if len(d.Entries) != 3 {
		t.Fatalf("entries = %d, want 3", len(d.Entries))
	}
	if d.Entries[1].Walked {
		t.Error("floor→index is a jump, must not be walked")
	}
	if !d.Entries[2].Walked {
		t.Error("index→mission has a reference edge, must be walked")
	}
	if !d.Entries[2].Active {
		t.Error("focused (last) entry must be active")
	}
	if d.Entries[0].Label != "Universe" || d.Entries[0].World != "" {
		t.Errorf("floor should be named once: %+v", d.Entries[0])
	}
	if d.Entries[1].World != "world-a" || d.Entries[2].World != "" {
		t.Error("world should show on the first world-a pane only")
	}
	if got := d.Entries[2]; got.Label != "The mission" || got.Location != "world-a/mission.md" || got.URL != trailURL(tr) {
		t.Errorf("missing title, address or focus link: %+v", got)
	}
	if len(d.Chips) != 1 || d.Chips[0].Title != "vision" {
		t.Fatalf("chips = %+v, want one 'vision'", d.Chips)
	}
	if !strings.Contains(d.Chips[0].URL, "/world-a/d/vision.md") {
		t.Errorf("chip URL should extend the trail to vision: %s", d.Chips[0].URL)
	}
}

func TestBuildDockChipsSkipPanesAlreadyOnTrail(t *testing.T) {
	// mission links to index, but index is already on the trail ⇒ no chip.
	svc := &fakeReading{neighbor: map[string]domain.Neighborhood{
		"/mission.md": {Out: []domain.Ref{{World: "world-a", Path: "/index.md"}}},
	}}
	h := NewRoom(svc, "world-a", "/index.md").readingHandler()
	tr := trail{Panes: []paneAddr{
		{Kind: paneDoc, World: "world-a", Value: "/index.md"},
		{Kind: paneDoc, World: "world-a", Value: "/mission.md"},
	}, Focus: 1, Reader: -1}

	if d := h.buildDock(context.Background(), tr, make([]paneVM, len(tr.Panes))); len(d.Chips) != 0 {
		t.Errorf("chips = %+v, want none (only neighbor is already on the trail)", d.Chips)
	}
}

func TestDockFollowsVisibleLinksInReadingOrder(t *testing.T) {
	ref := func(name string) domain.Ref { return domain.Ref{World: "books", Path: "/" + name + ".md"} }
	svc := &fakeReading{neighbor: map[string]domain.Neighborhood{
		"/guide.md": {
			Out: []domain.Ref{ref("a"), ref("b"), ref("c"), ref("d"), ref("e"), ref("f"), ref("z")},
			In:  []domain.Ref{ref("z")},
		},
	}}
	h := NewRoom(svc, "books", "/guide.md").readingHandler()
	tr, err := parseTrail("books/d/a.md/~/books/d/guide.md", "", "")
	if err != nil {
		t.Fatal(err)
	}
	// An unseen world, an open page and a second mention never consume a slot.
	_, links := rewriteDocumentLinks(`<p><a href="mark://other.net/private.md">Private</a>
	   <a href="a.md">Already open</a> <a href="z.md#end">Start <em>here</em></a>
	   <a href="z.md">Z again</a> <a href="d.md">Design &amp; art</a></p>`, "books", "/guide.md")
	d := h.buildDock(t.Context(), tr, []paneVM{{}, {links: links}})
	if len(d.Chips) != dockMaxChips {
		t.Fatalf("want a full selection, got %+v", d.Chips)
	}
	for i, want := range []string{"Start here", "Design & art", "b", "c", "e", "f"} {
		if got := d.Chips[i].Title; got != want {
			t.Errorf("choice %d = %q, want %q", i, got, want)
		}
	}
	if first := d.Chips[0]; first.PreviewURL != "/w/books/preview/z.md" ||
		first.URL != "/t/books/d/a.md/~/books/d/guide.md/~/books/d/z.md" {
		t.Errorf("preview and trail should lead to the same page: %+v", first)
	}
	if len(svc.calls) != 0 {
		t.Errorf("suggestions made extra reads: %v", svc.calls)
	}
}

func TestDockNamesEachStopAndDisambiguatesIndexes(t *testing.T) {
	const document = "/policies/sourcing-and-quality.md"
	svc := &fakeReading{neighbor: map[string]domain.Neighborhood{
		document: {
			Out: []domain.Ref{{World: "music", Path: "/policies/index.md"}},
			In:  []domain.Ref{{World: "music", Path: "/index.md"}, {World: "studio", Path: "/index.md"}},
		},
	}}
	h := NewRoom(svc, "music", "/index.md").readingHandler()
	tr, err := parseTrail("u/~/music/d/~~/music/d/policies/~~/music/d"+document, "", "")
	if err != nil {
		t.Fatal(err)
	}
	panes := []paneVM{
		{Title: "Universe"}, {Title: "Index of /"}, {Title: "Index of /policies/"}, {Title: "Sourcing and quality"},
	}
	d := h.buildDock(t.Context(), tr, panes)
	for i, want := range []string{"Universe", "music", "policies", "Sourcing and quality"} {
		if got := d.Entries[i]; got.Label != want || got.World != "" {
			t.Errorf("entry %d = %+v, want just %q", i, got, want)
		}
	}
	if d.Current != panes[3].Title || d.Position != 4 {
		t.Errorf("compact trail = %q at %d, want the fourth title", d.Current, d.Position)
	}
	if len(d.Chips) != 3 || d.Chips[0].Title != "policies index" ||
		d.Chips[1].Title != "music index" || d.Chips[2].Title != "studio index" ||
		d.Chips[2].Location != "studio/index.md" {
		t.Errorf("related pages must identify their folder or world: %+v", d.Chips)
	}
	if len(svc.calls) != 0 {
		t.Errorf("labeling the trail made extra reads: %v", svc.calls)
	}
}
