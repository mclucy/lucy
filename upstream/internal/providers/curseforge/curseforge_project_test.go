package curseforge

import (
	"errors"
	"testing"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/upstream"
)

func TestResolveSlugRequiresExactProject(t *testing.T) {
	response := searchResponse{Data: []modResponse{
		{ID: 1, Slug: "example-mod"},
		{ID: 2, Slug: "example_mod"},
	}}
	for _, slug := range []catalog.Name{"example-mod", "example_mod"} {
		got, err := response.exactSlug(slug)
		if err != nil || got.Slug != slug.String() {
			t.Fatalf("exactSlug(%q) = %+v, %v", slug, got, err)
		}
	}
	response.Data = response.Data[:1]
	if _, err := response.exactSlug("example_mod"); !errors.Is(err, upstream.ErrProjectNotFound) {
		t.Fatalf("mismatched single hit: got %v, want a miss", err)
	}
	response.Data = append(response.Data, modResponse{ID: 3, Slug: "example-mod"})
	if _, err := response.exactSlug("example-mod"); err == nil || errors.Is(err, upstream.ErrProjectNotFound) {
		t.Fatalf("duplicate slug: got %v, want ambiguity", err)
	}
}
