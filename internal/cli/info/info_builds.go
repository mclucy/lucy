package info

import (
	"context"
	"fmt"
	"slices"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/upstream"
	"github.com/mclucy/lucy/upstream/routing"
)

// infoProjectBuilds lists every published build the source can report. The
// project document survives a listing failure; the failure becomes a warning.
func infoProjectBuilds(
	ctx context.Context,
	router *routing.Router,
	ref catalog.Ref,
) ([]infoBuild, []string, error) {
	if !infoProviderUsable(ref.Provider) {
		return nil, nil, nil
	}
	builds, err := router.Builds(ctx, ref)
	if err != nil {
		if failure := infoOperationFailure(ctx, err); failure != nil {
			return nil, nil, failure
		}
		warning := fmt.Sprintf("could not list builds from %s: %v", infoProviderLabel(ref.Provider), err)
		return nil, []string{warning}, nil
	}
	return infoBuildsFromUpstream(builds), nil, nil
}

func infoBuildsFromUpstream(builds []upstream.Build) []infoBuild {
	converted := make([]infoBuild, 0, len(builds))
	for _, build := range builds {
		converted = append(converted, infoBuild{
			Version:      infoClean(build.Version, infoTextLine),
			GameVersions: infoCleanList(build.GameVersions),
			Loaders:      infoCleanList(build.Loaders),
			Channel:      infoClean(build.Channel, infoTextLine),
			Published:    build.Published,
		})
	}
	return converted
}

func infoCleanList(values []string) []string {
	cleaned := make([]string, 0, len(values))
	for _, value := range values {
		if value = infoClean(value, infoTextLine); value != "" {
			cleaned = append(cleaned, value)
		}
	}
	return cleaned
}

// infoBuildsNewestFirst orders the bounded human view. Builds without a
// publication date stay last without inventing an order among themselves.
func infoBuildsNewestFirst(builds []infoBuild) []infoBuild {
	sorted := slices.Clone(builds)
	slices.SortStableFunc(sorted, func(a, b infoBuild) int {
		return b.Published.Compare(a.Published)
	})
	return sorted
}
