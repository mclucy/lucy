package curseforge

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/mclucy/lucy/catalog"
)

type projectSlugLookup struct {
	calls  []catalog.Name
	exists map[catalog.Name]bool
	fail   error
}

func (l *projectSlugLookup) lookup(
	_ context.Context,
	slug catalog.Name,
) (string, error) {
	l.calls = append(l.calls, slug)
	if l.fail != nil {
		return "", l.fail
	}
	if !l.exists[slug] {
		return "", fmt.Errorf("%w: %s", ErrProjectNotFound, slug)
	}
	return slug.String(), nil
}

func TestResolveProjectCandidatesTriesWrittenSlugFirst(t *testing.T) {
	tests := []struct {
		name    string
		written catalog.Name
		exists  map[catalog.Name]bool
		value   catalog.Name
		calls   []catalog.Name
	}{
		{
			name:    "underscore slug hits as written",
			written: "example_mod",
			exists:  map[catalog.Name]bool{"example_mod": true},
			value:   "example_mod",
			calls:   []catalog.Name{"example_mod"},
		},
		{
			name:    "hyphen alias reaches underscore slug",
			written: "example-mod",
			exists:  map[catalog.Name]bool{"example_mod": true},
			value:   "example_mod",
			calls:   []catalog.Name{"example-mod", "example_mod"},
		},
		{
			name:    "underscore alias reaches hyphen slug",
			written: "example_mod",
			exists:  map[catalog.Name]bool{"example-mod": true},
			value:   "example-mod",
			calls:   []catalog.Name{"example_mod", "example-mod"},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			lookup := &projectSlugLookup{exists: test.exists}
			got, err := resolveProjectCandidates(
				context.Background(),
				test.written,
				lookup.lookup,
			)
			if err != nil {
				t.Fatalf("resolveProjectCandidates(%q): %v", test.written, err)
			}
			if got != test.value.String() {
				t.Fatalf("value = %q, want %q", got, test.value)
			}
			if !slices.Equal(lookup.calls, test.calls) {
				t.Fatalf("calls = %v, want %v", lookup.calls, test.calls)
			}
		})
	}
}

func TestResolveProjectCandidatesStopsOnNonMiss(t *testing.T) {
	throttled := errors.New("throttled")
	lookup := &projectSlugLookup{fail: throttled}
	_, err := resolveProjectCandidates(
		context.Background(),
		"example_mod",
		lookup.lookup,
	)
	if !errors.Is(err, throttled) {
		t.Fatalf("error = %v, want %v", err, throttled)
	}
	if len(lookup.calls) != 1 {
		t.Fatalf("calls = %v, want one attempt", lookup.calls)
	}
}

func TestResolveProjectCandidatesReportsWrittenSlugOnMiss(t *testing.T) {
	lookup := &projectSlugLookup{exists: map[catalog.Name]bool{}}
	_, err := resolveProjectCandidates(
		context.Background(),
		"example_mod",
		lookup.lookup,
	)
	if !errors.Is(err, ErrProjectNotFound) {
		t.Fatalf("error = %v, want %v", err, ErrProjectNotFound)
	}
	if !strings.Contains(err.Error(), "example_mod") {
		t.Fatalf("error = %v, want the written slug", err)
	}
	if len(lookup.calls) != 2 {
		t.Fatalf("calls = %v, want both spellings", lookup.calls)
	}
}
