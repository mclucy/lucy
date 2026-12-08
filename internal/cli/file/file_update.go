package file

import (
	"fmt"

	"github.com/mclucy/lucy/cas"
	"github.com/mclucy/lucy/filetrack"
	"github.com/mclucy/lucy/internal/cli"

	"github.com/spf13/cobra"
)

func newUpdateCmd(
	inv *cli.Invocation,
	deps *cli.Dependencies,
) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "update [path...]",
		Short: UpdateShort,
		Long:  UpdateLong,
		Args:  pathOrAllArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return actionFileUpdate(cmd, inv, deps, args)
		},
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
	return cmd
}

func newRecoverCmd(
	inv *cli.Invocation,
	deps *cli.Dependencies,
) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "recover [path...]",
		Short: RecoverShort,
		Long:  RecoverLong,
		Args:  pathOrAllArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return actionFileRecover(cmd, inv, deps, args)
		},
	}
	cmd.Flags().Bool(
		flagAll,
		false,
		"Restore every tracked file with an accepted hash atomically",
	)
	return cmd
}

func newRevertCmd(
	inv *cli.Invocation,
	deps *cli.Dependencies,
) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "revert <path> [hash]",
		Short: RevertShort,
		Long:  RevertLong,
		Args:  revertArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return actionFileRevert(cmd, inv, deps, args)
		},
	}
	cmd.Flags().Uint64(
		flagRevision,
		0,
		"Restore one exact historical revision sequence",
	)
	return cmd
}

func actionFileUpdate(
	cmd *cobra.Command,
	inv *cli.Invocation,
	deps *cli.Dependencies,
	args []string,
) error {
	fromSource, _ := cmd.Flags().GetBool(flagFromSource)
	all, _ := cmd.Flags().GetBool(flagAll)

	result, err := deps.Files.Run(
		cmd.Context(),
		inv.Directory,
		filetrack.UpdateRequest{
			Selection:  requestSelection(all, args),
			FromSource: fromSource,
		},
	)
	if err != nil {
		return err
	}
	return reportFileResult(cmd, inv, result)
}

func actionFileRecover(
	cmd *cobra.Command,
	inv *cli.Invocation,
	deps *cli.Dependencies,
	args []string,
) error {
	all, _ := cmd.Flags().GetBool(flagAll)

	result, err := deps.Files.Run(
		cmd.Context(),
		inv.Directory,
		filetrack.RecoverRequest{Selection: requestSelection(all, args)},
	)
	if err != nil {
		return err
	}
	return reportFileResult(cmd, inv, result)
}

func actionFileRevert(
	cmd *cobra.Command,
	inv *cli.Invocation,
	deps *cli.Dependencies,
	args []string,
) error {
	revision, _ := cmd.Flags().GetUint64(flagRevision)
	if cmd.Flags().Changed(flagRevision) && revision == 0 {
		return fmt.Errorf("--revision requires a positive history sequence")
	}
	var target filetrack.RevertTarget = filetrack.Previous{}
	switch {
	case len(args) == 2:
		digest, err := cas.ParseDigest(args[1])
		if err != nil {
			return fmt.Errorf("invalid revision hash: %w", err)
		}
		target = filetrack.RevertHash{Digest: digest}
	case revision != 0:
		target = filetrack.Revision{Sequence: revision}
	}

	result, err := deps.Files.Run(
		cmd.Context(),
		inv.Directory,
		filetrack.RevertRequest{Path: args[0], Target: target},
	)
	if err != nil {
		return err
	}
	return reportFileResult(cmd, inv, result)
}

// requestSelection maps the shared --all flag onto the update and recover
// selection union.
func requestSelection(all bool, args []string) filetrack.Selection {
	if all {
		return filetrack.All{}
	}
	return filetrack.Paths(args)
}
