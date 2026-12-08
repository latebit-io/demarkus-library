package web

import (
	"fmt"
	"html"
	"html/template"
	"math"
	"sort"
	"strings"

	"github.com/latebit-io/demarkus-library/internal/core/domain"
)

// The floor's SVG renderer (ADR 0005 decision 4; design in
// plans/reading-room.md §"Universe-view research"). Server-rendered SVG,
// deliberately: post-aggregation node counts are small, the layout is
// deterministic (stable across renders, cacheable, diffable), zero new JS —
// ADR 0003's canvas island stays unspent. Every node is a plain <a> whose
// href already carries its post-click trail URL, so walking the universe IS
// building a trail. The same data an agent reads via mark_worlds +
// mark_lookup("*") — the projection adds layout, never information.
const (
	floorPortalR = 12 // portal node radius (an external host, no catalog)
	// floorLogoSide is a logo's box as a share of its world's radius: just
	// inside the inscribed square (√2), so a square logo clears the rim.
	floorLogoSide = 1.34
)

// floorDraw is what the universe map needs beyond the floor itself: the trail
// its links continue, the pane it sits in, the vocabulary, and the logo each
// branded world declares (a world absent from logos draws as a brain region).
type floorDraw struct {
	trail trail
	idx   int
	terms Terms
	logos map[string]string
}

// floorEmpty is the floor with nothing to show.
func floorEmpty(terms Terms) template.HTML {
	return template.HTML(`<p class="floor-empty">The ` + template.HTMLEscapeString(terms.UniverseLower()) + //nolint:gosec // escaped term in static markup
		` is empty — no worlds visible to your identity.</p>`)
}

// floorSVG renders the universe as one SVG in the world map's grammar
// (plans/world-map-aggregation.md): every authorized world is an aggregate
// node sized by its catalog sample, portals are small rim nodes, world-level
// edges roll up with width by count, and the layout is the leaf-group rule
// (a ring up to wmRingMax worlds around the hub world, a sunflower beyond).
// The trail makes every node link trail-aware — a world opens its stacks, a
// portal that host's root — so walking the universe IS building a trail.
func floorSVG(floor domain.Floor, draw floorDraw) template.HTML {
	if len(floor.Worlds) == 0 {
		return floorEmpty(draw.terms)
	}
	plan := planFloor(floor)
	var b strings.Builder
	fmt.Fprintf(&b, `<svg class="floor" viewBox="0 0 %d %d" width="%d" height="%d" role="img" aria-label="%s map">`,
		plan.width, plan.height, plan.width, plan.height, template.HTMLEscapeString(draw.terms.UniverseLower()))
	fmt.Fprintf(&b, `<text class="world-map-caption" x="%d" y="22" text-anchor="middle">%s · %s</text>`,
		plan.width/2, plural(plan.systems, "world"), plural(plan.portals, "portal"))
	wmDrawEdges(&b, plan.rolled, plan.vrank, plan.spine)
	for i := range floor.Worlds {
		fw := &floor.Worlds[i]
		floorWorldNode(&b, fw, plan.byName[fw.World.Name], draw)
	}
	b.WriteString(`</svg>`)
	return template.HTML(b.String()) //nolint:gosec // built here from escaped parts; node text/attrs all pass html.EscapeString
}

// floorPlan is the universe laid out: an item per world by name, the
// world-level edges rolled up and ranked, the canvas, and the tallies.
type floorPlan struct {
	byName           map[string]*wmItem
	rolled           []*wmRolled
	vrank            map[*wmItem]int
	spine            []bool
	width, height    int
	systems, portals int
}

// planFloor sizes and places every world per floorLayout.
func planFloor(floor domain.Floor) floorPlan {
	items := make([]*wmItem, 0, len(floor.Worlds))
	byName := make(map[string]*wmItem, len(floor.Worlds))
	systems, portals := 0, 0
	for i := range floor.Worlds {
		fw := &floor.Worlds[i]
		count, _ := worldDocCount(*fw, len(fw.Docs))
		it := &wmItem{id: "w:" + fw.World.Name, kind: wmItemGroup, count: count,
			group: &wmGroup{key: fw.World.Name, name: fw.World.Name, list: "/"}}
		if fw.Portal {
			it.r = floorPortalR
			portals++
		} else {
			it.r = wmAggRadius(it.count) + 6
			systems++
		}
		it.foot = float64(it.r) + wmPitch/2
		items = append(items, it)
		byName[fw.World.Name] = it
	}
	rolled := make([]*wmRolled, 0, len(floor.Edges))
	for _, e := range floor.Edges {
		from, okF := byName[e.From.World]
		to, okT := byName[e.To.World]
		if !okF || !okT || from == to {
			continue
		}
		rolled = append(rolled, &wmRolled{from: from, to: to, count: max(e.Count, 1)})
	}
	vrank, spine := wmVisibleRank(items, rolled, nil)
	byRank := append([]*wmItem(nil), items...)
	sort.SliceStable(byRank, func(i, j int) bool { return vrank[byRank[i]] < vrank[byRank[j]] })
	// The hub world holds the centre when it links to at least half the others.
	if len(items) > 2 {
		hub := byRank[0]
		linked := map[*wmItem]bool{}
		for _, e := range rolled {
			if e.from == hub {
				linked[e.to] = true
			}
			if e.to == hub {
				linked[e.from] = true
			}
		}
		hub.hub = len(linked) >= (len(items)-1)/2
	}
	outerRy := floorLayout(byRank)
	outerRx := int(float64(outerRy) * wmTierRatio)
	width := max(2*outerRx+2*wmSideMargin, wmMinWidth)
	height := wmTierTop + 2*outerRy + 36
	floorPlace(byRank, width/2, wmTierTop+outerRy)
	return floorPlan{byName: byName, rolled: rolled, vrank: vrank, spine: spine,
		width: width, height: height, systems: systems, portals: portals}
}

// plural formats a count with its noun.
func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// floorRingGeom is the universe ring's geometry: how many worlds sit on the
// ring (all but a hub), the largest world radius, and the vertical ring radius
// that keeps the largest diameter plus padding between neighbours.
type floorRingGeom struct {
	count int
	maxR  int
	ry    int
}

// floorRing measures the ring the universe's worlds sit on.
func floorRing(byRank []*wmItem) floorRingGeom {
	var g floorRingGeom
	for _, it := range byRank {
		g.maxR = max(g.maxR, it.r)
		if !it.hub {
			g.count++
		}
	}
	g.ry = int(math.Max(wmRingRadius(g.count), float64(g.count)*float64(2*g.maxR+wmAggPad)/(2*math.Pi)))
	return g
}

// floorLayout returns the vertical radius the universe needs: a ring for up
// to wmRingMax worlds (the hub, if any, at the centre), a sunflower beyond.
func floorLayout(byRank []*wmItem) int {
	g := floorRing(byRank)
	if len(byRank) > wmRingMax {
		return wmSpiralRadius(len(byRank)) + g.maxR
	}
	return g.ry + g.maxR + 24
}

// floorPlace positions the worlds around (cx, cy) per floorLayout.
func floorPlace(byRank []*wmItem, cx, cy int) {
	if len(byRank) > wmRingMax {
		next := 0
		for _, it := range byRank {
			if it.hub {
				it.x, it.y = cx, cy
				next = max(next, 1)
				continue
			}
			it.x, it.y = spiralAt(cx, cy, next)
			next++
		}
		return
	}
	g := floorRing(byRank)
	ring := ellipse{cx: cx, cy: cy, rx: int(float64(g.ry) * wmTierRatio), ry: g.ry}
	j := 0
	for _, it := range byRank {
		if it.hub {
			it.x, it.y = cx, cy
			continue
		}
		it.x, it.y = ellipseAt(ring, j, g.count)
		j++
	}
}

// floorWorldNode draws one world: its glyph, which enters the world at its
// stacks, its name, and its URL and sampled size in the tooltip. A portal is
// a dashed rim node, a branded world its logo, any other a brain region.
func floorWorldNode(b *strings.Builder, fw *domain.FloorWorld, it *wmItem, draw floorDraw) {
	href := trailURL(trailAfterClick(draw.trail, draw.idx, paneAddr{Kind: paneDoc, World: fw.World.Name, Value: "/"}))
	label := "floor-world-label"
	if fw.Portal {
		label = "floor-doc-label"
	}
	fmt.Fprintf(b, `<a href="%s" data-node="%s" data-world="%s"`,
		html.EscapeString(href), html.EscapeString(it.id), html.EscapeString(domain.WorldKey(fw.World.Name)))
	if fw.Err {
		b.WriteString(` class="gone"`)
	}
	b.WriteString(`>`)
	floorGlyph(b, fw, it, draw.logos[fw.World.Name])
	fmt.Fprintf(b, `<text class="%s wm-below" x="%d" y="%d" text-anchor="middle">%s</text>`,
		label, it.x, it.y+it.r, html.EscapeString(trimRunes(fw.World.Name, wmLabelTrim+6)))
	title := fw.World.URL
	if title == "" {
		title = fw.World.Name
	}
	if !fw.Portal {
		title += fmt.Sprintf(" — %d documents", it.count)
	}
	fmt.Fprintf(b, `<title>%s</title></a>`, html.EscapeString(title))
}

// floorGlyph draws a world's shape: a portal's dashed rim, a branded world's
// logo in a ring, any other world a brain lobe. Each carries soma.
func floorGlyph(b *strings.Builder, fw *domain.FloorWorld, it *wmItem, logo string) {
	switch {
	case fw.Portal:
		fmt.Fprintf(b, `<circle class="floor-portal-node soma" cx="%d" cy="%d" r="%d"/>`, it.x, it.y, it.r)
	case logo != "":
		side := float64(it.r) * floorLogoSide
		fmt.Fprintf(b, `<circle class="floor-world floor-world-logo soma" cx="%d" cy="%d" r="%d"/>`, it.x, it.y, it.r)
		fmt.Fprintf(b, `<image class="floor-logo" href="%s" x="%.0f" y="%.0f" width="%.0f" height="%.0f" preserveAspectRatio="xMidYMid meet"/>`,
			html.EscapeString(logo), float64(it.x)-side/2, float64(it.y)-side/2, side, side)
	default:
		cls := "floor-world cortex soma"
		if it.hub {
			cls = "floor-world soma-hub cortex soma"
		}
		cortex(b, cortexSpec{x: it.x, y: it.y, r: it.r, seed: fw.World.Name, class: cls})
	}
}

// floorViewToggle is the "view as map / worlds" switch (ADR 0006 §5): the
// universe is worlds-by-default, with the federation topology a deliberate
// secondary view. With JS the "view as map" link summons the full-viewport
// universe overlay (ADR 0006 §6; islands.js intercepts the universe-open
// class); with JS off the same href renders the map inline on the floor pane
// via ?view=map, so the topology stays reachable either way.
func floorViewToggle(t trail, mapView bool) template.HTML {
	base := trailURL(t)
	if mapView {
		return template.HTML(`<a class="floor-view" href="` + html.EscapeString(base) + `">← worlds</a>`) //nolint:gosec // escaped
	}
	sep := "?"
	if strings.Contains(base, "?") {
		sep = "&"
	}
	// hx-boost="false" so htmx doesn't boost-navigate the click — islands.js
	// intercepts it to summon the overlay; the href is only the JS-off fallback.
	return template.HTML(`<a class="floor-view universe-open" href="` + html.EscapeString(base+sep+"view=map") + `" hx-boost="false">view as map →</a>`) //nolint:gosec // escaped
}
