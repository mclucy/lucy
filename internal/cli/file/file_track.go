package file

import (
	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/filetrack"
	"github.com/mclucy/lucy/internal/cli"

	"github.com/spf13/cobra"
)

func newTrackCmd(
	contracts *cli.JSONContracts,
	inv *cli.Invocation,
	apps cli.AppProvider,
) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "track <path>...",
		Short: TrackShort,
		Long:  TrackLong,
		Args:  cobra.MinimumNArgs(1),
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
	return (cli.Command[filetrack.Result]{
		Cobra: cmd,
		Sink:  cli.Operation,
		Run: func(cmd *cobra.Command, _ *cli.Output, args []string) (
			filetrack.Result,
			error,
		) {
			return actionFileTrack(cmd, inv, apps, args)
		},
		Text: renderFileResult,
	}).Register(contracts, inv)
}

func newUntrackCmd(
	contracts *cli.JSONContracts,
	inv *cli.Invocation,
	apps cli.AppProvider,
) *cobra.Command {
	return (cli.Command[filetrack.Result]{
		Cobra: &cobra.Command{
			Use:   "untrack <path>...",
			Short: UntrackShort,
			Long:  UntrackLong,
			Args:  cobra.MinimumNArgs(1),
		},
		Sink: cli.Operation,
		Run: func(cmd *cobra.Command, _ *cli.Output, args []string) (
			filetrack.Result,
			error,
		) {
			return actionFileUntrack(cmd, inv, apps, args)
		},
		Text: renderFileResult,
	}).Register(contracts, inv)
}

func newLockCmd(
	contracts *cli.JSONContracts,
	inv *cli.Invocation,
	apps cli.AppProvider,
) *cobra.Command {
	return (cli.Command[filetrack.Result]{
		Cobra: &cobra.Command{
			Use:   "lock <path>...",
			Short: LockShort,
			Long:  LockLong,
			Args:  cobra.MinimumNArgs(1),
		},
		Sink: cli.Operation,
		Run: func(cmd *cobra.Command, _ *cli.Output, args []string) (
			filetrack.Result,
			error,
		) {
			return actionFileLock(cmd, inv, apps, args)
		},
		Text: renderFileResult,
	}).Register(contracts, inv)
}

func newUnlockCmd(
	contracts *cli.JSONContracts,
	inv *cli.Invocation,
	apps cli.AppProvider,
) *cobra.Command {
	return (cli.Command[filetrack.Result]{
		Cobra: &cobra.Command{
			Use:   "unlock <path>...",
			Short: UnlockShort,
			Long:  UnlockLong,
			Args:  cobra.MinimumNArgs(1),
		},
		Sink: cli.Operation,
		Run: func(cmd *cobra.Command, _ *cli.Output, args []string) (
			filetrack.Result,
			error,
		) {
			return actionFileUnlock(cmd, inv, apps, args)
		},
		Text: renderFileResult,
	}).Register(contracts, inv)
}

func actionFileTrack(
	cmd *cobra.Command,
	inv *cli.Invocation,
	apps cli.AppProvider,
	args []string,
) (filetrack.Result, error) {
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
		return filetrack.Result{}, err
	}
	result, err := files.Run(
		cmd.Context(),
		inv.Directory,
		filetrack.TrackRequest{Paths: args, Policy: policy},
	)
	if err != nil {
		return filetrack.Result{}, err
	}
	return result, nil
}

func actionFileUntrack(
	cmd *cobra.Command,
	inv *cli.Invocation,
	apps cli.AppProvider,
	args []string,
) (filetrack.Result, error) {
	files, err := fileService(apps)
	if err != nil {
		return filetrack.Result{}, err
	}
	result, err := files.Run(
		cmd.Context(),
		inv.Directory,
		filetrack.UntrackRequest{Paths: args},
	)
	if err != nil {
		return filetrack.Result{}, err
	}
	return result, nil
}

func actionFileLock(
	cmd *cobra.Command,
	inv *cli.Invocation,
	apps cli.AppProvider,
	args []string,
) (filetrack.Result, error) {
	files, err := fileService(apps)
	if err != nil {
		return filetrack.Result{}, err
	}
	result, err := files.Run(
		cmd.Context(),
		inv.Directory,
		filetrack.LockRequest{Paths: args},
	)
	if err != nil {
		return filetrack.Result{}, err
	}
	return result, nil
}

func actionFileUnlock(
	cmd *cobra.Command,
	inv *cli.Invocation,
	apps cli.AppProvider,
	args []string,
) (filetrack.Result, error) {
	files, err := fileService(apps)
	if err != nil {
		return filetrack.Result{}, err
	}
	result, err := files.Run(
		cmd.Context(),
		inv.Directory,
		filetrack.UnlockRequest{Paths: args},
	)
	if err != nil {
		return filetrack.Result{}, err
	}
	return result, nil
}
