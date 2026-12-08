package file

import (
	"fmt"

	"github.com/mclucy/lucy/cas"
	"github.com/mclucy/lucy/filetrack"
	"github.com/mclucy/lucy/internal/cli"

	"github.com/spf13/cobra"
)

func newUpdateCmd(
	contracts *cli.JSONContracts,
	inv *cli.Invocation,
	apps cli.AppProvider,
) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "update [path...]",
		Short: UpdateShort,
		Long:  UpdateLong,
		Args:  pathOrAllArgs,
	}
	cmd.Flags().Bool(
		flagFromSource,
		false,
		"Fetch fresh bytes from recover_url instead of the working file",
	)
	cmd.Flags().Bool(
		flagAll,
		false,
		"Update every tracked file atomically",
	)
	return (cli.Command[filetrack.Result]{
		Cobra: cmd,
		Sink:  cli.Operation,
		Run: func(cmd *cobra.Command, _ *cli.Output, args []string) (
			filetrack.Result,
			error,
		) {
			return actionFileUpdate(cmd, inv, apps, args)
		},
		Text: renderFileResult,
	}).Register(contracts, inv)
}

func newRecoverCmd(
	contracts *cli.JSONContracts,
	inv *cli.Invocation,
	apps cli.AppProvider,
) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "recover [path...]",
		Short: RecoverShort,
		Long:  RecoverLong,
		Args:  pathOrAllArgs,
	}
	cmd.Flags().Bool(
		flagAll,
		false,
		"Restore every tracked file with an accepted hash atomically",
	)
	return (cli.Command[filetrack.Result]{
		Cobra: cmd,
		Sink:  cli.Operation,
		Run: func(cmd *cobra.Command, _ *cli.Output, args []string) (
			filetrack.Result,
			error,
		) {
			return actionFileRecover(cmd, inv, apps, args)
		},
		Text: renderFileResult,
	}).Register(contracts, inv)
}

func newRevertCmd(
	contracts *cli.JSONContracts,
	inv *cli.Invocation,
	apps cli.AppProvider,
) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "revert <path> [hash]",
		Short: RevertShort,
		Long:  RevertLong,
		Args:  revertArgs,
	}
	cmd.Flags().Uint64(
		flagRevision,
		0,
		"Restore one exact historical revision sequence",
	)
	return (cli.Command[filetrack.Result]{
		Cobra: cmd,
		Sink:  cli.Operation,
		Run: func(cmd *cobra.Command, _ *cli.Output, args []string) (
			filetrack.Result,
			error,
		) {
			return actionFileRevert(cmd, inv, apps, args)
		},
		Text: renderFileResult,
	}).Register(contracts, inv)
}

func actionFileUpdate(
	cmd *cobra.Command,
	inv *cli.Invocation,
	apps cli.AppProvider,
	args []string,
) (filetrack.Result, error) {
	fromSource, _ := cmd.Flags().GetBool(flagFromSource)
	all, _ := cmd.Flags().GetBool(flagAll)

	files, err := fileService(apps)
	if err != nil {
		return filetrack.Result{}, err
	}
	result, err := files.Run(
		cmd.Context(),
		inv.Directory,
		filetrack.UpdateRequest{
			Selection:  requestSelection(all, args),
			FromSource: fromSource,
		},
	)
	if err != nil {
		return filetrack.Result{}, err
	}
	return result, nil
}

func actionFileRecover(
	cmd *cobra.Command,
	inv *cli.Invocation,
	apps cli.AppProvider,
	args []string,
) (filetrack.Result, error) {
	all, _ := cmd.Flags().GetBool(flagAll)

	files, err := fileService(apps)
	if err != nil {
		return filetrack.Result{}, err
	}
	result, err := files.Run(
		cmd.Context(),
		inv.Directory,
		filetrack.RecoverRequest{Selection: requestSelection(all, args)},
	)
	if err != nil {
		return filetrack.Result{}, err
	}
	return result, nil
}

func actionFileRevert(
	cmd *cobra.Command,
	inv *cli.Invocation,
	apps cli.AppProvider,
	args []string,
) (filetrack.Result, error) {
	revision, _ := cmd.Flags().GetUint64(flagRevision)
	if cmd.Flags().Changed(flagRevision) && revision == 0 {
		return filetrack.Result{}, fmt.Errorf(
			"--revision requires a positive history sequence",
		)
	}
	var target filetrack.RevertTarget = filetrack.Previous{}
	switch {
	case len(args) == 2:
		digest, err := cas.ParseDigest(args[1])
		if err != nil {
			return filetrack.Result{}, fmt.Errorf(
				"invalid revision hash: %w",
				err,
			)
		}
		target = filetrack.RevertHash{Digest: digest}
	case revision != 0:
		target = filetrack.Revision{Sequence: revision}
	}

	files, err := fileService(apps)
	if err != nil {
		return filetrack.Result{}, err
	}
	result, err := files.Run(
		cmd.Context(),
		inv.Directory,
		filetrack.RevertRequest{Path: args[0], Target: target},
	)
	if err != nil {
		return filetrack.Result{}, err
	}
	return result, nil
}

// requestSelection maps the shared --all flag onto the update and recover
// selection union.
func requestSelection(all bool, args []string) filetrack.Selection {
	if all {
		return filetrack.All{}
	}
	return filetrack.Paths(args)
}
