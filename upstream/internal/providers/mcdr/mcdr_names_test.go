package mcdr

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/mclucy/lucy/catalog"
)

type pluginNameReader struct {
	calls  []string
	exists map[string]bool
	fail   error
	failOn map[string]error
}

func (r *pluginNameReader) read(
	_ context.Context,
	id string,
) (string, error) {
	r.calls = append(r.calls, id)
	if r.fail != nil {
		return "", r.fail
	}
	if failure := r.failOn[id]; failure != nil {
		return "", failure
	}
	if !r.exists[id] {
		return "", ErrPluginNotFound(id)
	}
	return id, nil
}

func TestWithPluginNameFallbackKeepsLiteralID(t *testing.T) {
	tests := []struct {
		name    string
		written string
		exists  map[string]bool
		value   string
		calls   []string
	}{
		{
			name:    "consecutive underscores",
			written: "foo__bar",
			exists:  map[string]bool{"foo__bar": true},
			value:   "foo__bar",
			calls:   []string{"foo__bar"},
		},
		{
			name:    "trailing underscore",
			written: "foo_",
			exists:  map[string]bool{"foo_": true},
			value:   "foo_",
			calls:   []string{"foo_"},
		},
		{
			name:    "literal beats alias",
			written: "foo__bar",
			exists:  map[string]bool{"foo__bar": true, "foo_bar": true},
			value:   "foo__bar",
			calls:   []string{"foo__bar"},
		},
		{
			name:    "hyphen alias reaches package name",
			written: "foo-bar",
			exists:  map[string]bool{"foo_bar": true},
			value:   "foo_bar",
			calls:   []string{"foo-bar", "foo_bar"},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			reader := &pluginNameReader{exists: test.exists}
			name, value, err := withPluginNameFallback(
				context.Background(),
				test.written,
				reader.read,
			)
			if err != nil {
				t.Fatalf("withPluginNameFallback(%q): %v", test.written, err)
			}
			if name != test.value || value != test.value {
				t.Fatalf("name = %q, value = %q, want %q", name, value, test.value)
			}
			if !slices.Equal(reader.calls, test.calls) {
				t.Fatalf("calls = %v, want %v", reader.calls, test.calls)
			}
		})
	}
}

func TestWithPluginNameFallbackKeepsAliasFailure(t *testing.T) {
	unavailable := errors.New("catalogue unavailable")
	reader := &pluginNameReader{
		exists: map[string]bool{},
		failOn: map[string]error{"foo_bar": unavailable},
	}
	_, _, err := withPluginNameFallback(
		context.Background(),
		"foo-bar",
		reader.read,
	)
	if !errors.Is(err, unavailable) {
		t.Fatalf("error = %v, want %v", err, unavailable)
	}
	if errors.Is(err, errPluginNotFound) {
		t.Fatalf("error = %v, want the alias failure", err)
	}
	if !slices.Equal(reader.calls, []string{"foo-bar", "foo_bar"}) {
		t.Fatalf("calls = %v, want literal then alias", reader.calls)
	}
}

func TestWithPluginNameFallbackStopsOnNonMiss(t *testing.T) {
	throttled := errors.New("throttled")
	reader := &pluginNameReader{fail: throttled}
	_, _, err := withPluginNameFallback(
		context.Background(),
		"foo-bar",
		reader.read,
	)
	if !errors.Is(err, throttled) {
		t.Fatalf("error = %v, want %v", err, throttled)
	}
	if len(reader.calls) != 1 {
		t.Fatalf("calls = %v, want one attempt", reader.calls)
	}
}

func TestWithPluginNameFallbackReportsWrittenIDOnMiss(t *testing.T) {
	reader := &pluginNameReader{exists: map[string]bool{}}
	_, _, err := withPluginNameFallback(
		context.Background(),
		"foo__bar",
		reader.read,
	)
	if !errors.Is(err, errPluginNotFound) {
		t.Fatalf("error = %v, want %v", err, errPluginNotFound)
	}
	if !strings.Contains(err.Error(), "foo__bar") {
		t.Fatalf("error = %v, want the written id", err)
	}
	if !slices.Equal(reader.calls, []string{"foo__bar", "foo_bar"}) {
		t.Fatalf("calls = %v, want literal then alias", reader.calls)
	}
}

func TestSearchResultsKeepPluginID(t *testing.T) {
	results := mcdrSearchResult{"foo__bar"}.ToSearchResults(catalog.ProviderMCDR)
	if len(results.Items) != 1 || results.Items[0].ProjectName != "foo__bar" {
		t.Fatalf("items = %+v, want the catalogue id verbatim", results.Items)
	}
}
