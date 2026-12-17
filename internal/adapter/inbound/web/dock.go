package web

import (
	"context"
	"path"
	"slices"

	"github.com/latebit-io/demarkus-library/internal/core/domain"
)

// The trail shows the open panes in order. Related pages are a separate,
// short selection from the focused document's reference graph (ADR 0006).
const dockMaxChips = 6

type dockVM struct {
	Entries  []dockEntry
	Chips    []dockChip
	Current  string
	Position int
}

type dockEntry struct {
	Label    string
	World    string // only at a change of world, unless the label already names it
	Location string
	URL      string
	Active   bool
	Walked   bool // a reference connects this pane to the preceding one
}

type dockChip struct {
	previewLinkVM
	Location string
}

// Build after the panes so their titles, focus links and newly observed
// references are available without another read.
func (h *ReadingHandler) buildDock(ctx context.Context, t trail, panes []paneVM) dockVM {
	d := dockVM{Entries: make([]dockEntry, len(t.Panes))}
	for i, p := range t.Panes {
		short, location := paneLabel(p, h.terms)
		label := panes[i].Title
		if label == "" || p.Kind == paneTag || (p.Kind == paneDoc && domain.IsListingPath(p.Value)) {
			label = short
		}
		e := dockEntry{
			Label:    label,
			Location: location,
			URL:      panes[i].FocusURL,
			Active:   i == t.Focus,
			Walked:   i > 0 && h.refEdgeBetween(ctx, t.Panes[i-1], p),
		}
		if p.Kind != paneFloor && p.World != label && (i == 0 || p.World != t.Panes[i-1].World) {
			e.World = p.World
		}
		d.Entries[i] = e
		if e.Active {
			d.Current, d.Position = e.Label, i+1
			d.Chips = h.dockChips(ctx, t, panes[i].links)
		}
	}
	return d
}

// refEdgeBetween reports whether a reference edge joins two doc panes in the
// observed graph (either direction) — the test for a "walk" vs a "jump".
func (h *ReadingHandler) refEdgeBetween(ctx context.Context, a, b paneAddr) bool {
	if !isDocPane(a) || !isDocPane(b) {
		return false
	}
	bref := domain.Ref{World: b.World, Path: b.Value}
	n := h.reading.Neighborhood(ctx, a.World, a.Value)
	return slices.Contains(n.Out, bref) || slices.Contains(n.In, bref)
}

// Authored links get first choice, but only the reader's visible graph
// can supply destinations. Remove open pages and each pick as we go.
func (h *ReadingHandler) dockChips(ctx context.Context, t trail, links documentLinks) []dockChip {
	f := t.Panes[t.Focus]
	if !isDocPane(f) {
		return nil
	}
	n := h.reading.Neighborhood(ctx, f.World, f.Value)
	available := make(map[domain.Ref]bool, n.Degree())
	for _, r := range n.Out {
		available[r] = true
	}
	for _, r := range n.In {
		available[r] = true
	}
	for _, p := range t.Panes {
		if isDocPane(p) {
			delete(available, domain.Ref{World: p.World, Path: p.Value})
		}
	}
	var chips []dockChip
	for _, refs := range [][]domain.Ref{links.order, n.Out, n.In} {
		for _, r := range refs {
			if !available[r] {
				continue
			}
			delete(available, r)
			chips = append(chips, dockChip{
				previewLinkVM: previewLink(r, relatedLabel(r, links.labels[r]), trailDocLink(r, t, t.Focus)),
				Location:      r.World + r.Path,
			})
			if len(chips) == dockMaxChips {
				return chips
			}
		}
	}
	return chips
}

// An index belongs to its folder or world. Distinguish common "index"
// links without fetching up to six more documents on every page.
func relatedLabel(r domain.Ref, label string) string {
	if path.Base(r.Path) != "index.md" {
		if label != "" {
			return label
		}
		return refTitle(r)
	}
	if dir := path.Dir(r.Path); dir != "/" {
		return path.Base(dir) + " index"
	}
	return r.World + " index"
}

// isDocPane reports whether a pane addresses a real document (not a listing,
// tag, floor, or graph pane) — the only kind that participates in the reference
// graph the connectors and chips read.
func isDocPane(p paneAddr) bool {
	return p.Kind == paneDoc && !domain.IsListingPath(p.Value)
}
