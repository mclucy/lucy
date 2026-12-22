package info

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/input"
	"github.com/mclucy/lucy/internal/cli"
	"github.com/mclucy/lucy/internal/cli/completion"
	"github.com/mclucy/lucy/internal/cli/help"
	"github.com/mclucy/lucy/terminal/report"
	"github.com/mclucy/lucy/terminal/style"
	"github.com/mclucy/lucy/upstream"
	"github.com/mclucy/lucy/upstream/routing"
	"github.com/spf13/cobra"
)

func NewCommand(
	contracts *cli.JSONContracts,
	inv *cli.Invocation,
	apps cli.AppProvider,
) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "info <package|file>",
		Short: help.InfoShort,
		Long:  help.InfoLong,
		Args:  cobra.ExactArgs(1),
		ValidArgsFunction: func(
			cmd *cobra.Command,
			args []string,
			toComplete string,
		) ([]string, cobra.ShellCompDirective) {
			if len(args) >= 1 {
				return completion.CompleteNothing()
			}
			root := completion.CompletionDirectory(cmd, inv.Directory)
			candidates := completion.CompletePackageToken(
				toComplete, completion.LockPackageCandidates(root, catalog.EcosystemUnspecified), true)
			return completion.CompleteFiles(candidates)
		},
	}
	cli.AddLongFlag(cmd)
	return (cli.Command[infoDocument]{
		Cobra: cmd,
		Sink:  cli.Query,
		Run: func(cmd *cobra.Command, output *cli.Output, args []string) (
			infoDocument,
			error,
		) {
			return actionInfo(cmd, output, inv, apps, args)
		},
		Text: func(
			cmd *cobra.Command,
			output *cli.Output,
			_ []string,
			document infoDocument,
		) error {
			long, _ := cmd.Flags().GetBool(cli.FlagLong)
			return output.Document(func(
				out io.Writer,
				screen style.Terminal,
			) error {
				rendered := renderInfoDocument(
					document, long, inv.Directory, inv.Theme, screen)
				if rendered == "" {
					return nil
				}
				_, err := fmt.Fprintln(out, rendered)
				if err != nil {
					return infoDetail("cannot write info output", "",
						infoErrorWrite, err, err.Error())
				}
				return nil
			})
		},
		Marshalers: infoMarshalers,
	}).Register(contracts, inv)
}

func actionInfo(
	cmd *cobra.Command,
	output *cli.Output,
	inv *cli.Invocation,
	apps cli.AppProvider,
	args []string,
) (infoDocument, error) {
	machine, err := apps()
	if err != nil {
		return nil, err
	}
	ctx := cmd.Context()
	root := inv.Directory
	if err := ctx.Err(); err != nil {
		return nil, infoCancellation(err)
	}

	artifactPath, err := isArtifactPath(root, args[0])
	if err != nil {
		return nil, err
	}
	if artifactPath {
		return actionArtifactInfo(ctx, output, machine.Router, root,
			resolveInfoPath(root, args[0]))
	}

	request, err := input.Parse(args[0])
	if err != nil {
		return nil, infoReferenceFailure(args[0], err)
	}
	return actionProjectInfo(ctx, output, machine.Router, root, request)
}

func actionProjectInfo(
	ctx context.Context,
	output *cli.Output,
	router *routing.Router,
	root string,
	request catalog.VersionedRef,
) (infoDocument, error) {
	lock := infoReadLock(root)
	lookup := request.Ref
	if lock != nil && lookup.Provider == catalog.ProviderUnspecified {
		ref, err := lock.LookupReference(request.Name.String(), request.Ecosystem)
		if err != nil {
			return nil, infoAmbiguousReferenceFailure(request.Name.String(), err)
		}
		lookup.Provider = ref.Provider
	}
	providers, err := router.ResolveInfoProviders(
		request.Ecosystem, lookup.Provider)
	if err != nil {
		return nil, infoProviderSelectionFailure(request, err)
	}
	projectInfo, providerErrors, fetchErr := router.LookupInfo(
		ctx, providers, lookup)
	if fetchErr != nil {
		if failure := infoOperationFailure(ctx, fetchErr); failure != nil {
			return nil, failure
		}
		return nil, infoProviderFailure(request, providerErrors, fetchErr)
	}
	if failure := infoOperationFailure(ctx, ctx.Err()); failure != nil {
		return nil, failure
	}

	warnings := infoProviderWarnings(providerErrors)
	builds, buildWarnings, err := infoProjectBuilds(ctx, router, projectInfo.Ref)
	if err != nil {
		return nil, err
	}
	warnings = append(warnings, buildWarnings...)

	entry := newInfoProjectEntry(
		projectInfo.Metadata, projectInfo.Ref, request.Version)
	entry.Builds = infoSlice(builds)
	installed, warning := infoInstalledAt(root, lock, projectInfo.Project)
	entry.Installed = installed
	if warning != "" {
		warnings = append(warnings, warning)
	}
	document := newInfoProjectDocument([]infoProjectDocumentEntry{entry})
	return infoFinalizeDocument(ctx, document, warnings, output)
}

// infoProviderWarnings reports partial provider failures. A successful
// document still carries every partial failure; none of them are written to
// stderr directly.
func infoProviderWarnings(
	providerErrors []upstream.ProviderError,
) []string {
	warnings := make([]string, 0, len(providerErrors)+1)
	for _, providerErr := range providerErrors {
		warnings = append(warnings, fmt.Sprintf(
			"information from %s failed: %v",
			providerErr.Provider.Title(),
			providerErr.Err,
		))
	}
	slices.Sort(warnings)
	return warnings
}

func infoProviderFailure(
	request catalog.VersionedRef,
	providerErrors []upstream.ProviderError,
	err error,
) error {
	name := infoClean(request.Name.String(), infoTextLine)
	if name == "" {
		name = "the requested project"
	}
	if ambiguous, ok := errors.AsType[*upstream.AmbiguousProjectError](err); ok {
		return infoDetail(
			"ambiguous project: "+name,
			"Pass an explicit provider:project reference.",
			infoErrorAmbiguous,
			err,
			infoCleanList(ambiguous.References)...,
		)
	}
	lines := make([]string, 0, len(providerErrors))
	for _, providerErr := range providerErrors {
		lines = append(lines, infoClean(fmt.Sprintf(
			"%s: %v",
			providerErr.Provider.Title(),
			providerErr.Err,
		), infoTextLine))
	}
	if len(lines) == 0 {
		lines = append(lines, infoClean(err.Error(), infoTextLine))
	}
	slices.Sort(lines)

	hint := "Check the project reference."
	if errors.Is(err, upstream.ErrProjectNotFound) {
		if request.Provider == catalog.ProviderUnspecified {
			hint = "Check the project name, or pass provider:project to choose a source."
		}
		return infoDetail(
			"project not found: "+name,
			hint,
			infoErrorNotFound,
			err,
			lines...,
		)
	}
	if request.Provider == catalog.ProviderUnspecified {
		hint = "Check the project reference, or pass provider:project to choose a source."
	}
	return infoDetail(
		"cannot retrieve information for "+name,
		hint,
		infoErrorProvider,
		err,
		lines...,
	)
}

func infoProviderSelectionFailure(
	request catalog.VersionedRef,
	err error,
) error {
	requested := "automatic"
	hint := "Pass provider:project to choose a source, for example modrinth:project."
	if infoProviderUsable(request.Provider) {
		requested = request.Provider.String()
		hint = "Check the requested provider."
	}
	return infoDetail(
		"cannot select an information source",
		hint,
		infoErrorProviderPick,
		err,
		infoClean(err.Error(), infoTextLine),
		"Requested provider: "+requested,
	)
}

func infoReferenceFailure(reference string, err error) error {
	return infoDetail(
		"cannot parse package reference",
		"Use provider:project@version, for example modrinth:fabric-api.",
		infoErrorReference,
		err,
		infoClean(reference, infoTextLine),
		infoClean(err.Error(), infoTextLine),
	)
}

func infoAmbiguousReferenceFailure(name string, err error) error {
	return infoDetail(
		"cannot resolve "+infoClean(name, infoTextLine)+" in the current lock",
		"Pass an explicit provider:project reference.",
		infoErrorAmbiguous,
		err,
		infoClean(err.Error(), infoTextLine),
	)
}

// infoDetail builds the shared failure shape: what failed, what to do, and
// the stable code main maps to an exit status.
func infoDetail(
	title string,
	hint string,
	code string,
	cause error,
	lines ...string,
) *report.Detail {
	return &report.Detail{
		Title: title,
		Lines: lines,
		Hint:  hint,
		Code:  code,
		Cause: cause,
	}
}
