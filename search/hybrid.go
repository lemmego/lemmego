package search

import "context"

// HybridSearcher is an optional engine capability for combining keyword and
// vector retrieval in one ranked result set.
type HybridSearcher interface {
	HybridSearch(ctx context.Context, req SearchRequest) (HybridResult, error)
}

// HybridHit is a keyword/vector result. VectorDistance is nil when the engine
// returned the document from its keyword branch without a vector match.
type HybridHit struct {
	RawHit
	VectorDistance *float64
}

// HybridResult is one source's combined keyword and vector answer.
type HybridResult struct {
	Hits []HybridHit
	More bool
}
