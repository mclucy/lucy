package search

import (
	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/internal/cli"
	"github.com/mclucy/lucy/upstream"
)

// searchResultDocument is the JSON wire shape for one provider's results.
type searchResultDocument struct {
	Provider catalog.Provider        `json:"provider"`
	Items    []upstream.SearchResult `json:"items"`
}

var searchJSON cli.JSONResult[[]searchResultDocument]

func newSearchResultDocuments(
	results []upstream.SearchResponse,
) []searchResultDocument {
	if results == nil {
		return nil
	}
	documents := make([]searchResultDocument, len(results))
	for i, result := range results {
		documents[i] = searchResultDocument{
			Provider: result.Provider,
			Items:    result.Items,
		}
	}
	return documents
}
