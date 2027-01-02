package modrinth

import (
	"context"
	"fmt"
	"slices"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/upstream"
	"github.com/mclucy/lucy/version"
)

func (p *Provider) Candidates(ctx context.Context, project, minecraft string, loader catalog.Ecosystem) ([]upstream.Candidate, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	versions, err := p.listVersions(ctx, catalog.Name(project))
	if err != nil {
		return nil, err
	}
	eligible := make([]*versionResponse, 0, len(versions))
	for _, v := range versions {
		if v == nil {
			continue
		}
		if v.Status != "" && v.Status != "listed" {
			continue
		}
		if !slices.Contains(v.GameVersions, minecraft) || !versionSupportsLoader(v, loader) {
			continue
		}
		eligible = append(eligible, v)
	}
	// Resolving every pinned dependency version in one fan-out keeps the
	// catalogue from requesting the same version once per candidate.
	dependencies := p.pinnedVersionLookup(ctx, eligible)
	var out []upstream.Candidate
	for _, v := range eligible {
		// Modrinth infers the first file as primary when no file carries the
		// flag, so a version without a marked primary still must produce a
		// primary candidate instead of losing every candidate to the check
		// in resolve.
		unmarked := !slices.ContainsFunc(v.Files, func(f fileResponse) bool { return f.IsPrimary })
		for i, f := range v.Files {
			if f.FileType != "" {
				continue
			}
			role := upstream.FileAdditional
			if f.IsPrimary || (unmarked && i == 0) {
				role = upstream.FilePrimary
			}
			c, err := p.candidateFromVersion(
				ctx,
				v,
				f,
				role,
				requireDependencies,
				dependencies,
			)
			if err != nil {
				return nil, err
			}
			out = append(out, c)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf(
			"%w: modrinth project %s has no %s release for Minecraft %s",
			upstream.ErrNoCompatibleBuilds,
			project,
			loader,
			minecraft,
		)
	}
	return out, nil
}

// dependencyPolicy selects what a candidate builder does when a pinned
// dependency version cannot be resolved.
type dependencyPolicy uint8

const (
	requireDependencies dependencyPolicy = iota
	tolerateDependencyGaps
)

// candidateFromVersion builds the candidate for one file of a version. The
// caller owns the file role. lookup resolves a dependency whose project is
// carried by its version; nil reads the version endpoint per dependency. A
// hash identification tolerates dependency gaps because the installed bytes
// already establish the release; a catalogue listing treats the failure as
// fatal.
func (p *Provider) candidateFromVersion(
	ctx context.Context,
	v *versionResponse,
	f fileResponse,
	role upstream.FileRole,
	policy dependencyPolicy,
	lookup versionByIdLookup,
) (upstream.Candidate, error) {
	hashes := map[string]string{}
	if f.Hashes.Sha512 != "" {
		hashes["sha512"] = f.Hashes.Sha512
	}
	if f.Hashes.Sha1 != "" {
		hashes["sha1"] = f.Hashes.Sha1
	}
	c := upstream.Candidate{
		Artifact: catalog.Artifact{
			Provider:  catalog.ProviderModrinth,
			ProjectID: v.ProjectId,
			ReleaseID: v.ID,
			FileID:    f.ID,
			Version:   version.Version(v.VersionNumber),
			Filename:  f.Filename,
			URL:       f.URL,
			Hashes:    hashes,
		},
		Channel:      upstream.ParseReleaseChannel(v.VersionType),
		PublishedAt:  v.DatePublished,
		FileRole:     role,
		Dependencies: []upstream.ProjectDependency{},
	}
	for _, d := range v.Dependencies {
		projectID := d.ProjectId
		if projectID == "" && d.VersionId != "" {
			pinned, e := p.resolveVersionById(ctx, lookup, d.VersionId)
			if e != nil {
				if ctx.Err() != nil {
					return upstream.Candidate{}, ctx.Err()
				}
				if policy == requireDependencies {
					return upstream.Candidate{}, e
				}
				p.logger.Debug(
					"modrinth: dependency metadata incomplete",
					"version", d.VersionId,
					"error", e,
				)
				c.Knowledge |= upstream.KnowledgeDependenciesUnknown
				continue
			}
			projectID = pinned.ProjectId
		}
		if projectID != "" {
			c.Dependencies = append(c.Dependencies, upstream.ProjectDependency{
				Provider:  catalog.ProviderModrinth,
				ProjectID: projectID,
				ReleaseID: d.VersionId,
				Role:      catalog.ParseDependencyRole(d.DependencyType),
			})
		}
	}
	return c, nil
}
