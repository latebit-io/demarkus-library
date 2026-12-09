package domain

import "testing"

func TestCatalogSizeDocCount(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name        string
		size        CatalogSize
		wantCount   int
		wantAtLeast bool
	}{
		{name: "whole catalog read", size: CatalogSize{}, wantCount: 7},
		{name: "cut without a total", size: CatalogSize{Truncated: true}, wantCount: 7, wantAtLeast: true},
		{name: "reported total wins", size: CatalogSize{Truncated: true, Total: 900}, wantCount: 900},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			count, atLeast := tt.size.DocCount(7)
			if count != tt.wantCount || atLeast != tt.wantAtLeast {
				t.Errorf("DocCount(7) = %d, %v; want %d, %v", count, atLeast, tt.wantCount, tt.wantAtLeast)
			}
		})
	}
}
