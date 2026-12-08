package service

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/latebit-io/demarkus-library/internal/core/domain"
)

// defaultCatalogHits caps a catalog search that names no limit: enough to
// rank, few enough to read.
const defaultCatalogHits = 25

// Lookup implements port.Catalog: a ranked LOOKUP over one world, or every
// readable world when q.World is empty, parsed into hits. A partial universe
// answer returns its hits alongside a *domain.PartialLookupError.
func (s *ReadingService) Lookup(ctx context.Context, q domain.CatalogQuery) (domain.CatalogResult, error) {
	lq := domain.LookupQuery{Scope: "/", Query: q.Query, Limit: q.Limit, Match: q.Match}
	var filter []string
	if q.Tag != "" {
		filter = append(filter, "tag="+q.Tag)
		if lq.Query == "" {
			lq.Query = q.Tag // the filter narrows; the query still ranks
		}
	}
	if !q.Since.IsZero() {
		filter = append(filter, "modified-after="+q.Since.UTC().Format(time.RFC3339))
		if lq.Query == "" {
			lq.Query = "*" // everything changed since, importance order
		}
	}
	lq.Filter = strings.Join(filter, ",")
	if lq.Query == "" {
		return domain.CatalogResult{}, errors.New("lookup: a query, a tag, or a since time is required")
	}
	if lq.Limit <= 0 {
		lq.Limit = defaultCatalogHits
	}

	var raw domain.RawDocument
	var err error
	if q.World == "" {
		raw, err = s.world.LookupAll(ctx, lq)
	} else {
		raw, err = s.world.Lookup(ctx, q.World, lq)
	}
	if err != nil {
		return domain.CatalogResult{}, fmt.Errorf("lookup %q: %w", lq.Query, err)
	}

	fallbackWorld, qualifiedOnly := q.World, false
	if q.World == "" {
		fallbackWorld, qualifiedOnly = raw.Source, raw.Source == ""
	}
	result := domain.CatalogResult{BodyMatched: raw.Metadata["match"] == domain.MatchBody}
	rows := parseCatalogRows(raw.Body, fallbackWorld, qualifiedOnly, lq.Limit)
	for i := range rows {
		row := &rows[i]
		result.Hits = append(result.Hits, domain.CatalogHit{
			World: row.World, Path: row.Path,
			Anchor:     row.Anchor,
			Title:      row.Title,
			Tags:       row.Tags,
			Status:     row.Status,
			Importance: row.Importance,
			Snippet:    row.Snippet,
		})
	}
	return result, partialLookup(raw)
}

// Versions implements port.Catalog: the edition list as the world writes it.
func (s *ReadingService) Versions(ctx context.Context, world, path string) (domain.RawDocument, error) {
	raw, err := s.world.Versions(ctx, world, path)
	if err != nil {
		return domain.RawDocument{}, fmt.Errorf("versions %s%s: %w", world, path, err)
	}
	return raw, nil
}

// partialLookup reads a universe LOOKUP's partial status: nil when every world
// answered, else which failed, so absence there is never read as authoritative.
func partialLookup(raw domain.RawDocument) error {
	if raw.Metadata["status"] != "partial" {
		return nil
	}
	return &domain.PartialLookupError{
		Failed:       metaCount(raw.Metadata, "failed"),
		Worlds:       metaCount(raw.Metadata, "worlds"),
		FailedWorlds: parseLookupFailureWorlds(raw.Body),
	}
}

// metaCount reads a count header; 0 when absent or malformed.
func metaCount(meta map[string]string, key string) int {
	count, err := strconv.Atoi(meta[key])
	if err != nil || count < 0 {
		return 0
	}
	return count
}
