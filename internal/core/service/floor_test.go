package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/latebit-io/demarkus-library/internal/core/domain"
)

const lookupTable = `
# Lookup matches for "*" in /

| Path | Importance | Title | Tags |
|------|------------|-------|------|
| /index.md | 0.95 | demarkus\-soul | index,hub,status:accepted |
| /adr/0005.md | 0.90 | ADR 0005 | adr, decision |
| /scratch/x.md | 0.10 |  | scratch, status:wip |
`

func TestParseCatalogTable(t *testing.T) {
	docs := parseCatalogTable(lookupTable, 10)
	if len(docs) != 3 {
		t.Fatalf("docs = %d, want 3 (%+v)", len(docs), docs)
	}
	if docs[0].Path != "/index.md" || docs[0].Importance != 0.95 || docs[0].Title != "demarkus-soul" {
		t.Errorf("docs[0] = %+v (escaped markdown must be unescaped)", docs[0])
	}
	if docs[0].Status != "accepted" {
		t.Errorf("docs[0].Status = %q, want accepted (status: tag axis)", docs[0].Status)
	}
	if docs[1].Status != "draft" {
		t.Errorf("docs[1].Status = %q, want draft (unlabeled)", docs[1].Status)
	}
	// Empty title falls back to the path basename.
	if docs[2].Title != "x" || docs[2].Status != "wip" {
		t.Errorf("docs[2] = %+v", docs[2])
	}

	if got := parseCatalogTable(lookupTable, 2); len(got) != 2 {
		t.Errorf("limit not applied: %d", len(got))
	}
	if got := parseCatalogTable("status: ok\n\nno table here", 5); got != nil {
		t.Errorf("tableless body should yield nil, got %v", got)
	}
}

func TestParseCatalogRowsQualifiedAndEscaped(t *testing.T) {
	body := `| Path | Importance | Title | Tags |
|---|---|---|---|
| mark://root/notes/a.md | 0.80 | A \| B | guide,status:accepted |
| /unqualified.md | 0.70 | Invalid | guide |
| https://root/invalid.md | 0.60 | Invalid | guide |`
	rows := parseCatalogRows(body, "", true, 10)
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want 1 (%+v)", len(rows), rows)
	}
	if rows[0].World != "root" || rows[0].Path != "/notes/a.md" || rows[0].Title != "A | B" || rows[0].Status != "accepted" {
		t.Errorf("row = %+v", rows[0])
	}
}

func TestFloorAssemblesWorlds(t *testing.T) {
	svc := NewReadingService(fakeGateway{
		worlds: []domain.WorldInfo{{Name: "team-a", URL: "mark://a"}, {Name: "team-b"}},
		raw:    domain.RawDocument{Body: lookupTable},
	}, fakeRenderer{}, nil)

	floor, err := svc.Floor(t.Context())
	if err != nil {
		t.Fatalf("Floor: %v", err)
	}
	if len(floor.Worlds) != 2 {
		t.Fatalf("worlds = %d", len(floor.Worlds))
	}
	if floor.Worlds[0].World.Name != "team-a" || len(floor.Worlds[0].Docs) != 3 {
		t.Errorf("world 0 = %+v", floor.Worlds[0])
	}

	// FloorCached serves the stored copy without touching the gateway.
	var called string
	svc2 := NewReadingService(fakeGateway{called: &called,
		worlds: []domain.WorldInfo{{Name: "team-a"}},
		raw:    domain.RawDocument{Body: lookupTable}}, fakeRenderer{}, nil)
	if _, err := svc2.Floor(t.Context()); err != nil {
		t.Fatalf("Floor: %v", err)
	}
	called = ""
	if _, err := svc2.FloorCached(t.Context()); err != nil {
		t.Fatalf("FloorCached: %v", err)
	}
	if called != "" {
		t.Errorf("FloorCached hit the gateway: %s", called)
	}
}

// The floor samples each catalog; one row past the sample marks it larger, so
// the universe can say "at least" rather than a wrong exact count.
func TestFloorMarksTruncatedCatalogs(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name      string
		rows      int
		total     string // the lookup's total header; "" when absent
		wantDocs  int
		truncated bool
		wantTotal int
	}{
		{name: "catalog fits the sample", rows: floorSample, wantDocs: floorSample},
		{name: "catalog exceeds the sample", rows: floorSample + 1, wantDocs: floorSample, truncated: true},
		{name: "server reports the total", rows: floorSample + 1, total: "4321", wantDocs: floorSample, truncated: true, wantTotal: 4321},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var table strings.Builder
			table.WriteString("| Path | Importance | Title | Tags |\n|---|---|---|---|\n")
			for i := range tt.rows {
				fmt.Fprintf(&table, "| /d%d.md | 0.5 | D%d | x |\n", i, i)
			}
			var limit int
			svc := NewReadingService(fakeGateway{limit: &limit,
				worlds: []domain.WorldInfo{{Name: "big"}},
				raw:    domain.RawDocument{Body: table.String(), Metadata: map[string]string{"total": tt.total}},
			}, fakeRenderer{}, nil)
			floor, err := svc.Floor(t.Context())
			if err != nil {
				t.Fatalf("Floor: %v", err)
			}
			got := floor.Worlds[0]
			if len(got.Docs) != tt.wantDocs || got.Truncated != tt.truncated || got.Total != tt.wantTotal {
				t.Errorf("docs = %d, truncated = %v, total = %d; want %d, %v, %d", len(got.Docs), got.Truncated, got.Total, tt.wantDocs, tt.truncated, tt.wantTotal)
			}
			if limit != floorSample+1 {
				t.Errorf("lookup limit = %d, want %d", limit, floorSample+1)
			}
		})
	}
}

func TestFloorReusesWithinTTL(t *testing.T) {
	// The floor's broker fan-out is heavy, so a focused rebuild within floorTTL
	// serves the cache instead of re-hitting the gateway (the rate-limit fix).
	var called string
	svc := NewReadingService(fakeGateway{called: &called,
		worlds: []domain.WorldInfo{{Name: "team-a"}},
		raw:    domain.RawDocument{Body: lookupTable}}, fakeRenderer{}, nil)
	clk := time.Unix(1000, 0)
	svc.floor.now = func() time.Time { return clk }

	if _, err := svc.Floor(t.Context()); err != nil {
		t.Fatalf("Floor (build): %v", err)
	}
	called = ""
	clk = clk.Add(floorTTL / 2) // still inside the window
	if _, err := svc.Floor(t.Context()); err != nil {
		t.Fatalf("Floor (cached): %v", err)
	}
	if called != "" {
		t.Errorf("focused Floor rebuilt within TTL (hit gateway.%s); should serve cache", called)
	}
}

func TestFloorEmptyWhenNoWorldsDoesNotLeakPortals(t *testing.T) {
	// An identity authorized for zero worlds must get an empty floor — NOT
	// portal nodes synthesized from the hub graph, which would leak world
	// names + internal addresses. The hub graph carries an edge; the guard
	// must suppress topology enrichment when there are no visible worlds.
	svc := NewReadingService(fakeGateway{
		worlds:    nil, // mark_worlds returns no worlds for this identity
		fetchBody: map[string]string{"/graph.md": "stub"},
	}, fakeRenderer{}, nil).WithHub("root", stubGraphParser{edges: []domain.Edge{{
		From: domain.Ref{World: "world-a", Path: "/index.md"},
		To:   domain.Ref{World: "secret.example", Path: "/index.md"},
		Type: domain.EdgeReference,
	}}})

	floor, err := svc.Floor(t.Context())
	if err != nil {
		t.Fatalf("Floor: %v", err)
	}
	if len(floor.Worlds) != 0 {
		t.Errorf("floor.Worlds = %+v, want empty (no portals leaked to a zero-world identity)", floor.Worlds)
	}
	if len(floor.Edges) != 0 {
		t.Errorf("floor.Edges = %+v, want none", floor.Edges)
	}
}

func TestFloorRebuildsAfterTTL(t *testing.T) {
	var called string
	svc := NewReadingService(fakeGateway{called: &called,
		worlds: []domain.WorldInfo{{Name: "team-a"}},
		raw:    domain.RawDocument{Body: lookupTable}}, fakeRenderer{}, nil)
	clk := time.Unix(1000, 0)
	svc.floor.now = func() time.Time { return clk }

	if _, err := svc.Floor(t.Context()); err != nil {
		t.Fatalf("Floor (build): %v", err)
	}
	called = ""
	clk = clk.Add(floorTTL + time.Second) // window elapsed
	if _, err := svc.Floor(t.Context()); err != nil {
		t.Fatalf("Floor (rebuild): %v", err)
	}
	if called == "" {
		t.Error("focused Floor did not rebuild after the TTL window elapsed")
	}
}

func TestFloorServesStaleThroughTransientError(t *testing.T) {
	// A transient gateway failure (a rate-limit blip, a flapping world) must
	// fall back to the last-good floor, not error the whole universe view.
	svc := NewReadingService(fakeGateway{worldsErr: errors.New("status 429: rate limit exceeded")},
		fakeRenderer{}, nil)
	clk := time.Unix(1000, 0)
	svc.floor.now = func() time.Time { return clk }
	svc.floor.put(t.Context(), universe, 0, domain.Floor{Worlds: []domain.FloorWorld{{World: domain.WorldInfo{Name: "last-good"}}}})
	clk = clk.Add(floorTTL + time.Second) // force a rebuild attempt, which fails

	floor, err := svc.Floor(t.Context())
	if err != nil {
		t.Fatalf("transient error should fall back to stale, got err: %v", err)
	}
	if len(floor.Worlds) != 1 || floor.Worlds[0].World.Name != "last-good" {
		t.Errorf("floor = %+v, want the stale last-good cache", floor.Worlds)
	}
}

func TestFloorUnauthorizedNeverServesStale(t *testing.T) {
	// ErrUnauthorized is the reader's identity dying — it must surface as a
	// re-login, never a stale render, even with a cache present.
	svc := NewReadingService(fakeGateway{worldsErr: domain.ErrUnauthorized}, fakeRenderer{}, nil)
	clk := time.Unix(1000, 0)
	svc.floor.now = func() time.Time { return clk }
	svc.floor.put(t.Context(), universe, 0, domain.Floor{Worlds: []domain.FloorWorld{{World: domain.WorldInfo{Name: "last-good"}}}})
	clk = clk.Add(floorTTL + time.Second)

	if _, err := svc.Floor(t.Context()); !errors.Is(err, domain.ErrUnauthorized) {
		t.Errorf("err = %v, want ErrUnauthorized (re-login, not stale)", err)
	}
}

func TestFloorWorldErrorIsTombstoneNotFailure(t *testing.T) {
	// A world whose catalog read fails (old server rejecting "*", or
	// unreachable) renders dimmed, not dropped — and never kills the floor.
	svc := NewReadingService(fakeGateway{
		worlds: []domain.WorldInfo{{Name: "old-world"}},
		err:    errors.New("bad request: query must be at least 2 characters"),
	}, fakeRenderer{}, nil)

	floor, err := svc.Floor(t.Context())
	if err != nil {
		t.Fatalf("Floor: %v", err)
	}
	if len(floor.Worlds) != 1 || !floor.Worlds[0].Err || floor.Worlds[0].Docs != nil {
		t.Errorf("floor = %+v, want one tombstoned world", floor.Worlds)
	}
}

func TestFloorUnauthorizedPropagates(t *testing.T) {
	svc := NewReadingService(fakeGateway{
		worlds: []domain.WorldInfo{{Name: "team-a"}},
		err:    domain.ErrUnauthorized,
	}, fakeRenderer{}, nil)
	if _, err := svc.Floor(t.Context()); !errors.Is(err, domain.ErrUnauthorized) {
		t.Errorf("err = %v, want ErrUnauthorized (re-login, not tombstone)", err)
	}

	svc = NewReadingService(fakeGateway{worldsErr: domain.ErrUnauthorized}, fakeRenderer{}, nil)
	if _, err := svc.Floor(context.Background()); !errors.Is(err, domain.ErrUnauthorized) {
		t.Errorf("worlds err = %v, want ErrUnauthorized", err)
	}
}
