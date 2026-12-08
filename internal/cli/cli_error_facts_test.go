package cli

import (
	"errors"
	"fmt"
	"testing"

	"github.com/mclucy/lucy/resolve"
)

func cliTestResolveFailure(project string) *resolve.Failure {
	return &resolve.Failure{
		Project:   project,
		ProjectID: project,
		Groups: []resolve.RejectionGroup{{
			Rejection: resolve.RejectedVersionMismatch{Selector: "1.20.1"},
			Count:     2,
		}},
	}
}

func cliTestFailureEntries(t *testing.T, facts map[string]any) []map[string]any {
	t.Helper()
	if facts == nil {
		t.Fatal("facts = nil, want failure entries")
	}
	raw, ok := facts["failures"]
	if !ok {
		t.Fatal("facts hold no failures key")
	}
	entries, ok := raw.([]map[string]any)
	if !ok {
		t.Fatalf("failures = %T, want []map[string]any", raw)
	}
	return entries
}

// FailureFacts walks joined errors because errors.As stops at the first
// match, so every child failure must reach the fact document.
func TestFailureFactsKeepsJoinedFailures(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		err         error
		projects    []string
		occurrences []int
	}{
		{
			name: "distinct keys both recorded",
			err: errors.Join(
				cliTestResolveFailure("alpha"),
				cliTestResolveFailure("beta"),
			),
			projects:    []string{"alpha", "beta"},
			occurrences: []int{0, 0},
		},
		{
			name: "same key counted once",
			err: errors.Join(
				cliTestResolveFailure("alpha"),
				cliTestResolveFailure("alpha"),
			),
			projects:    []string{"alpha"},
			occurrences: []int{2},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			entries := cliTestFailureEntries(t, FailureFacts(test.err))
			if len(entries) != len(test.projects) {
				t.Fatalf(
					"failure entries = %d, want %d",
					len(entries), len(test.projects),
				)
			}
			for index, project := range test.projects {
				if got := entries[index]["project"]; got != project {
					t.Fatalf("entry %d project = %v, want %q", index, got, project)
				}
				occurrences, counted := entries[index]["occurrences"].(int)
				want := test.occurrences[index]
				if want == 0 {
					if counted {
						t.Fatalf(
							"entry %d occurrences = %d, want absent",
							index, occurrences,
						)
					}
					continue
				}
				if !counted || occurrences != want {
					t.Fatalf(
						"entry %d occurrences = %v, want %d",
						index, entries[index]["occurrences"], want,
					)
				}
			}
		})
	}
}

func TestFailureFactsKeepsSearchLimitAttempts(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		first  int
		second int
		want   int
	}{
		{
			name:   "larger later attempt",
			first:  3,
			second: 7,
			want:   7,
		},
		{
			name:   "larger earlier attempt",
			first:  7,
			second: 3,
			want:   7,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			err := errors.Join(
				cliTestResolveFailure("alpha"),
				&resolve.SearchLimitError{Attempts: test.first},
				&resolve.SearchLimitError{Attempts: test.second},
			)
			facts := FailureFacts(err)
			if facts == nil {
				t.Fatal("facts = nil, want search limit facts")
			}
			raw, ok := facts["search_limit"]
			if !ok {
				t.Fatal("facts hold no search_limit key")
			}
			limit, ok := raw.(map[string]any)
			if !ok {
				t.Fatalf("search_limit = %T, want map[string]any", raw)
			}
			attempts, ok := limit["attempts"].(int)
			if !ok || attempts != test.want {
				t.Fatalf("attempts = %v, want %d", limit["attempts"], test.want)
			}
		})
	}
}

func TestFailureFactsIgnoresUntypedErrors(t *testing.T) {
	t.Parallel()

	err := errors.Join(
		errors.New("first cause"),
		fmt.Errorf("second cause: %w", errors.New("root")),
	)
	if facts := FailureFacts(err); facts != nil {
		t.Fatalf("facts = %v, want nil", facts)
	}
}
