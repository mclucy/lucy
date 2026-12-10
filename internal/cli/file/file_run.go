package file

import (
	"fmt"

	"github.com/mclucy/lucy/cas"
	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/filetrack"
	"github.com/mclucy/lucy/internal/cli"

	"github.com/spf13/cobra"
)

// fileRun is one state-changing subcommand: its cobra surface, the completion
// hooks it installs, and the request its flags and arguments build.
type fileRun struct {
	use        string
	short      string
	long       string
	args       cobra.PositionalArgs
	flags      func(*cobra.Command)
	completion func(*cobra.Command, *cli.Invocation)
	build      func(*cobra.Command, []string) (filetrack.Request, error)
}

func newFileRunCommand(
	contracts *cli.JSONContracts,
	inv *cli.Invocation,
	apps cli.AppProvider,
	spec fileRun,
) *cobra.Command {
	cmd := &cobra.Command{
		Use:   spec.use,
		Short: spec.short,
		Long:  spec.long,
		Args:  spec.args,
	}
	if spec.flags != nil {
		spec.flags(cmd)
	}
	if spec.completion != nil {
		spec.completion(cmd, inv)
	}
	return (cli.Command[filetrack.Result]{
		Cobra: cmd,
		Sink:  cli.Operation,
		Run: func(cmd *cobra.Command, _ *cli.Output, args []string) (
			filetrack.Result,
			error,
		) {
			files, err := fileService(apps)
			if err != nil {
				return filetrack.Result{}, err
			}
			request, err := spec.build(cmd, args)
			if err != nil {
				return filetrack.Result{}, err
			}
			return files.Run(cmd.Context(), inv.Directory, request)
		},
		Text: renderFileResult,
	}).Register(contracts, inv)
}

var fileRuns = []fileRun{
	{
		use:   "track <path>...",
		short: TrackShort,
		long:  TrackLong,
		args:  cobra.MinimumNArgs(1),
		flags: func(cmd *cobra.Command) {
			cmd.Flags().Bool(flagImmutable, false, "Warn about any change to the tracked contents")
			cmd.Flags().Bool(flagNoHash, false, "Track presence only, without an accepted hash")
			cmd.Flags().String(flagRecoverURL, "", "Record an explicit recovery source URL for the file")
			cmd.MarkFlagsMutuallyExclusive(flagNoHash, flagImmutable)
			cmd.MarkFlagsMutuallyExclusive(flagNoHash, flagRecoverURL)
		},
		completion: completeTrackArguments,
		build:      trackRequest,
	},
	{
		use:        "untrack <path>...",
		short:      UntrackShort,
		long:       UntrackLong,
		args:       cobra.MinimumNArgs(1),
		completion: completeDeclaredPathArguments,
		build: func(_ *cobra.Command, args []string) (filetrack.Request, error) {
			return filetrack.UntrackRequest{Paths: args}, nil
		},
	},
	{
		use:   "update [path...]",
		short: UpdateShort,
		long:  UpdateLong,
		args:  pathOrAllArgs,
		flags: func(cmd *cobra.Command) {
			cmd.Flags().Bool(flagFromSource, false, "Fetch fresh bytes from recover_url instead of the working file")
			cmd.Flags().Bool(flagAll, false, "Update every tracked file atomically")
		},
		completion: completeDeclaredPathArguments,
		build: func(cmd *cobra.Command, args []string) (filetrack.Request, error) {
			fromSource, _ := cmd.Flags().GetBool(flagFromSource)
			all, _ := cmd.Flags().GetBool(flagAll)
			return filetrack.UpdateRequest{
				Selection:  requestSelection(all, args),
				FromSource: fromSource,
			}, nil
		},
	},
	{
		use:   "recover [path...]",
		short: RecoverShort,
		long:  RecoverLong,
		args:  pathOrAllArgs,
		flags: func(cmd *cobra.Command) {
			cmd.Flags().Bool(flagAll, false, "Restore every tracked file with an accepted hash atomically")
		},
		completion: completeDeclaredPathArguments,
		build: func(cmd *cobra.Command, args []string) (filetrack.Request, error) {
			all, _ := cmd.Flags().GetBool(flagAll)
			return filetrack.RecoverRequest{
				Selection: requestSelection(all, args),
			}, nil
		},
	},
	{
		use:   "revert <path> [hash]",
		short: RevertShort,
		long:  RevertLong,
		args:  revertArgs,
		flags: func(cmd *cobra.Command) {
			cmd.Flags().Uint64(flagRevision, 0, "Restore one exact historical revision sequence")
		},
		completion: completeRevertArguments,
		build:      revertRequest,
	},
	{
		use:        "lock <path>...",
		short:      LockShort,
		long:       LockLong,
		args:       cobra.MinimumNArgs(1),
		completion: completeDeclaredPathArguments,
		build: func(_ *cobra.Command, args []string) (filetrack.Request, error) {
			return filetrack.LockRequest{Paths: args}, nil
		},
	},
	{
		use:        "unlock <path>...",
		short:      UnlockShort,
		long:       UnlockLong,
		args:       cobra.MinimumNArgs(1),
		completion: completeDeclaredPathArguments,
		build: func(_ *cobra.Command, args []string) (filetrack.Request, error) {
			return filetrack.UnlockRequest{Paths: args}, nil
		},
	},
}

func trackRequest(
	cmd *cobra.Command,
	args []string,
) (filetrack.Request, error) {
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
	return filetrack.TrackRequest{Paths: args, Policy: policy}, nil
}

func revertRequest(
	cmd *cobra.Command,
	args []string,
) (filetrack.Request, error) {
	revision, _ := cmd.Flags().GetUint64(flagRevision)
	if cmd.Flags().Changed(flagRevision) && revision == 0 {
		return nil, fmt.Errorf("--revision requires a positive history sequence")
	}
	var target filetrack.RevertTarget = filetrack.Previous{}
	switch {
	case len(args) == 2:
		digest, err := cas.ParseDigest(args[1])
		if err != nil {
			return nil, fmt.Errorf("invalid revision hash: %w", err)
		}
		target = filetrack.RevertHash{Digest: digest}
	case revision != 0:
		target = filetrack.Revision{Sequence: revision}
	}
	return filetrack.RevertRequest{Path: args[0], Target: target}, nil
}

// requestSelection maps the shared --all flag onto the update and recover
// selection union.
func requestSelection(all bool, args []string) filetrack.Selection {
	if all {
		return filetrack.All{}
	}
	return filetrack.Paths(args)
}
