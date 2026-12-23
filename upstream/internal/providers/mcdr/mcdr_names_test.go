package mcdr

import (
	"testing"

	"github.com/mclucy/lucy/catalog"
)

func TestSearchResultsKeepPluginID(t *testing.T) {
	results := mcdrSearchResult{"foo__bar", "foo_bar", "foo_", "foo-bar"}.
		ToSearchResults(catalog.ProviderMCDR)
	want := []string{"foo__bar", "foo_bar", "foo_"}
	if len(results.Items) != len(want) {
		t.Fatalf("items = %+v, want %v", results.Items, want)
	}
	for i, id := range want {
		item := results.Items[i]
		if item.Reference != "mcdr:"+id || item.ProjectID != id {
			t.Errorf("item = %+v, want literal catalogue id %q", item, id)
		}
	}
}
