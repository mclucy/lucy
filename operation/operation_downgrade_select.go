package operation

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/resolve"
	serverpkg "github.com/mclucy/lucy/server"
	"github.com/mclucy/lucy/upstream"
	versionpkg "github.com/mclucy/lucy/version"
)

// downgradeTarget is one direct manifest root pinned to a chosen older build.
type downgradeTarget struct {
	rootChoice
	Version   versionpkg.Version
	Candidate upstream.Candidate
}

// selectDowngradeTargets resolves each argument to an enabled direct manifest
// root and picks the older build the requested step count names.
func (s *Service) selectDowngradeTargets(
	ctx context.Context,
	d *document.Manifest,
	old *document.Lock,
	args []string,
	ecosystem catalog.Ecosystem,
	steps int,
) ([]downgradeTarget, error) {
	ecosystem, err := servedEcosystem(d, ecosystem)
	if err != nil {
		return nil, err
	}
	packages, err := manifestPackages(d, ecosystem, false)
	if err != nil {
		return nil, err
	}
	targets := make([]downgradeTarget, 0, len(args))
	seen := make(map[*document.Package]string, len(args))
	for _, raw := range args {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		request, err := commandReference(
			old,
			packages,
			raw,
			ecosystem,
		)
		if err != nil {
			return nil, err
		}
		if strings.Contains(raw, "@") ||
			(request.Version != "" && request.Version != versionpkg.Any) {
			return nil, fmt.Errorf("downgrade targets name packages, not versions: %s", raw)
		}
		ref := request.StringBase()
		environment, requirement, declared := manifestRootRequirement(d, ecosystem, ref)
		if !declared {
			return nil, fmt.Errorf(
				"package %s is not a direct requirement of ecosystem %s; only direct manifest packages can be downgraded",
				ref, ecosystem,
			)
		}
		if requirement.State == document.RequirementDisabled {
			return nil, fmt.Errorf("package %s is disabled in the manifest; enable it before downgrading", ref)
		}
		root := rootChoice{
			Environment: environment,
			Ecosystem:   ecosystem,
			Reference:   ref,
			Requirement: requirement,
		}
		if err := root.bind(old); err != nil {
			return nil, err
		}
		previous := root.Previous
		if prior, exists := seen[previous]; exists {
			if prior == ref {
				return nil, fmt.Errorf("package %s is named more than once", ref)
			}
			return nil, fmt.Errorf(
				"packages %s and %s are the same locked upstream package %s:%s; downgrade it once",
				prior, ref, previous.Provider, previous.ProjectID,
			)
		}
		seen[previous] = ref
		targets = append(targets, downgradeTarget{rootChoice: root})
	}
	// Reject missing or ambiguous local roots before fetching any history.
	for i := range targets {
		target := &targets[i]
		target.Version, target.Candidate, err = s.selectDowngradeVersion(
			ctx,
			old,
			target.rootChoice,
			steps,
		)
		if err != nil {
			return nil, err
		}
	}
	return targets, nil
}

func manifestRootRequirement(
	d *document.Manifest,
	ecosystem catalog.Ecosystem,
	ref string,
) (serverpkg.Environment, document.Requirement, bool) {
	if ecosystem == catalog.EcosystemMCDR {
		if d.MCDR == nil {
			return serverpkg.EnvironmentMCDR, document.Requirement{}, false
		}
		requirement, ok := d.MCDR.Packages[ref]
		return serverpkg.EnvironmentMCDR, requirement, ok
	}
	requirement, ok := d.Server.Packages[ecosystem][ref]
	return serverpkg.EnvironmentServer, requirement, ok
}

type downgradeVersionRecord struct {
	parsed versionpkg.ResolvableVersion
	best   upstream.Candidate
}

// selectDowngradeVersion picks the older version label at the requested step
// and one deterministic build inside that label. The locked version is the
// baseline; upstream ordering only decides which older labels exist.
func (s *Service) selectDowngradeVersion(
	ctx context.Context,
	old *document.Lock,
	root rootChoice,
	steps int,
) (versionpkg.Version, upstream.Candidate, error) {
	ecosystem, ref := root.Ecosystem, root.Reference
	requirement, previous := root.Requirement, root.Previous
	dialect := upgradeArtifactDialect(ecosystem)
	if !dialect.Valid() || dialect == versionpkg.DialectOpaque {
		return "", upstream.Candidate{}, fmt.Errorf(
			"%s package versions have no ordering; cannot downgrade %s",
			ecosystem, ref,
		)
	}
	locked, err := versionpkg.ParseVersion(previous.Version, dialect)
	if err != nil {
		return "", upstream.Candidate{}, fmt.Errorf(
			"locked version %s of %s is not a comparable %s version: %w",
			previous.Version, ref, dialect, err,
		)
	}
	list, err := s.source.Candidates(
		ctx,
		root.Provider,
		previous.ProjectID,
		string(old.Server.Minecraft),
		ecosystem,
	)
	if err != nil {
		return "", upstream.Candidate{}, fmt.Errorf("list %s builds: %w", ref, err)
	}
	if err := root.validateCandidates(list); err != nil {
		return "", upstream.Candidate{}, err
	}
	records := map[versionpkg.Version]downgradeVersionRecord{}
	for _, candidate := range list {
		if requirement.FilePattern != "" {
			match, err := filepath.Match(requirement.FilePattern, candidate.Filename)
			if err != nil {
				return "", upstream.Candidate{}, fmt.Errorf(
					"invalid file pattern %q for %s: %w",
					requirement.FilePattern, ref, err,
				)
			}
			if !match {
				continue
			}
		} else if candidate.FileRole != upstream.FilePrimary {
			continue
		}
		record, seen := records[candidate.Version]
		if seen {
			if betterDowngradeCandidate(candidate, record.best) {
				record.best = candidate
				records[candidate.Version] = record
			}
			continue
		}
		candidateVersion, err := versionpkg.ParseVersion(candidate.Version, dialect)
		if err != nil {
			s.logger.Debug(
				"downgrade: candidate version is not comparable",
				"package", ref,
				"version", candidate.Version,
				"error", err,
			)
			continue
		}
		comparison, canCompare := versionpkg.Compare(candidateVersion, locked)
		if !canCompare || comparison >= 0 {
			continue
		}
		records[candidate.Version] = downgradeVersionRecord{
			parsed: candidateVersion,
			best:   candidate,
		}
	}
	labels := make([]versionpkg.Version, 0, len(records))
	for label := range records {
		labels = append(labels, label)
	}
	slices.SortFunc(labels, func(a, b versionpkg.Version) int {
		comparison, canCompare := versionpkg.Compare(records[a].parsed, records[b].parsed)
		if canCompare && comparison != 0 {
			return -comparison
		}
		return strings.Compare(string(a), string(b))
	})
	if steps > len(labels) {
		return "", upstream.Candidate{}, fmt.Errorf(
			"cannot downgrade %s from %s by %d step(s): only %d older version(s) available for Minecraft %s",
			ref, previous.Version, steps, len(labels), old.Server.Minecraft,
		)
	}
	selected := labels[steps-1]
	return selected, records[selected].best, nil
}

// betterDowngradeCandidate reports whether a wins over b for the same version
// label: the newest artifact, then stable lexical identity as a tie breaker.
func betterDowngradeCandidate(a, b upstream.Candidate) bool {
	if n := a.PublishedAt.Compare(b.PublishedAt); n != 0 {
		return n > 0
	}
	if n := strings.Compare(a.ReleaseID, b.ReleaseID); n != 0 {
		return n < 0
	}
	if n := strings.Compare(a.FileID, b.FileID); n != 0 {
		return n < 0
	}
	return a.Filename < b.Filename
}

// Downgrade passes the complete lock to resolution, so target lookups
// already use the locked project ID.
func downgradeCandidateSource(
	next resolve.CandidateSource,
	targets []downgradeTarget,
) resolve.CandidateSource {
	chosen := make(map[candidateProjectKey]*downgradeTarget, len(targets))
	for i := range targets {
		target := &targets[i]
		chosen[target.projectKey()] = target
	}
	return func(
		ctx context.Context,
		provider catalog.Provider,
		project, minecraft string,
		ecosystem catalog.Ecosystem,
	) ([]upstream.Candidate, error) {
		key := candidateProjectKey{provider: provider, ecosystem: ecosystem, project: project}
		if target := chosen[key]; target != nil {
			return []upstream.Candidate{target.Candidate}, nil
		}
		return next(ctx, provider, project, minecraft, ecosystem)
	}
}

// verifyDowngradeSelection ensures resolution committed exactly the build the
// selection chose, not merely another build carrying the same version label.
func verifyDowngradeSelection(packages []document.Package, targets []downgradeTarget) error {
	for _, target := range targets {
		selected := selectedRootPackage(packages, target.rootChoice)
		if selected == nil {
			return fmt.Errorf("resolution did not select %s", target.Reference)
		}
		candidate := target.Candidate
		if selected.Version != candidate.Version || !selected.SamePublishedFile(&candidate.Artifact) {
			return fmt.Errorf(
				"resolution selected %s %s (%s:%s/%s) instead of requested %s (%s:%s/%s)",
				target.Reference,
				selected.Version,
				selected.Provider,
				selected.ReleaseID,
				selected.FileID,
				candidate.Version,
				candidate.Provider,
				candidate.ReleaseID,
				candidate.FileID,
			)
		}
	}
	return nil
}
