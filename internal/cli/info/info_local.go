package info

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/mclucy/lucy/artifact"
	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/internal/cli"
	"github.com/mclucy/lucy/terminal/report"
	"github.com/mclucy/lucy/terminal/style"
	"github.com/mclucy/lucy/upstream"
	"github.com/mclucy/lucy/upstream/routing"
)

func isArtifactPath(root, path string) (bool, error) {
	if !artifact.SupportsPath(path) {
		return false, nil
	}

	resolved := resolveInfoPath(root, path)
	info, err := os.Stat(resolved)
	if err != nil {
		return true, infoArtifactPathFailure(root, path, err)
	}
	if !info.Mode().IsRegular() {
		return true, &report.Detail{
			Title: infoDisplayPath(root, path) + " is not a regular file",
			Lines: []string{"A directory or special file cannot be inspected."},
			Hint:  "Pass a packaged JAR, ZIP, PYZ, or MCDR file.",
			Code:  infoErrorArtifactRead,
		}
	}
	return true, nil
}

func actionArtifactInfo(
	ctx context.Context,
	output *cli.Output,
	router *routing.Router,
	root string,
	filePath string,
) (infoDocument, error) {
	if err := ctx.Err(); err != nil {
		return nil, infoCancellation(err)
	}
	infos, err := artifact.ReadInfo(filePath)
	if err != nil {
		return nil, infoArtifactReadFailure(root, filePath, err)
	}
	infos = artifact.PreferredPackageInfos(
		infos,
		catalog.EcosystemUnspecified,
	)
	if len(infos) == 0 {
		return nil, infoArtifactEmptyFailure(root, filePath)
	}

	document, warnings, err := buildArtifactDocument(
		ctx,
		router,
		root,
		filePath,
		infos,
	)
	if err != nil {
		return nil, err
	}
	return infoFinalizeDocument(ctx, document, warnings, output)
}

// artifactLookup is the upstream result for one artifact file. Ref is the
// project that matched the file hash, nil when nothing matched. Info is that
// project's metadata, nil when the metadata lookup failed. Warnings holds the
// problems found during the lookup.
type artifactLookup struct {
	Ref      *catalog.VersionedRef
	Info     *upstream.Info
	Warnings []string
}

func (l artifactLookup) Matched() bool {
	return l.Ref != nil
}

func lookupArtifactUpstream(
	ctx context.Context,
	router *routing.Router,
	filePath string,
) (artifactLookup, error) {
	result := artifactLookup{}
	hashLookup := router.ResolveArtifactByHash(
		ctx,
		artifact.File{Path: filePath},
	)
	if err := ctx.Err(); err != nil {
		return result, infoCancellation(err)
	}

	switch lookup := hashLookup.(type) {
	case upstream.Resolved:
		for _, providerErr := range lookup.Errors {
			result.Warnings = append(result.Warnings, fmt.Sprintf(
				"could not look up this file on %s: %v",
				providerErr.Provider.Title(),
				providerErr.Err,
			))
		}
		ref := lookup.Release.Ref
		result.Ref = &ref
	case upstream.Miss:
		result.Warnings = append(
			result.Warnings,
			"no upstream project publishes a file with this hash",
		)
		return result, nil
	case upstream.Failed:
		for _, providerErr := range lookup.Errors {
			result.Warnings = append(result.Warnings, fmt.Sprintf(
				"could not look up this file on %s: %v",
				providerErr.Provider.Title(),
				providerErr.Err,
			))
		}
		result.Warnings = append(
			result.Warnings,
			"could not check whether this file exists upstream",
		)
		return result, nil
	}

	ref := *result.Ref

	providers, err := router.ResolveInfoProviders(ref.Ecosystem, ref.Provider)
	if err != nil {
		result.Warnings = append(result.Warnings, fmt.Sprintf(
			"cannot retrieve upstream metadata for %s: %v",
			ref.StringBase(),
			err,
		))
		return result, nil
	}

	info, providerErrors, lookupErr := router.GetInfoFirstSuccess(
		ctx,
		providers,
		ref.Ref,
	)
	if err := ctx.Err(); err != nil {
		return result, infoCancellation(err)
	}
	for _, providerErr := range providerErrors {
		result.Warnings = append(result.Warnings, fmt.Sprintf(
			"could not retrieve metadata from %s: %v",
			providerErr.Provider.Title(),
			providerErr.Err,
		))
	}
	if lookupErr != nil {
		if failure := infoOperationFailure(ctx, lookupErr); failure != nil {
			return result, failure
		}
		if len(providerErrors) == 0 {
			result.Warnings = append(result.Warnings, fmt.Sprintf(
				"cannot retrieve upstream metadata for %s: %v",
				ref.StringBase(),
				lookupErr,
			))
		}
		return result, nil
	}
	result.Info = &info
	return result, nil
}

func buildArtifactDocument(
	ctx context.Context,
	router *routing.Router,
	root string,
	filePath string,
	infos []artifact.PackageInfo,
) (infoDocument, []string, error) {
	lookup, err := lookupArtifactUpstream(ctx, router, filePath)
	if err != nil {
		return nil, nil, err
	}

	warnings := append([]string{}, lookup.Warnings...)
	single := len(infos) == 1
	attributed := 0
	entries := make([]infoArchiveDocumentEntry, 0, len(infos))
	for _, info := range infos {
		upstreamRef, match := infoArtifactUpstream(info, single, lookup)
		if upstreamRef != nil {
			attributed++
		}
		entries = append(
			entries,
			newInfoArchiveEntry(info, upstreamRef, match),
		)
	}
	if lookup.Ref != nil && !single && attributed == 0 {
		warnings = append(warnings, fmt.Sprintf(
			"the upstream match %s names no package in this archive; upstream details were left out",
			lookup.Ref.String(),
		))
	}
	return newInfoArtifactDocument(
		infoDisplayPath(root, filePath),
		entries,
	), warnings, nil
}

func infoArtifactPathFailure(root, path string, err error) *report.Detail {
	label := infoDisplayPath(root, path)
	if errors.Is(err, os.ErrNotExist) {
		return &report.Detail{
			Title: "file not found: " + label,
			Lines: []string{infoClean(err.Error(), infoTextLine)},
			Hint:  "Check the path, or pass a package reference instead.",
			Code:  infoErrorArtifactMiss,
			Cause: err,
		}
	}
	return &report.Detail{
		Title: "cannot inspect file: " + label,
		Lines: []string{infoClean(err.Error(), infoTextLine)},
		Hint:  "Check that the file is readable.",
		Code:  infoErrorArtifactRead,
		Cause: err,
	}
}

func infoArtifactReadFailure(root, path string, err error) *report.Detail {
	return &report.Detail{
		Title: "cannot read file: " + infoDisplayPath(root, path),
		Lines: []string{infoClean(err.Error(), infoTextLine)},
		Hint:  "Pass a readable JAR, ZIP, PYZ, or MCDR file.",
		Code:  infoErrorArtifactRead,
		Cause: err,
	}
}

func infoArtifactEmptyFailure(root, path string) *report.Detail {
	return &report.Detail{
		Title: "no package information in " + infoDisplayPath(root, path),
		Lines: []string{
			"The archive contains no descriptor Lucy can read.",
		},
		Hint: "Check that the file is a packaged mod or plugin.",
		Code: infoErrorArtifactEmpty,
	}
}

// infoDisplayPath keeps the document's file field and error labels stable
// without exposing an absolute workspace path.
func infoDisplayPath(root, path string) string {
	return infoClean(
		style.DisplayPath(root, resolveInfoPath(root, path)),
		infoTextPath,
	)
}

// resolveInfoPath anchors a user-supplied artifact path at the invocation
// directory; absolute paths pass through unchanged.
func resolveInfoPath(root, path string) string {
	if filepath.IsAbs(path) {
		return filepath.Clean(path)
	}
	return filepath.Join(root, path)
}
