package file

import (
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
			completion.FilterTrackedPathCandidates(completion.DeclaredFileCandidates(root), toComplete),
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
				completion.FilterTrackedPathCandidates(completion.DeclaredFileCandidates(root), toComplete),
			)
		case 1:
			return completion.CompleteNoFiles(
				completion.FilterByPrefix(completion.AcceptedHashCandidates(root, args[0]), toComplete),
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
		return completion.FilterByPrefix(completion.RevisionSequenceCandidates(root, args[0]), toComplete)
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
			completion.FilterTrackedPathCandidates(completion.FileHistoryCandidates(root), toComplete),
		)
	}
}

// isGlobToken reports whether a completion token carries shell-pattern syntax.
func isGlobToken(token string) bool {
	return fileglob.IsPattern(token)
}
