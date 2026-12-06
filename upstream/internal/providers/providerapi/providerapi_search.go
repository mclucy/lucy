package providerapi

import (
	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/upstream"
)

// SearchEntry converts one catalogue entry into a domain search hit. ok is
// false when the entry is not installable and must be skipped.
type SearchEntry interface {
	SearchHit(source catalog.Provider) (upstream.SearchResult, bool)
}

// SearchResults maps catalogue entries into one provider search response.
func SearchResults[T SearchEntry](
	source catalog.Provider,
	entries []T,
) upstream.SearchResponse {
	response := upstream.SearchResponse{
		Provider: source,
		Items:    make([]upstream.SearchResult, 0, len(entries)),
	}
	for _, entry := range entries {
		hit, ok := entry.SearchHit(source)
		if !ok {
			continue
		}
		response.Items = append(response.Items, hit)
	}
	return response
}
