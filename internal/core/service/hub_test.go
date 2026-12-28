package service

import (
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/latebit-io/demarkus-library/internal/core/domain"
	"github.com/latebit-io/demarkus-library/internal/core/port"
)

// stubGraphParser returns a fixed domain topology, keeping core tests
// port-only; export decoding is covered by the graphexport adapter tests.
type stubGraphParser struct {
	nodes []domain.GraphNode
	edges []domain.Edge
}

func (p stubGraphParser) ParseGraphExport(string) ([]domain.GraphNode, []domain.Edge) {
	return p.nodes, p.edges
}

// hubStubTopology mirrors a hub graph export: two authorized-world docs plus
// a cross-host edge to an external wiki (the portal the floor tests expect).
var hubStubTopology = stubGraphParser{
	nodes: []domain.GraphNode{
		{Ref: domain.Ref{World: "root.svc:6309", Path: "/index.md"}, Status: "ok"},
		{Ref: domain.Ref{World: "world-a.svc:6309", Path: "/guide.md"}, Status: "ok"},
	},
	edges: []domain.Edge{
		{From: domain.Ref{World: "root.svc:6309", Path: "/index.md"}, To: domain.Ref{World: "world-a.svc:6309", Path: "/guide.md"}, Type: domain.EdgeReference},
		{From: domain.Ref{World: "world-a.svc:6309", Path: "/guide.md"}, To: domain.Ref{World: "wiki.example.org", Path: "/notes.md"}, Type: domain.EdgeReference},
	},
}

func TestWorldEdgesJoinsHostsAndFindsPortals(t *testing.T) {
	// host→name from mark_worlds; root.svc and world-a.svc are authorized,
	// wiki.example.org is not → a portal.
	host2name := map[string]string{"root.svc:6309": "root", "world-a.svc:6309": "world-a"}
	authorized := map[string]bool{"root": true, "world-a": true}
	edges := []domain.Edge{
		{From: domain.Ref{World: "root.svc:6309", Path: "/index.md"}, To: domain.Ref{World: "world-a.svc:6309", Path: "/guide.md"}},
		{From: domain.Ref{World: "world-a.svc:6309", Path: "/guide.md"}, To: domain.Ref{World: "wiki.example.org", Path: "/notes.md"}},
		// intra-world edge (same world both ends) → dropped.
		{From: domain.Ref{World: "root.svc:6309", Path: "/a.md"}, To: domain.Ref{World: "root.svc:6309", Path: "/b.md"}},
		// duplicate of the first world-pair → deduped.
		{From: domain.Ref{World: "root.svc:6309", Path: "/x.md"}, To: domain.Ref{World: "world-a.svc:6309", Path: "/y.md"}},
	}
	got, portals := worldEdges(edges, host2name, authorized)

	wantEdges := []domain.Edge{
		{From: domain.Ref{World: "root"}, To: domain.Ref{World: "world-a"}, Count: 2}, // the duplicate rolls up
		{From: domain.Ref{World: "world-a"}, To: domain.Ref{World: "wiki.example.org"}, Count: 1},
	}
	if !reflect.DeepEqual(got, wantEdges) {
		t.Errorf("edges = %+v, want %+v", got, wantEdges)
	}
	if !reflect.DeepEqual(portals, []string{"wiki.example.org"}) {
		t.Errorf("portals = %+v, want [wiki.example.org]", portals)
	}
}

func TestWorldEdgesMatchesAuthorizedWorldByNamePort(t *testing.T) {
	// The hub is referenced by name+port (mark://root:6309, a port-normalized
	// mark://root/... link) — it matches neither the authorized name "root" nor
	// root's dial address, so without the name+port fallback it would double as
	// a "root" portal beside the real world.
	host2name := map[string]string{"world-a.svc:6309": "world-a"}
	authorized := map[string]bool{"root": true, "world-a": true}
	edges := []domain.Edge{
		{From: domain.Ref{World: "world-a.svc:6309", Path: "/index.md"}, To: domain.Ref{World: "root:6309", Path: "/index.md"}},
	}
	got, portals := worldEdges(edges, host2name, authorized)

	if len(portals) != 0 {
		t.Errorf("portals = %+v, want none (root:6309 must join the authorized hub)", portals)
	}
	want := []domain.Edge{{From: domain.Ref{World: "world-a"}, To: domain.Ref{World: "root"}, Count: 1}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("edges = %+v, want %+v", got, want)
	}
}

func TestWorldEdgesObservedIdsPassThrough(t *testing.T) {
	// Observed-map edges already carry the library's own world ids (names),
	// so they need no host→name join; an unauthorized one is still a portal.
	authorized := map[string]bool{"root": true}
	edges := []domain.Edge{
		{From: domain.Ref{World: "root", Path: "/a.md"}, To: domain.Ref{World: "ext.io", Path: "/b.md"}},
	}
	got, portals := worldEdges(edges, nil, authorized)
	if len(got) != 1 || got[0] != (domain.Edge{From: domain.Ref{World: "root"}, To: domain.Ref{World: "ext.io"}, Count: 1}) {
		t.Errorf("edges = %+v", got)
	}
	if !reflect.DeepEqual(portals, []string{"ext.io"}) {
		t.Errorf("portals = %+v", portals)
	}
}

func TestPortalLabel(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"soul.demarkus.io", "soul.demarkus.io", true},         // port-less → kept
		{"soul.demarkus.io:6309", "soul.demarkus.io", true},    // default port elided (collapses with the above)
		{"dev.example.org:6401", "dev.example.org:6401", true}, // explicit non-default port kept
		{"localhost", "", false},                               // dev/crawl artifacts → dropped
		{"localhost:6309", "", false},
		{"127.0.0.1:6401", "", false},               // IPv4 loopback
		{"0.0.0.0:6309", "", false},                 // unspecified
		{"[::1]:6309", "", false},                   // bracketed IPv6 loopback + port
		{"::1", "", false},                          // bare IPv6 loopback
		{"[::1]", "", false},                        // bracketed IPv6 loopback, no port
		{"cache.svc.cluster.local:6309", "", false}, // cluster-internal
		{"10.0.0.5:6309", "10.0.0.5", true},         // private IP KEPT (LAN federation)
		{"[2001:db8::5]:6309", "2001:db8::5", true}, // routable IPv6 KEPT
		{"secret:6309", "", false},                  // unauthorized world name, crawler-normalized → hidden
		{"secret", "", false},
		{"secret:6401", "secret:6401", true}, // explicit port: a direct host link
	}
	for _, c := range cases {
		got, ok := portalLabel(c.in)
		if got != c.want || ok != c.ok {
			t.Errorf("portalLabel(%q) = (%q, %v), want (%q, %v)", c.in, got, ok, c.want, c.ok)
		}
	}
}

func TestWorldEdgesCanonicalizesAndFiltersPortals(t *testing.T) {
	authorized := map[string]bool{"root": true}
	edges := []domain.Edge{
		// the same external host in port-less and explicit-port form → ONE portal.
		{From: domain.Ref{World: "root", Path: "/a.md"}, To: domain.Ref{World: "soul.demarkus.io", Path: "/x.md"}},
		{From: domain.Ref{World: "root", Path: "/b.md"}, To: domain.Ref{World: "soul.demarkus.io:6309", Path: "/y.md"}},
		// loopback / localhost / private / cluster-internal endpoints drop their edge.
		{From: domain.Ref{World: "root", Path: "/c.md"}, To: domain.Ref{World: "localhost", Path: "/z.md"}},
		{From: domain.Ref{World: "root", Path: "/d.md"}, To: domain.Ref{World: "localhost:6309", Path: "/z.md"}},
		{From: domain.Ref{World: "root", Path: "/e.md"}, To: domain.Ref{World: "127.0.0.1:6401", Path: "/z.md"}},
		{From: domain.Ref{World: "root", Path: "/f.md"}, To: domain.Ref{World: "cache.svc.cluster.local:6309", Path: "/z.md"}},
		// an explicit non-default port is a distinct, navigable portal → kept.
		{From: domain.Ref{World: "root", Path: "/g.md"}, To: domain.Ref{World: "dev.example.org:6401", Path: "/z.md"}},
		// a world name the reader may not read, as the hub export writes it → hidden.
		{From: domain.Ref{World: "root", Path: "/h.md"}, To: domain.Ref{World: "secret:6309", Path: "/plan.md"}},
	}
	gotEdges, portals := worldEdges(edges, nil, authorized)

	wantPortals := []string{"dev.example.org:6401", "soul.demarkus.io"}
	if !reflect.DeepEqual(portals, wantPortals) {
		t.Errorf("portals = %+v, want %+v", portals, wantPortals)
	}
	wantEdges := []domain.Edge{
		{From: domain.Ref{World: "root"}, To: domain.Ref{World: "dev.example.org:6401"}, Count: 1},
		{From: domain.Ref{World: "root"}, To: domain.Ref{World: "soul.demarkus.io"}, Count: 2}, // two hosts of one world roll up
	}
	if !reflect.DeepEqual(gotEdges, wantEdges) {
		t.Errorf("edges = %+v, want %+v", gotEdges, wantEdges)
	}
}

func TestFloorEnrichedWithHubEdgesAndPortals(t *testing.T) {
	gw := fakeGateway{
		worlds: []domain.WorldInfo{
			{Name: "root", URL: "mark://root.svc:6309"},
			{Name: "world-a", URL: "mark://world-a.svc:6309"},
		},
		raw:       domain.RawDocument{Body: lookupTable}, // Lookup → satellites
		fetchBody: map[string]string{hubGraphPath: "stub"},
	}
	svc := NewReadingService(gw, fakeRenderer{}, nil).WithHub("root", hubStubTopology)

	floor, err := svc.Floor(t.Context())
	if err != nil {
		t.Fatalf("Floor: %v", err)
	}
	// Two authorized worlds + one portal (wiki.example.org from the cross-host edge).
	var systems, portals int
	for _, w := range floor.Worlds {
		if w.Portal {
			portals++
		} else {
			systems++
		}
	}
	if systems != 2 || portals != 1 {
		t.Fatalf("systems=%d portals=%d, want 2/1 (%+v)", systems, portals, floor.Worlds)
	}
	// Edges: root→world-a and world-a→wiki.example.org, masked + joined.
	if len(floor.Edges) != 2 {
		t.Errorf("edges = %d, want 2 (%+v)", len(floor.Edges), floor.Edges)
	}
}

func TestFloorJoinsCrossWorldEdgeViaAddress(t *testing.T) {
	// Worlds carry their internal dial Address (mark_worlds' address column),
	// which is how the hub graph keys their nodes. A cross-world edge between
	// two authorized worlds must then join cluster-to-cluster (name→name) with
	// NO portal — the host↔name join the address column exists to enable.
	stub := stubGraphParser{edges: []domain.Edge{{
		From: domain.Ref{World: "world-a.world-a.svc:6309", Path: "/index.md"},
		To:   domain.Ref{World: "root.root.svc:6309", Path: "/index.md"},
		Type: domain.EdgeReference,
	}}}
	gw := fakeGateway{
		worlds: []domain.WorldInfo{
			{Name: "root", Address: "mark://root.root.svc:6309"},
			{Name: "world-a", Address: "mark://world-a.world-a.svc:6309"},
		},
		raw:       domain.RawDocument{Body: lookupTable},
		fetchBody: map[string]string{hubGraphPath: "stub"},
	}
	floor, err := NewReadingService(gw, fakeRenderer{}, nil).WithHub("root", stub).Floor(t.Context())
	if err != nil {
		t.Fatalf("Floor: %v", err)
	}
	if len(floor.Edges) != 1 ||
		floor.Edges[0] != (domain.Edge{From: domain.Ref{World: "world-a"}, To: domain.Ref{World: "root"}, Type: domain.EdgeReference, Count: 1}) {
		t.Errorf("edges = %+v, want one world-a→root (joined by address)", floor.Edges)
	}
	for _, w := range floor.Worlds {
		if w.Portal {
			t.Errorf("unexpected portal %q — crawl host should have joined its cluster", w.World.Name)
		}
	}
}

func TestFloorNoHubDegradesToBaseline(t *testing.T) {
	// No hub set → no fetch of a graph doc, no edges, no portals; the floor is
	// exactly the mark_worlds + lookup baseline.
	svc := NewReadingService(fakeGateway{
		worlds: []domain.WorldInfo{{Name: "root"}},
		raw:    domain.RawDocument{Body: lookupTable},
	}, fakeRenderer{}, nil)
	floor, err := svc.Floor(t.Context())
	if err != nil {
		t.Fatalf("Floor: %v", err)
	}
	if len(floor.Worlds) != 1 || floor.Worlds[0].Portal || floor.Edges != nil {
		t.Errorf("baseline floor changed: %+v edges=%+v", floor.Worlds, floor.Edges)
	}
}

func TestNeighborhoodUnionsHubEdgesOnAColdPod(t *testing.T) {
	// Nothing observed yet (a fresh pod): the hub's reference edges still
	// answer in both directions; an edge touching the external wiki host is a
	// portal and stays out; a containment edge is not a reference.
	stub := stubGraphParser{edges: append(hubStubTopology.edges,
		domain.Edge{From: domain.Ref{World: "wiki.example.org", Path: "/notes.md"}, To: domain.Ref{World: "world-a.svc:6309", Path: "/guide.md"}, Type: domain.EdgeReference},
		domain.Edge{From: domain.Ref{World: "world-a.svc:6309", Path: "/"}, To: domain.Ref{World: "world-a.svc:6309", Path: "/guide.md"}, Type: domain.EdgeContainment},
	)}
	var called string
	gw := fakeGateway{
		worlds: []domain.WorldInfo{
			{Name: "root", URL: "mark://root.svc:6309"},
			{Name: "world-a", URL: "mark://world-a.svc:6309"},
		},
		fetchBody: map[string]string{hubGraphPath: "stub"},
		called:    &called,
	}
	svc := NewReadingService(gw, fakeRenderer{}, nil).WithHub("root", stub)

	guide := domain.Ref{World: "world-a", Path: "/guide.md"}
	index := domain.Ref{World: "root", Path: "/index.md"}
	if got := svc.Backlinks(t.Context(), "world-a", "/guide.md"); !reflect.DeepEqual(got, []domain.Ref{index}) {
		t.Fatalf("cold backlinks = %+v, want [%+v]", got, index)
	}
	if n := svc.Neighborhood(t.Context(), "root", "/index.md"); !reflect.DeepEqual(n.Out, []domain.Ref{guide}) || n.In != nil {
		t.Errorf("cold neighborhood of the hub doc = %+v, want out [%+v], no in", n, guide)
	}

	// An observed edge unions in, sorted; the hub is not re-read within the TTL.
	svc.RecordLinks("world-a", "/faq.md", []domain.Ref{guide})
	called = ""
	got := svc.Backlinks(t.Context(), "world-a", "/guide.md")
	want := []domain.Ref{index, {World: "world-a", Path: "/faq.md"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("union backlinks = %+v, want %+v", got, want)
	}
	if called != "" {
		t.Errorf("hub re-read inside the TTL: %s", called)
	}
}

func TestHubGraphIsCachedPerReader(t *testing.T) {
	// The world list is a permission mask: reader B must not be served the
	// graph resolved for reader A, while A's own repeat read stays cached.
	var called string
	gw := fakeGateway{
		worlds:    []domain.WorldInfo{{Name: "root", URL: "mark://root.svc:6309"}},
		fetchBody: map[string]string{hubGraphPath: "stub"},
		called:    &called,
	}
	svc := NewReadingService(gw, fakeRenderer{}, nil).WithHub("root", hubStubTopology)
	a := port.WithReader(t.Context(), "session-a")
	b := port.WithReader(t.Context(), "session-b")

	svc.Neighborhood(a, "root", "/index.md")
	called = ""
	svc.Neighborhood(a, "root", "/index.md")
	if called != "" {
		t.Errorf("reader A re-read the hub inside the TTL: %s", called)
	}
	svc.Neighborhood(b, "root", "/index.md")
	if called == "" {
		t.Error("reader B was served reader A's cached hub graph")
	}
}

// TestNeighborhoodRemasksDurableEdges: the hub's edges are resolved when its
// cache fills, but the reader's world list refreshes on its own clock. A world
// revoked in between must drop from the durable layer with the new list.
func TestNeighborhoodRemasksDurableEdges(t *testing.T) {
	worlds := map[string][]domain.WorldInfo{"a": {
		{Name: "root", URL: "mark://root.svc:6309"},
		{Name: "world-a", URL: "mark://world-a.svc:6309"},
	}}
	gw := fakeGateway{worldsByReader: worlds, fetchBody: map[string]string{hubGraphPath: "stub"}}
	svc := NewReadingService(gw, fakeRenderer{}, nil).WithHub("root", hubStubTopology)
	ctx := port.WithReader(t.Context(), "a")
	guide := domain.Ref{World: "world-a", Path: "/guide.md"}

	if n := svc.Neighborhood(ctx, "root", "/index.md"); !reflect.DeepEqual(n.Out, []domain.Ref{guide}) {
		t.Fatalf("durable out = %+v, want [%+v]", n.Out, guide)
	}

	// world-a is revoked; the list refreshes while the hub graph stays cached.
	worlds["a"] = worlds["a"][:1]
	svc.hosts.invalidate(universe)
	if n := svc.Neighborhood(ctx, "root", "/index.md"); n.Out != nil {
		t.Errorf("revoked world still a durable neighbor: %+v", n.Out)
	}
	if in := svc.Backlinks(ctx, "world-a", "/guide.md"); in != nil {
		t.Errorf("revoked center still has durable backlinks: %+v", in)
	}
}

func TestWorldNamesAreTheReadersOwn(t *testing.T) {
	gw := fakeGateway{worldsByReader: map[string][]domain.WorldInfo{
		"a": {{Name: "team"}, {Name: "latebit"}},
		"b": {{Name: "root"}},
	}}
	svc := NewReadingService(gw, fakeRenderer{}, nil)
	for reader, want := range map[string][]string{"a": {"latebit", "team"}, "b": {"root"}} {
		t.Run(reader, func(t *testing.T) {
			got, err := svc.WorldNames(port.WithReader(t.Context(), reader))
			if err != nil || !slices.Equal(got, want) {
				t.Errorf("WorldNames = %v, %v; want %v", got, err, want)
			}
		})
	}
}

func TestWorldNamesSurfacesAFailedList(t *testing.T) {
	svc := NewReadingService(fakeGateway{worldsErr: domain.ErrUnauthorized}, fakeRenderer{}, nil)
	if names, err := svc.WorldNames(t.Context()); !errors.Is(err, domain.ErrUnauthorized) || names != nil {
		t.Errorf("WorldNames = %v, %v; want ErrUnauthorized", names, err)
	}
}

// TestWorldListReadOncePerReader: the floor, the world map, the hub join and
// the graph mask all need the reader's world list; inside hubTTL it costs
// one broker read, not one per consumer.
func TestWorldListReadOncePerReader(t *testing.T) {
	var lists int
	gw := fakeGateway{
		worlds:      []domain.WorldInfo{{Name: "root", URL: "mark://root.svc:6309"}},
		fetchBody:   map[string]string{hubGraphPath: "stub"},
		worldsCalls: &lists,
	}
	svc := NewReadingService(gw, fakeRenderer{}, nil).WithHub("root", hubStubTopology)
	ctx := port.WithReader(t.Context(), "session-a")

	if _, err := svc.Floor(ctx); err != nil {
		t.Fatalf("Floor: %v", err)
	}
	if _, err := svc.WorldMap(ctx, "root"); err != nil {
		t.Fatalf("WorldMap: %v", err)
	}
	svc.Neighborhood(ctx, "root", "/index.md")
	if _, err := svc.WorldNames(ctx); err != nil {
		t.Fatalf("WorldNames: %v", err)
	}
	if lists != 1 {
		t.Errorf("world list read %d times, want 1", lists)
	}
}

func TestHostOfAcceptsMarkURLAndBareHost(t *testing.T) {
	for name, tc := range map[string]struct{ in, want string }{
		"mark URL":       {"mark://Root.svc:6309/index.md", "root.svc:6309"},
		"bare host":      {"root.svc:6309", "root.svc:6309"},
		"trailing slash": {"world-a.svc:6309/", "world-a.svc:6309"},
		"other scheme":   {"https://root.svc:6309", ""},
		"empty":          {"", ""},
	} {
		t.Run(name, func(t *testing.T) {
			if got := hostOf(tc.in); got != tc.want {
				t.Errorf("hostOf(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestHubGraphDoesNotCacheWithoutAWorldList(t *testing.T) {
	// A failed world list leaves nothing resolvable; serving that for a whole
	// TTL would blank durable edges, so the next call reads again.
	var called string
	gw := fakeGateway{
		worldsErr: errTest,
		fetchBody: map[string]string{hubGraphPath: "stub"},
		called:    &called,
	}
	svc := NewReadingService(gw, fakeRenderer{}, nil).WithHub("root", hubStubTopology)
	svc.Neighborhood(t.Context(), "root", "/index.md")
	called = ""
	svc.Neighborhood(t.Context(), "root", "/index.md")
	if called == "" {
		t.Error("an incomplete hub graph was cached")
	}
}
