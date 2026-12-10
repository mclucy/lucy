package completion

import "github.com/spf13/cobra"

// CandidateProvider reads the command state that may narrow a flag's
// candidates.
type CandidateProvider func(
	cmd *cobra.Command,
	args []string,
	toComplete string,
) []CompletionCandidate

// DisableFileCompletionByDefault suppresses shell file completion for the
// whole command tree. Path-taking arguments opt back in explicitly.
func DisableFileCompletionByDefault(root *cobra.Command) {
	root.CompletionOptions.SetDefaultShellCompDirective(
		cobra.ShellCompDirectiveNoFileComp)
}

// PathCompletion keeps shell file completion for an argument that accepts
// paths.
func PathCompletion(
	_ *cobra.Command,
	_ []string,
	_ string,
) ([]string, cobra.ShellCompDirective) {
	return nil, cobra.ShellCompDirectiveDefault
}

// RegisterPathFlag keeps shell file completion for a flag whose value is a
// real path.
func RegisterPathFlag(cmd *cobra.Command, flag string) {
	_ = cmd.RegisterFlagCompletionFunc(
		flag,
		cobra.FixedCompletions(nil, cobra.ShellCompDirectiveDefault),
	)
}

// StaticCandidateProvider filters a fixed list by the text typed so far.
func StaticCandidateProvider(
	candidates []CompletionCandidate,
) CandidateProvider {
	return func(_ *cobra.Command, _ []string, toComplete string) []CompletionCandidate {
		return FilterByPrefix(candidates, toComplete)
	}
}

// RegisterFlagCandidates offers the provider's candidates without shell file
// completion.
func RegisterFlagCandidates(
	cmd *cobra.Command,
	flag string,
	provider CandidateProvider,
) {
	_ = cmd.RegisterFlagCompletionFunc(flag, func(
		cmd *cobra.Command,
		args []string,
		toComplete string,
	) ([]string, cobra.ShellCompDirective) {
		return CompleteNoFiles(provider(cmd, args, toComplete))
	})
}
