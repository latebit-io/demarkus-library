package domain

// CatalogSize is what a capped read learned of a catalog.
type CatalogSize struct {
	// Truncated marks a read cut at its cap.
	Truncated bool
	// Total is the readable document count; 0 when unreported.
	Total int
}

// DocCount prefers Total, else the sampled count, marked when cut.
func (s CatalogSize) DocCount(sampled int) (count int, atLeast bool) {
	if s.Total > 0 {
		return s.Total, false
	}
	return sampled, s.Truncated
}
