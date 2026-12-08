package cli

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/mclucy/lucy/resolve"
	"github.com/mclucy/lucy/terminal/report"
)

func TestErrorDocumentCodes(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want string
	}{
		{
			name: "detail code",
			err: &report.Detail{
				Title: "no compatible build",
				Lines: []string{"paper: 1.21.4"},
				Code:  CodeResolveNoCompatibleBuild,
			},
			want: CodeResolveNoCompatibleBuild,
		},
		{
			name: "usage",
			err:  errors.New("unknown flag: --bogus"),
			want: CodeInvalidInvocation,
		},
		{
			name: "resolve no matching build",
			err: &resolve.Failure{
				Project:    "demo",
				Candidates: 3,
				Groups: []resolve.RejectionGroup{{
					Rejection:    resolve.RejectedVersionMismatch{Selector: "1.20"},
					Count:        3,
					FirstVersion: "1.19",
					LastVersion:  "1.21",
				}},
			},
			want: CodeResolveNoMatchingBuild,
		},
		{
			name: "resolve no compatible build",
			err: &resolve.Failure{
				Project: "demo",
				Groups: []resolve.RejectionGroup{{
					Rejection: resolve.RejectedFilePattern{Pattern: "*.jar"},
					Count:     2,
				}},
			},
			want: CodeResolveNoCompatibleBuild,
		},
		{
			name: "resolve aborted",
			err: &resolve.Failure{
				Aborted: true,
				Cause:   errors.New("graph stopped"),
			},
			want: CodeCommandFailed,
		},
		{
			name: "cancelled",
			err:  fmt.Errorf("resolve: %w", context.Canceled),
			want: CodeOperationCancelled,
		},
		{
			name: "generic",
			err:  errors.New("disk on fire"),
			want: CodeCommandFailed,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			document := NewFailure(nil, test.err, "lucy.log", "").fields()
			if document.Code != test.want {
				t.Fatalf("code = %q, want %q", document.Code, test.want)
			}
		})
	}
}

func TestErrorDocumentJoinedDetails(t *testing.T) {
	primary := &report.Detail{
		Title: "write project",
		Lines: []string{"project: demo"},
	}
	primaryWithCause := &report.Detail{
		Title: "write project",
		Lines: []string{"project: demo"},
		Cause: errors.New("disk full"),
	}
	secondary := &report.Detail{Title: "release lock"}
	tests := []struct {
		name       string
		err        error
		wantJoined []string
		wantDetail []string
	}{
		{
			name: "two wrappers of the primary",
			err: errors.Join(
				fmt.Errorf("close log: %w", primary),
				fmt.Errorf("close lock: %w", primary),
			),
			wantJoined: []string{"close lock: write project"},
			wantDetail: []string{"project: demo", "close lock: write project"},
		},
		{
			name: "two wrappers of a primary with a cause",
			err: errors.Join(
				fmt.Errorf("close log: %w", primaryWithCause),
				fmt.Errorf("close lock: %w", primaryWithCause),
			),
			wantJoined: []string{"close lock: write project"},
			wantDetail: []string{"project: demo", "close lock: write project"},
		},
		{
			name:       "primary and secondary detail",
			err:        errors.Join(primary, secondary),
			wantJoined: []string{"release lock"},
			wantDetail: []string{"project: demo", "release lock"},
		},
		{
			name: "failure before the primary detail",
			err: errors.Join(
				&resolve.Failure{
					Aborted: true,
					Cause:   errors.New("registry unavailable"),
				},
				primary,
			),
			wantJoined: []string{"registry unavailable"},
			wantDetail: []string{"project: demo", "registry unavailable"},
		},
		{
			name:       "not joined",
			err:        fmt.Errorf("close log: %w", primary),
			wantJoined: nil,
			wantDetail: []string{"project: demo"},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			joined := joinedDetails(test.err, errorDetail(test.err))
			if test.wantJoined == nil {
				if joined != nil {
					t.Fatalf("joined details = %q, want nil", joined)
				}
			} else if !slices.Equal(joined, test.wantJoined) {
				t.Fatalf("joined details = %q, want %q", joined, test.wantJoined)
			}
			document := NewFailure(nil, test.err, "lucy.log", "").fields()
			if !slices.Equal(document.Details, test.wantDetail) {
				t.Fatalf("document details = %q, want %q", document.Details, test.wantDetail)
			}
		})
	}
}
