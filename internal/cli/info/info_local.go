package info

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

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
	if prefix, _, ok := strings.Cut(path, ":"); ok {
		if provider, known := catalog.ParseProvider(prefix); known && provider.IsPackageRegistry() {
			return false, nil
		}
	}
	resolved := resolveInfoPath(root, path)
	info, err := os.Stat(resolved)
	if err != nil {
		return true, infoArtifactPathFailure(root, path, err)
	}
	if !info.Mode().IsRegular() {
		return true, infoDetail(
			infoDisplayPath(root, path)+" is not a regular file",
			"Pass a packaged JAR, ZIP, PYZ, or MCDR file.",
			infoErrorArtifactRead,
			nil,
			"A directory or special file cannot be inspected.",
		)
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
	infos = artifact.PreferredPackageInfos(infos, catalog.EcosystemUnspecified)
	if len(infos) == 0 {
		return nil, infoArtifactEmptyFailure(root, filePath)
	}
	document, warnings, err := buildArtifactDocument(ctx, router, root, filePath, infos)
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

func lookupArtifactUpstream(
	ctx context.Context,
	router *routing.Router,
	filePath string,
	infos []artifact.PackageInfo,
) (artifactLookup, error) {
	result := artifactLookup{}
	hashLookup := router.ResolveArtifactByHash(ctx, artifact.File{Path: filePath})
	if err := ctx.Err(); err != nil {
		return result, infoCancellation(err)
	}

	var projectID string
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
		ref.Provider = lookup.Provider
		// Different loaders can describe the same package in one archive.
		for i := 1; i < len(infos); i++ {
			if infos[i].Ref.Name == infos[0].Ref.Name {
				continue
			}
			result.Warnings = append(result.Warnings, fmt.Sprintf(
				"the file hash matches %s, but does not identify individual packages in this archive",
				ref.String(),
			))
			return result, nil
		}
		projectID = lookup.Release.Candidate.ProjectID
		result.Ref = &ref
	case upstream.Miss:
		result.Warnings = append(result.Warnings, "no upstream project publishes a file with this hash")
		return result, nil
	case upstream.Failed:
		for _, providerErr := range lookup.Errors {
			result.Warnings = append(result.Warnings, fmt.Sprintf(
				"could not look up this file on %s: %v",
				providerErr.Provider.Title(),
				providerErr.Err,
			))
		}
		result.Warnings = append(result.Warnings, "could not check whether this file exists upstream")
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
	info, providerErrors, lookupErr := router.LookupInfo(ctx, providers, ref.Ref)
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
	sameProject := info.Ref == ref.Ref
	if projectID != "" && info.ProjectID != "" {
		sameProject = info.Ref.Provider == ref.Provider && info.ProjectID == projectID
	}
	if !sameProject {
		result.Warnings = append(result.Warnings,
			"the project metadata does not match the file hash result for "+ref.StringBase())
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
	lookup, err := lookupArtifactUpstream(
		ctx,
		router,
		filePath,
		infos,
	)
	if err != nil {
		return nil, nil, err
	}
	entries := make([]infoArchiveDocumentEntry, 0, len(infos))
	for _, info := range infos {
		entries = append(entries, newInfoArchiveEntry(info, lookup.Ref, lookup.Info))
	}
	return newInfoArtifactDocument(infoDisplayPath(root, filePath), entries), lookup.Warnings, nil
}

func infoArtifactPathFailure(root, path string, err error) *report.Detail {
	label := infoDisplayPath(root, path)
	line := infoClean(err.Error(), infoTextLine)
	if errors.Is(err, os.ErrNotExist) {
		return infoDetail(
			"file not found: "+label,
			"Check the path, or pass a package reference instead.",
			infoErrorArtifactMiss,
			err,
			line,
		)
	}
	return infoDetail(
		"cannot inspect file: "+label,
		"Check that the file is readable.",
		infoErrorArtifactRead,
		err,
		line,
	)
}

func infoArtifactReadFailure(root, path string, err error) *report.Detail {
	return infoDetail(
		"cannot read file: "+infoDisplayPath(root, path),
		"Pass a readable JAR, ZIP, PYZ, or MCDR file.",
		infoErrorArtifactRead,
		err,
		infoClean(err.Error(), infoTextLine),
	)
}

func infoArtifactEmptyFailure(root, path string) *report.Detail {
	return infoDetail(
		"no package information in "+infoDisplayPath(root, path),
		"Check that the file is a packaged mod or plugin.",
		infoErrorArtifactEmpty,
		nil,
		"The archive contains no descriptor Lucy can read.",
	)
}

// infoDisplayPath keeps the document's file field and error labels stable
// without exposing an absolute workspace path.
func infoDisplayPath(root, path string) string {
	return infoClean(style.DisplayPath(root, resolveInfoPath(root, path)), infoTextPath)
}

// resolveInfoPath anchors a user-supplied artifact path at the invocation
// directory; absolute paths pass through unchanged.
func resolveInfoPath(root, path string) string {
	if filepath.IsAbs(path) {
		return filepath.Clean(path)
	}
	return filepath.Join(root, path)
}
