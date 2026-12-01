package input

import (
	"slices"
	"testing"

	"github.com/mclucy/lucy/catalog"
)

func TestProjectNameCandidatesKeepWrittenSpellingFirst(t *testing.T) {
	tests := []struct {
		name    string
		written string
		want    []catalog.Name
	}{
		{
			name:    "underscore slug",
			written: "example_mod",
			want:    []catalog.Name{"example_mod", "example-mod"},
		},
		{
			name:    "hyphen slug",
			written: "example-mod",
			want:    []catalog.Name{"example-mod", "example_mod"},
		},
		{
			name:    "display name",
			written: "Example Mod",
			want: []catalog.Name{
				"Example Mod",
				"example-mod",
				"example_mod",
			},
		},
		{
			name:    "project id",
			written: "AANobbMI",
			want:    []catalog.Name{"AANobbMI"},
		},
		{
			name:    "mixed-case id",
			written: "AbCd1234",
			want:    []catalog.Name{"AbCd1234"},
		},
		{
			name:    "mixed-case slug",
			written: "Example-Mod",
			want: []catalog.Name{
				"Example-Mod",
				"example-mod",
				"example_mod",
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := ProjectNameCandidates(test.written)
			if !slices.Equal(got, test.want) {
				t.Fatalf(
					"ProjectNameCandidates(%q) = %v, want %v",
					test.written,
					got,
					test.want,
				)
			}
		})
	}
}
