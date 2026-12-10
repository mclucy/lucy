package info

import (
	"context"
	"fmt"
	"io"
	"sort"
	"strings"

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
				toComplete, completion.LockPackageCandidates(root), true)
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
	request, err = resolveAgainstLock(root, request)
	if err != nil {
		return nil, err
	}
	return actionProjectInfo(ctx, output, machine.Router, root, request)
}

// resolveAgainstLock expands a bare package name into the explicit
// "provider:project" reference the current lock binds it to. An explicit
// provider is always honored, and the requested version survives the
// expansion.
func resolveAgainstLock(
	root string,
	request catalog.VersionedRef,
) (catalog.VersionedRef, error) {
	if request.Provider != catalog.ProviderUnspecified {
		return request, nil
	}
	name := request.Name.String()
	reference, err := completion.ResolveLockReference(root, name)
	if err != nil {
		return catalog.VersionedRef{}, infoAmbiguousReferenceFailure(name, err)
	}
	if reference == "" {
		return request, nil
	}
	resolved, err := input.Parse(reference)
	if err != nil {
		return request, nil
	}
	request.Provider = resolved.Provider
	request.Name = resolved.Name
	return request, nil
}

func actionProjectInfo(
	ctx context.Context,
	output *cli.Output,
	router *routing.Router,
	root string,
	request catalog.VersionedRef,
) (infoDocument, error) {
	providers, err := router.ResolveInfoProviders(
		request.Ecosystem, request.Provider)
	if err != nil {
		return nil, infoProviderSelectionFailure(request, err)
	}
	projectInfo, providerErrors, fetchErr := router.GetInfoFirstSuccess(
		ctx, providers, request.Ref)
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
	observed := infoObserveWorkspace(ctx, root)
	lock := infoReadLock(root)
	builds, buildWarnings, err := infoProjectBuilds(ctx, router, projectInfo.Ref)
	if err != nil {
		return nil, err
	}
	warnings = append(warnings, buildWarnings...)

	entry := newInfoProjectEntry(
		projectInfo.Metadata, projectInfo.Ref, request.Version)
	entry.Builds = append(entry.Builds, builds...)
	entry.Installed = infoInstalledAt(root, request.Ref, observed, lock)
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
	notFound := make([]string, 0, len(providerErrors))
	for _, providerErr := range providerErrors {
		if infoIsNotFound(providerErr.Err) {
			notFound = append(notFound, providerErr.Provider.Title())
			continue
		}
		warnings = append(warnings, fmt.Sprintf(
			"information from %s failed: %v",
			providerErr.Provider.Title(),
			providerErr.Err,
		))
	}
	sort.Strings(warnings)
	sort.Strings(notFound)
	if len(notFound) > 0 {
		warnings = append(warnings, "not found on "+strings.Join(notFound, ", "))
	}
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
	lines := make([]string, 0, len(providerErrors))
	allNotFound := len(providerErrors) > 0
	for _, providerErr := range providerErrors {
		if !infoIsNotFound(providerErr.Err) {
			allNotFound = false
		}
		lines = append(lines, infoClean(fmt.Sprintf(
			"%s: %v",
			providerErr.Provider.Title(),
			providerErr.Err,
		), infoTextLine))
	}
	if len(lines) == 0 {
		lines = append(lines, infoClean(err.Error(), infoTextLine))
	}
	sort.Strings(lines)

	if allNotFound {
		return infoDetail(
			"project not found: "+name,
			"Check the project name, or pass provider:project to choose a source.",
			infoErrorNotFound,
			err,
			lines...,
		)
	}
	return infoDetail(
		"cannot retrieve information for "+name,
		"Check the project reference, or pass provider:project to choose a source.",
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
	if infoProviderUsable(request.Provider) {
		requested = request.Provider.String()
	}
	return infoDetail(
		"cannot select an information source",
		"Pass provider:project to choose a source, for example modrinth:project.",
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

func infoIsNotFound(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(strings.ToLower(err.Error()), "not found")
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
