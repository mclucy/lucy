package search

import (
	"cmp"
	"slices"

	"github.com/mclucy/lucy/internal/cli/completion"
	"github.com/mclucy/lucy/upstream"
)

// Sort is the user-facing sort order for `lucy search` results. It is
// applied consumer-side to items already returned by providers, which always
// return their own default (relevance) order.
type Sort string

const (
	SortRelevance Sort = "relevance"
	SortDownloads Sort = "downloads"
	SortNewest    Sort = "newest"
)

func (s Sort) Valid() bool {
	switch s {
	case SortRelevance, SortDownloads, SortNewest:
		return true
	}
	return false
}

// applySearchSort reorders items in each response according to s. Relevance
// preserves the provider's order, and unrecognized sorts leave it in place.
func applySearchSort(results []upstream.SearchResponse, s Sort) {
	var compare func(a, b upstream.SearchResult) int
	switch s {
	case SortDownloads:
		compare = func(a, b upstream.SearchResult) int {
			return cmp.Compare(b.Downloads, a.Downloads)
		}
	case SortNewest:
		compare = func(a, b upstream.SearchResult) int {
			return b.LastUpdated.Compare(a.LastUpdated)
		}
	case SortRelevance:
		return
	default:
		return
	}
	for _, response := range results {
		slices.SortStableFunc(response.Items, compare)
	}
}

func StaticSortCandidates() []completion.CompletionCandidate {
	return []completion.CompletionCandidate{
		{Value: string(SortRelevance), Description: "Sort by relevance"},
		{Value: string(SortDownloads), Description: "Sort by download count"},
		{Value: string(SortNewest), Description: "Sort by newest"},
	}
}
