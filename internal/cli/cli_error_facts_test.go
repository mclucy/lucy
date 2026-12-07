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

			entries := collectFacts(test.err).Failures
			if len(entries) != len(test.projects) {
				t.Fatalf(
					"failure entries = %d, want %d",
					len(entries), len(test.projects),
				)
			}
			for index, project := range test.projects {
				if got := entries[index].Project; got != project {
					t.Fatalf("entry %d project = %v, want %q", index, got, project)
				}
				if got, want := entries[index].Occurrences, test.occurrences[index]; got != want {
					t.Fatalf("entry %d occurrences = %d, want %d", index, got, want)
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
			if got := collectFacts(err).SearchLimit.Attempts; got != test.want {
				t.Fatalf("attempts = %d, want %d", got, test.want)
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
	if facts := collectFacts(err); facts.Chain != nil || facts.Failures != nil || facts.SearchLimit.Attempts != 0 {
		t.Fatalf("facts = %+v, want no evidence", facts)
	}
}
