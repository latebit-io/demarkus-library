package service

import (
	"fmt"
	"strings"
	"testing"

	"github.com/latebit-io/demarkus-library/internal/core/domain"
)

// catalogRows is a lookup table of n documents.
func catalogRows(n int) string {
	var table strings.Builder
	table.WriteString("| Path | Importance | Title | Tags |\n|---|---|---|---|\n")
	for i := range n {
		fmt.Fprintf(&table, "| /d%d.md | 0.5 | D%d | x |\n", i, i)
	}
	return table.String()
}

func TestSampleCatalog(t *testing.T) {
	t.Parallel()

	const limit = 3
	for _, tt := range []struct {
		name     string
		rows     int
		total    string // the lookup's total header; "" when absent
		wantDocs int
		want     domain.CatalogSize
	}{
		{name: "catalog fits the sample", rows: limit, wantDocs: limit},
		{name: "catalog exceeds the sample", rows: limit + 1, wantDocs: limit, want: domain.CatalogSize{Truncated: true}},
		{name: "server reports the total", rows: limit + 1, total: "4321", wantDocs: limit, want: domain.CatalogSize{Truncated: true, Total: 4321}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var gotLimit int
			svc := NewReadingService(fakeGateway{limit: &gotLimit,
				raw: domain.RawDocument{Body: catalogRows(tt.rows), Metadata: map[string]string{"total": tt.total}},
			}, fakeRenderer{}, nil)
			docs, size, err := svc.sampleCatalog(t.Context(), "big", limit)
			if err != nil {
				t.Fatalf("sampleCatalog: %v", err)
			}
			if len(docs) != tt.wantDocs || size != tt.want {
				t.Errorf("docs = %d, size = %+v; want %d, %+v", len(docs), size, tt.wantDocs, tt.want)
			}
			if gotLimit != limit+1 {
				t.Errorf("lookup limit = %d, want %d", gotLimit, limit+1)
			}
		})
	}
}

func TestCatalogViewsCarryTheSize(t *testing.T) {
	t.Parallel()

	want := domain.CatalogSize{Truncated: true, Total: 4321}
	svc := NewReadingService(fakeGateway{
		worlds: []domain.WorldInfo{{Name: "big"}},
		raw:    domain.RawDocument{Body: catalogRows(worldMapMaxDocs + 1), Metadata: map[string]string{"total": "4321"}},
	}, fakeRenderer{}, nil)

	floor, err := svc.Floor(t.Context())
	if err != nil {
		t.Fatalf("Floor: %v", err)
	}
	if got := floor.Worlds[0].CatalogSize; got != want {
		t.Errorf("floor size = %+v, want %+v", got, want)
	}

	wm, err := svc.WorldMap(t.Context(), "big")
	if err != nil {
		t.Fatalf("WorldMap: %v", err)
	}
	if wm.CatalogSize != want {
		t.Errorf("world map size = %+v, want %+v", wm.CatalogSize, want)
	}
}
