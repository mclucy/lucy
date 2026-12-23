package cli

import (
	"context"
	"errors"
	"fmt"
	"os"

	documentpkg "github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/internal/cli/completion"
	"github.com/mclucy/lucy/internal/cli/help"
	"github.com/mclucy/lucy/terminal/report"
	"github.com/mclucy/lucy/terminal/style"
	"github.com/mclucy/lucy/workspace"
	"github.com/mclucy/lucy/workspace/discovery"
	"github.com/mclucy/lucy/workspace/identify"
	"github.com/spf13/cobra"
)

const flagStatusFromLockName = "from-lock"

func NewStatusCommand(
	contracts *JSONContracts,
	inv *Invocation,
	apps AppProvider,
) *cobra.Command {
	statusCmd := &cobra.Command{
		Use:     "status",
		Short:   help.StatusShort,
		Args:    cobra.NoArgs,
		Aliases: []string{"s"},
		PreRunE: func(cmd *cobra.Command, _ []string) error {
			if logo, _ := cmd.Flags().GetString(FlagLogo); !validLogo(logo) {
				return fmt.Errorf("--logo must be one of none, small, large")
			}
			return nil
		},
	}
	AddLongFlag(statusCmd)
	AddLogoFlag(statusCmd)
	statusCmd.Flags().Bool(
		flagStatusFromLockName,
		false,
		"Render the server identity and packages from lucy-lock.yaml instead of the live directory",
	)
	_ = statusCmd.RegisterFlagCompletionFunc(FlagLogo,
		func(_ *cobra.Command, _ []string, toComplete string) ([]string, cobra.ShellCompDirective) {
			return completion.CompleteNoFiles(completion.FilterByPrefix(
				completion.StaticStatusLogoCandidates(), toComplete))
		})
	MarkTelemetryExempt(statusCmd)
	return (Command[statusDocument]{
		Cobra:      statusCmd,
		Sink:       Query,
		Marshalers: statusSources.Marshalers(),
		Run: func(cmd *cobra.Command, output *Output, args []string) (statusDocument, error) {
			return actionStatus(cmd, output, inv, apps, args)
		},
		Text: renderStatusResult,
	}).Register(contracts, inv)
}

func actionStatus(cmd *cobra.Command, output *Output, inv *Invocation, apps AppProvider, _ []string) (statusDocument, error) {
	if flagBool(cmd, flagStatusFromLockName) {
		return actionStatusFromLock(cmd.Context(), inv)
	}
	return actionStatusLive(cmd, output, inv, apps)
}

func validLogo(value string) bool {
	_, ok := style.ParseLogo(value)
	return ok
}

// actionStatusLive observes the runtime, packages and worlds in the working
// directory. Selection uncertainty is part of the document, not a
// command failure: an empty, ambiguous, or declared-missing workspace still
// prints a useful status.
func actionStatusLive(
	cmd *cobra.Command,
	output *Output,
	inv *Invocation,
	apps AppProvider,
) (statusDocument, error) {
	machine, err := apps()
	if err != nil {
		return statusDocument{}, err
	}
	ctx := cmd.Context()
	root := inv.Directory
	observed := workspace.Observe(
		ctx,
		root,
		discovery.InferredRequest{Policy: discovery.PolicyPreferModified},
		nil,
	)
	identifyWarnings := identify.Packages(ctx, observed, machine.Router.ResolveArtifactsByHash, nil)
	if err := ctx.Err(); err != nil {
		return statusDocument{}, err
	}
	reportObservationFindings(observed, output)
	for _, warning := range identifyWarnings {
		inv.Logger.Debug("could not identify a package", "error", warning)
	}
	if failure := statusSelectionFailure(observed); failure != nil {
		return statusDocument{}, failure
	}

	worlds, warnings, err := workspace.DiscoverWorlds(ctx, observed.ServerDir)
	if err := ctx.Err(); err != nil {
		return statusDocument{}, err
	}
	for _, warning := range warnings {
		output.Warn(warning)
	}
	if err != nil {
		output.Warn(fmt.Errorf("cannot list worlds: %w", err))
		worlds = nil
	} else if worlds == nil {
		// Only an observed, empty list means no worlds were found.
		worlds = []workspace.World{}
	}
	document := newLiveStatusDocument(observed, root, worlds)
	document.Name = statusNameFromManifest(root)
	document.Warnings = append(document.Warnings, output.Warnings()...)
	return document, ctx.Err()
}

// actionStatusFromLock reports only the facts persisted in lucy-lock.yaml.
// The lock cannot prove whether the server is running or which entry point an
// installation would use, so the document leaves both unobserved.
func actionStatusFromLock(
	ctx context.Context,
	inv *Invocation,
) (statusDocument, error) {
	root := inv.Directory
	lock, err := documentpkg.LockFile(root).Read()
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return statusDocument{}, &report.Detail{
				Title: fmt.Sprintf("no %s to render", documentpkg.LockFilename),
				Lines: []string{
					"The workspace has no lock file yet.",
				},
				Hint:  "Run lucy install first.",
				Code:  statusErrorLockMissing,
				Cause: err,
			}
		}
		return statusDocument{}, &report.Detail{
			Title: "cannot read " + documentpkg.LockFilename,
			Lines: []string{err.Error()},
			Code:  statusErrorReadFailed,
			Cause: err,
		}
	}
	document := newLockStatusDocument(root, lock)
	document.Name = statusNameFromManifest(root)
	return document, ctx.Err()
}

// statusSelectionFailure reports only selection outcomes that make the
// observation unusable. An empty workspace, an unresolved declaration, and
// competing candidates remain successful reports; discovery already turns
// them into document warnings.
func statusSelectionFailure(observed *workspace.Workspace) error {
	if observed == nil {
		return nil
	}
	failure := observed.SelectionError()
	if failure == nil {
		return nil
	}
	var typed *discovery.SelectionError
	if errors.As(failure, &typed) {
		switch typed.Outcome.(type) {
		case discovery.NoSelection,
			discovery.AmbiguousSelection,
			discovery.MissingDeclaredSelection,
			discovery.UnsupportedSelection:
			return nil
		case discovery.Selected, discovery.UnmatchedSelection, discovery.InvalidSelection:
		}
	}
	return &report.Detail{
		Title: "cannot select a server runtime",
		Lines: []string{failure.Error()},
		Code:  statusErrorSelectionFailed,
		Cause: failure,
	}
}

func renderStatusResult(cmd *cobra.Command, output *Output, _ []string, document statusDocument) error {
	long, _ := cmd.Flags().GetBool(FlagLong)
	logo, _ := cmd.Flags().GetString(FlagLogo)
	logoMode, _ := style.ParseLogo(logo)
	inv := output.inv
	_, err := fmt.Fprintln(
		output.Human(),
		renderStatus(document, long, logoMode, inv.ASCII, inv.Stdout, inv.Theme),
	)
	if err != nil {
		return fmt.Errorf("write status: %w", err)
	}
	return nil
}
