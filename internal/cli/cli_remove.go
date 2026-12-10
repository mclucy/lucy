package cli

import (
	"fmt"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/install"
	"github.com/mclucy/lucy/internal/cli/completion"
	"github.com/mclucy/lucy/internal/cli/help"
	"github.com/spf13/cobra"
)

func NewRemoveCommand(
	contracts *JSONContracts,
	inv *Invocation,
	apps AppProvider,
) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "remove <package>...",
		Short:   help.RemoveShort,
		Args:    cobra.MinimumNArgs(1),
		Aliases: []string{"rm"},
		ValidArgsFunction: func(
			cmd *cobra.Command,
			_ []string,
			toComplete string,
		) ([]string, cobra.ShellCompDirective) {
			root := completion.CompletionDirectory(cmd, inv.Directory)
			ecosystem, _ := cmd.Flags().GetString(FlagEcosystem)
			if ecosystem == "" {
				ecosystem = completion.EffectivePackageEcosystem(root)
				if ecosystem == "" {
					return completion.CompleteNothing()
				}
			}
			candidates := completion.ManifestRootCandidates(root, ecosystem)
			return completion.CompleteNoFiles(completion.CompletePackageToken(
				toComplete, candidates, false))
		},
		PreRunE: func(cmd *cobra.Command, args []string) error {
			ecosystem, _ := cmd.Flags().GetString(FlagEcosystem)
			if ecosystem != "" && !catalog.Ecosystem(ecosystem).Valid() {
				return fmt.Errorf("invalid ecosystem %q", ecosystem)
			}
			return nil
		},
	}
	cmd.Flags().Bool(
		flagLockedName,
		false,
		"Do not resolve new versions; fail when the lock cannot satisfy",
	)
	cmd.Flags().Bool(
		flagOfflineName,
		false,
		"Disallow network acquisition for any re-resolution this triggers",
	)
	AddEcosystemFlag(cmd)
	completion.RegisterFlagCandidates(
		cmd,
		FlagEcosystem,
		completion.StaticCandidateProvider(
			completion.StaticPackageEcosystemCandidates()),
	)
	return (Command[*install.Result]{
		Cobra: cmd,
		Sink:  Operation,
		Run: func(cmd *cobra.Command, out *Output, args []string) (*install.Result, error) {
			return actionRemove(cmd, out, inv, apps, args)
		},
		Text: renderInstallResult,
	}).Register(contracts, inv)
}

func actionRemove(
	cmd *cobra.Command,
	out *Output,
	inv *Invocation,
	apps AppProvider,
	args []string,
) (*install.Result, error) {
	ecosystem, _ := cmd.Flags().GetString(FlagEcosystem)
	mode := readResolutionPolicy(cmd).converge()

	machine, err := apps()
	if err != nil {
		return nil, err
	}
	output := out.installProgress()
	defer output.spool.Discard()
	mode.Acquisition.Trace = output.Trace()
	result, err := machine.Operations.Remove(
		cmd.Context(),
		inv.Directory,
		args,
		catalog.Ecosystem(ecosystem),
		mode,
	)
	if err != nil {
		return nil, output.Failure(err)
	}
	return output.prepareResult(result), nil
}
