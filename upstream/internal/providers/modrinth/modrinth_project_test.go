package modrinth

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/mclucy/lucy/catalog"
)

type projectNameReader struct {
	calls  []catalog.Name
	exists map[catalog.Name]bool
	fail   error
}

func (r *projectNameReader) read(
	_ context.Context,
	name catalog.Name,
) (string, error) {
	r.calls = append(r.calls, name)
	if r.fail != nil {
		return "", r.fail
	}
	if !r.exists[name] {
		return "", fmt.Errorf("%w: %s", ErrNoProject, name)
	}
	return name.String(), nil
}

func TestWithProjectNameFallbackTriesWrittenNameFirst(t *testing.T) {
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
		{
			name:    "project id keeps its case",
			written: "AANobbMI",
			exists:  map[catalog.Name]bool{"AANobbMI": true},
			value:   "AANobbMI",
			calls:   []catalog.Name{"AANobbMI"},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			reader := &projectNameReader{exists: test.exists}
			got, err := withProjectNameFallback(
				context.Background(),
				test.written,
				reader.read,
			)
			if err != nil {
				t.Fatalf("withProjectNameFallback(%q): %v", test.written, err)
			}
			if got != test.value.String() {
				t.Fatalf("value = %q, want %q", got, test.value)
			}
			if !slices.Equal(reader.calls, test.calls) {
				t.Fatalf("calls = %v, want %v", reader.calls, test.calls)
			}
		})
	}
}

func TestWithProjectNameFallbackKeepsProjectIDCase(t *testing.T) {
	reader := &projectNameReader{
		exists: map[catalog.Name]bool{"abcd1234": true},
	}
	_, err := withProjectNameFallback(
		context.Background(),
		"AbCd1234",
		reader.read,
	)
	if !errors.Is(err, ErrNoProject) {
		t.Fatalf("error = %v, want %v", err, ErrNoProject)
	}
	if !slices.Equal(reader.calls, []catalog.Name{"AbCd1234"}) {
		t.Fatalf("calls = %v, want the written id only", reader.calls)
	}
}

func TestWithProjectNameFallbackStopsOnNonMiss(t *testing.T) {
	throttled := errors.New("throttled")
	reader := &projectNameReader{fail: throttled}
	_, err := withProjectNameFallback(
		context.Background(),
		"example_mod",
		reader.read,
	)
	if !errors.Is(err, throttled) {
		t.Fatalf("error = %v, want %v", err, throttled)
	}
	if len(reader.calls) != 1 {
		t.Fatalf("calls = %v, want one attempt", reader.calls)
	}
}

func TestWithProjectNameFallbackReportsWrittenNameOnMiss(t *testing.T) {
	reader := &projectNameReader{exists: map[catalog.Name]bool{}}
	_, err := withProjectNameFallback(
		context.Background(),
		"example_mod",
		reader.read,
	)
	if !errors.Is(err, ErrNoProject) {
		t.Fatalf("error = %v, want %v", err, ErrNoProject)
	}
	if !strings.Contains(err.Error(), "example_mod") {
		t.Fatalf("error = %v, want the written name", err)
	}
	if len(reader.calls) != 2 {
		t.Fatalf("calls = %v, want both spellings", reader.calls)
	}
}
