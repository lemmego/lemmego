package search

import "context"

// SemanticSearcher is an optional engine capability for nearest-neighbor
// retrieval over vectors or provider-managed embeddings.
//
// Kept separate from Engine because most search backends do not support vector
// retrieval. A caller can choose semantic search when the engine implements
// this interface, and retain its normal keyword path otherwise.
type SemanticSearcher interface {
	SemanticSearch(ctx context.Context, req SearchRequest) (SemanticResult, error)
}

// SemanticHit is a semantic result and its distance from the query vector.
//
// Lower distances are closer matches. Unlike RawHit.Rank, Distance has no
// cross-engine scale and must not be compared between providers or fields.
type SemanticHit struct {
	RawHit
	Distance float64
}

// SemanticResult is one source's vector-search answer.
type SemanticResult struct {
	Hits []SemanticHit
	More bool
}
