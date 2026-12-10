package file

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/mclucy/lucy/filetrack"
	"github.com/mclucy/lucy/internal/cli"
	"github.com/mclucy/lucy/internal/cli/completion"
	"github.com/mclucy/lucy/internal/fileglob"

	"github.com/spf13/cobra"
)

// completeTrackArguments keeps filesystem completion for literal paths and
// offers nothing for a glob, which selects workspace files rather than shell
// paths.
func completeTrackArguments(cmd *cobra.Command, _ *cli.Invocation) {
	cmd.ValidArgsFunction = trackCompletion
}

func trackCompletion(
	cmd *cobra.Command,
	args []string,
	toComplete string,
) ([]string, cobra.ShellCompDirective) {
	if isGlobToken(toComplete) {
		return completion.CompleteNothing()
	}
	return completion.PathCompletion(cmd, args, toComplete)
}

// completeDeclaredPathArguments completes state-changing path arguments from
// tracked declarations, never from the working tree.
func completeDeclaredPathArguments(cmd *cobra.Command, inv *cli.Invocation) {
	cmd.ValidArgsFunction = trackedPathCompletion(inv)
}

func trackedPathCompletion(inv *cli.Invocation) cobra.CompletionFunc {
	return func(
		cmd *cobra.Command,
		_ []string,
		toComplete string,
	) ([]string, cobra.ShellCompDirective) {
		if isGlobToken(toComplete) {
			return completion.CompleteNothing()
		}
		root := completion.CompletionDirectory(cmd, inv.Directory)
		return completion.CompleteNoFiles(
			filterCandidates(declaredPaths(root), toComplete),
		)
	}
}

// completeRevertArguments completes the tracked path, the accepted hashes of
// that path, and the --revision flag with its accepted event sequences.
func completeRevertArguments(cmd *cobra.Command, inv *cli.Invocation) {
	cmd.ValidArgsFunction = revertCompletion(inv)
	completion.RegisterFlagCandidates(
		cmd,
		flagRevision,
		revisionCompletion(inv),
	)
}

func revertCompletion(inv *cli.Invocation) cobra.CompletionFunc {
	return func(
		cmd *cobra.Command,
		args []string,
		toComplete string,
	) ([]string, cobra.ShellCompDirective) {
		root := completion.CompletionDirectory(cmd, inv.Directory)
		switch len(args) {
		case 0:
			if isGlobToken(toComplete) {
				return completion.CompleteNothing()
			}
			return completion.CompleteNoFiles(
				filterCandidates(declaredPaths(root), toComplete),
			)
		case 1:
			return completion.CompleteNoFiles(
				filterCandidates(acceptedHashes(root, args[0]), toComplete),
			)
		default:
			return completion.CompleteNothing()
		}
	}
}

// revisionCompletion offers the 1-based event sequences that accepted a
// revision of the path named by the first argument.
func revisionCompletion(inv *cli.Invocation) completion.CandidateProvider {
	return func(
		cmd *cobra.Command,
		args []string,
		toComplete string,
	) []completion.CompletionCandidate {
		if len(args) == 0 {
			return nil
		}
		root := completion.CompletionDirectory(cmd, inv.Directory)
		return filterCandidates(revisionSequences(root, args[0]), toComplete)
	}
}

// historyCompletion offers every declared or historical path for the optional
// history argument.
func historyCompletion(inv *cli.Invocation) cobra.CompletionFunc {
	return func(
		cmd *cobra.Command,
		args []string,
		toComplete string,
	) ([]string, cobra.ShellCompDirective) {
		if len(args) >= 1 {
			return completion.CompleteNothing()
		}
		root := completion.CompletionDirectory(cmd, inv.Directory)
		return completion.CompleteNoFiles(
			filterCandidates(historyPaths(root), toComplete),
		)
	}
}

func declaredPaths(root string) []completion.CompletionCandidate {
	files, err := filetrack.DeclaredFiles(root)
	if err != nil {
		return nil
	}
	candidates := make([]completion.CompletionCandidate, 0, len(files))
	for _, file := range files {
		if file.Path == "" {
			continue
		}
		candidates = append(candidates, completion.CompletionCandidate{
			Value: file.Path,
		})
	}
	return dedupeCandidates(candidates)
}

func historyPaths(root string) []completion.CompletionCandidate {
	candidates := declaredPaths(root)
	events, err := filetrack.History(root, "")
	if err != nil {
		return candidates
	}
	for _, event := range events {
		for _, change := range event.Changes {
			if change.Path == "" {
				continue
			}
			candidates = append(candidates, completion.CompletionCandidate{
				Value: change.Path,
			})
		}
	}
	return dedupeCandidates(candidates)
}

func acceptedHashes(root, path string) []completion.CompletionCandidate {
	events, err := filetrack.History(root, path)
	if err != nil {
		return nil
	}
	candidates := make([]completion.CompletionCandidate, 0, len(events))
	for _, event := range events {
		for _, change := range event.Changes {
			if !change.Accepted || change.After == nil {
				continue
			}
			hash := change.After.Hash()
			if hash == "" {
				continue
			}
			candidates = append(candidates, completion.CompletionCandidate{
				Value:       hash,
				Description: fmt.Sprintf("Event #%d", event.Sequence),
			})
		}
	}
	return dedupeCandidates(candidates)
}

func revisionSequences(root, path string) []completion.CompletionCandidate {
	events, err := filetrack.History(root, path)
	if err != nil {
		return nil
	}
	candidates := make([]completion.CompletionCandidate, 0, len(events))
	for _, event := range events {
		accepted := false
		for _, change := range event.Changes {
			if change.Accepted {
				accepted = true
				break
			}
		}
		if !accepted {
			continue
		}
		candidates = append(candidates, completion.CompletionCandidate{
			Value:       strconv.FormatUint(event.Sequence, 10),
			Description: fmt.Sprintf("Event #%d", event.Sequence),
		})
	}
	return dedupeCandidates(candidates)
}

// isGlobToken reports whether a completion token carries shell-pattern syntax.
func isGlobToken(token string) bool {
	return fileglob.IsPattern(token)
}

// filterCandidates applies a case-insensitive prefix filter and keeps the
// first candidate for each value, also case-insensitively.
func filterCandidates(
	candidates []completion.CompletionCandidate,
	prefix string,
) []completion.CompletionCandidate {
	return dedupeCandidates(completion.FilterByPrefix(candidates, prefix))
}

func dedupeCandidates(
	candidates []completion.CompletionCandidate,
) []completion.CompletionCandidate {
	seen := make(map[string]bool, len(candidates))
	unique := make([]completion.CompletionCandidate, 0, len(candidates))
	for _, candidate := range candidates {
		if candidate.Value == "" {
			continue
		}
		key := strings.ToLower(candidate.Value)
		if seen[key] {
			continue
		}
		seen[key] = true
		unique = append(unique, candidate)
	}
	return unique
}
