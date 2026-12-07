package file

import (
	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/filetrack"
	"github.com/mclucy/lucy/internal/cli"

	"github.com/spf13/cobra"
)

func newTrackCmd(
	inv *cli.Invocation,
	apps cli.AppProvider,
) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "track <path>...",
		Short: TrackShort,
		Long:  TrackLong,
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return actionFileTrack(cmd, inv, apps, args)
		},
	}
	cmd.Flags().Bool(
		flagImmutable,
		false,
		"Warn about any change to the tracked contents",
	)
	cmd.Flags().Bool(
		flagNoHash,
		false,
		"Track presence only, without an accepted hash",
	)
	cmd.Flags().String(
		flagRecoverURL,
		"",
		"Record an explicit recovery source URL for the file",
	)
	cmd.MarkFlagsMutuallyExclusive(flagNoHash, flagImmutable)
	cmd.MarkFlagsMutuallyExclusive(flagNoHash, flagRecoverURL)
	return cmd
}

func newUntrackCmd(
	inv *cli.Invocation,
	apps cli.AppProvider,
) *cobra.Command {
	return &cobra.Command{
		Use:   "untrack <path>...",
		Short: UntrackShort,
		Long:  UntrackLong,
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return actionFileUntrack(cmd, inv, apps, args)
		},
	}
}

func newLockCmd(
	inv *cli.Invocation,
	apps cli.AppProvider,
) *cobra.Command {
	return &cobra.Command{
		Use:   "lock <path>...",
		Short: LockShort,
		Long:  LockLong,
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return actionFileLock(cmd, inv, apps, args)
		},
	}
}

func newUnlockCmd(
	inv *cli.Invocation,
	apps cli.AppProvider,
) *cobra.Command {
	return &cobra.Command{
		Use:   "unlock <path>...",
		Short: UnlockShort,
		Long:  UnlockLong,
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return actionFileUnlock(cmd, inv, apps, args)
		},
	}
}

func actionFileTrack(
	cmd *cobra.Command,
	inv *cli.Invocation,
	apps cli.AppProvider,
	args []string,
) error {
	immutable, _ := cmd.Flags().GetBool(flagImmutable)
	noHash, _ := cmd.Flags().GetBool(flagNoHash)
	recoverURL, _ := cmd.Flags().GetString(flagRecoverURL)

	var policy filetrack.TrackPolicy = filetrack.TrackObserved{}
	switch {
	case noHash:
		policy = filetrack.TrackPresence{}
	case recoverURL != "":
		drift := document.DriftAllowed
		if immutable {
			drift = document.DriftWarn
		}
		policy = filetrack.TrackRecoverable{URL: recoverURL, Drift: drift}
	case immutable:
		policy = filetrack.TrackImmutable{}
	}
	files, err := fileService(apps)
	if err != nil {
		return err
	}
	result, err := files.Run(
		cmd.Context(),
		inv.Directory,
		filetrack.TrackRequest{Paths: args, Policy: policy},
	)
	if err != nil {
		return err
	}
	return reportFileResult(cmd, inv, result)
}

func actionFileUntrack(
	cmd *cobra.Command,
	inv *cli.Invocation,
	apps cli.AppProvider,
	args []string,
) error {
	files, err := fileService(apps)
	if err != nil {
		return err
	}
	result, err := files.Run(
		cmd.Context(),
		inv.Directory,
		filetrack.UntrackRequest{Paths: args},
	)
	if err != nil {
		return err
	}
	return reportFileResult(cmd, inv, result)
}

func actionFileLock(
	cmd *cobra.Command,
	inv *cli.Invocation,
	apps cli.AppProvider,
	args []string,
) error {
	files, err := fileService(apps)
	if err != nil {
		return err
	}
	result, err := files.Run(
		cmd.Context(),
		inv.Directory,
		filetrack.LockRequest{Paths: args},
	)
	if err != nil {
		return err
	}
	return reportFileResult(cmd, inv, result)
}

func actionFileUnlock(
	cmd *cobra.Command,
	inv *cli.Invocation,
	apps cli.AppProvider,
	args []string,
) error {
	files, err := fileService(apps)
	if err != nil {
		return err
	}
	result, err := files.Run(
		cmd.Context(),
		inv.Directory,
		filetrack.UnlockRequest{Paths: args},
	)
	if err != nil {
		return err
	}
	return reportFileResult(cmd, inv, result)
}
