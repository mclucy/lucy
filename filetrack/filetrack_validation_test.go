package filetrack

import (
	"testing"

	documentpkg "github.com/mclucy/lucy/document"
)

func TestSelectFiles(t *testing.T) {
	t.Parallel()
	declared := []documentpkg.TrackedFile{
		{Path: "a.txt", Policy: documentpkg.Observed{Hash: behaviorDigest([]byte("a"))}},
		{Path: "b.txt", Policy: documentpkg.Recoverable{Hash: behaviorDigest([]byte("b")), URL: "https://example.com/b.txt", Drift: documentpkg.DriftAllowed}},
		{Path: "c.txt"},
	}
	tests := []struct {
		name     string
		request  Request
		paths    []string
		selected []string
		skipped  []string
		wantErr  bool
	}{
		{
			name:     "deduplicates explicit paths",
			request:  UpdateRequest{Selection: Paths{"a.txt", "a.txt"}},
			paths:    []string{"a.txt", "a.txt"},
			selected: []string{"a.txt"},
		},
		{
			name:    "rejects tracked path",
			request: TrackRequest{Paths: []string{"a.txt"}, Policy: TrackObserved{}},
			paths:   []string{"a.txt"},
			wantErr: true,
		},
		{
			name:    "rejects untracked path",
			request: UpdateRequest{Selection: Paths{"missing.txt"}},
			paths:   []string{"missing.txt"},
			wantErr: true,
		},
		{
			name:     "all update selects everything",
			request:  UpdateRequest{Selection: All{}},
			selected: []string{"a.txt", "b.txt", "c.txt"},
		},
		{
			name:     "all update from source skips files without a URL",
			request:  UpdateRequest{Selection: All{}, FromSource: true},
			selected: []string{"b.txt"},
			skipped:  []string{"a.txt", "c.txt"},
		},
		{
			name:     "all recover skips presence-only files",
			request:  RecoverRequest{Selection: All{}},
			selected: []string{"a.txt", "b.txt"},
			skipped:  []string{"c.txt"},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			selected, skipped, err := selectFiles(declared, test.request, test.paths)
			if test.wantErr {
				if err == nil {
					t.Fatalf("selectFiles(%+v) accepted an invalid request", test.request)
				}
				return
			}
			if err != nil {
				t.Fatalf("selectFiles(%+v) = %v", test.request, err)
			}
			if len(selected) != len(test.selected) {
				t.Fatalf("selected = %v, want %v", selected, test.selected)
			}
			for i := range test.selected {
				if selected[i] != test.selected[i] {
					t.Fatalf("selected = %v, want %v", selected, test.selected)
				}
			}
			if len(skipped) != len(test.skipped) {
				t.Fatalf("skipped = %v, want %v", skipped, test.skipped)
			}
			for i := range test.skipped {
				if skipped[i] != test.skipped[i] {
					t.Fatalf("skipped = %v, want %v", skipped, test.skipped)
				}
			}
		})
	}
}
