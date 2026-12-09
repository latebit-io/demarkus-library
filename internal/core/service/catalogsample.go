package service

import (
	"context"
	"fmt"

	"github.com/latebit-io/demarkus-library/internal/core/domain"
)

// sampleCatalog reads a world's top limit documents and its size.
func (s *ReadingService) sampleCatalog(ctx context.Context, world string, limit int) ([]domain.FloorDoc, domain.CatalogSize, error) {
	// The extra row detects a catalog larger than limit.
	raw, err := s.world.Lookup(ctx, world, domain.LookupQuery{Scope: "/", Query: "*", Limit: limit + 1})
	if err != nil {
		return nil, domain.CatalogSize{}, fmt.Errorf("sample catalog of %s: %w", world, err)
	}
	docs := parseCatalogTable(raw.Body, limit+1)
	size := domain.CatalogSize{Total: metaCount(raw.Metadata, "total")}
	if len(docs) > limit {
		docs, size.Truncated = docs[:limit], true
	}
	return docs, size, nil
}
