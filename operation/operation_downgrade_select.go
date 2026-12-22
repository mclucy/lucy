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

// downgradePreviousKey identifies one locked upstream package. Two manifest
// references that share it name the same package and cannot be downgraded
// separately.
type downgradePreviousKey struct {
	Provider    catalog.Provider
	Project     string
	Environment serverpkg.Environment
	Ecosystem   catalog.Ecosystem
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
	seen := map[string]bool{}
	seenPrevious := map[downgradePreviousKey]string{}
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
		if seen[ref] {
			return nil, fmt.Errorf("package %s is named more than once", ref)
		}
		seen[ref] = true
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
		root, err := newRootChoice(environment, ecosystem, ref, requirement, old, false)
		if err != nil {
			return nil, err
		}
		previous := root.Previous
		identity := downgradePreviousKey{
			Provider:    previous.Provider,
			Project:     previous.ProjectID,
			Environment: previous.Environment,
			Ecosystem:   previous.Ecosystem,
		}
		if prior, exists := seenPrevious[identity]; exists {
			return nil, fmt.Errorf(
				"packages %s and %s are the same locked upstream package %s:%s; downgrade it once",
				prior, ref, previous.Provider, previous.ProjectID,
			)
		}
		seenPrevious[identity] = ref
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
	id, err := upstream.CandidateProjectID(root.Provider, list)
	if err != nil {
		return "", upstream.Candidate{}, fmt.Errorf("list %s builds: %w", ref, err)
	}
	if id != "" && id != previous.ProjectID {
		return "", upstream.Candidate{}, fmt.Errorf("%s: expected project ID %q, got %q", ref, previous.ProjectID, id)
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

// downgradeCandidateSource pins a validated project ID, not the spelling
// used to request it. Other spellings must resolve to that ID first.
func downgradeCandidateSource(
	next resolve.CandidateSource,
	targets []downgradeTarget,
) (resolve.CandidateSource, error) {
	chosen := make(map[candidateProjectKey]*downgradeTarget, len(targets))
	for i := range targets {
		target := &targets[i]
		key := candidateProjectKey{
			provider:  target.Provider,
			ecosystem: target.Ecosystem,
			id:        target.Candidate.ProjectID,
		}
		if prior := chosen[key]; prior != nil && !prior.Candidate.SamePublishedFile(&target.Candidate.Artifact) {
			return nil, fmt.Errorf(
				"packages %s and %s resolve to the same upstream project with different builds",
				prior.Reference, target.Reference,
			)
		}
		chosen[key] = target
	}
	return func(
		ctx context.Context,
		provider catalog.Provider,
		project, minecraft string,
		ecosystem catalog.Ecosystem,
	) ([]upstream.Candidate, error) {
		key := candidateProjectKey{provider: provider, ecosystem: ecosystem, id: project}
		if target := chosen[key]; target != nil {
			return []upstream.Candidate{target.Candidate}, nil
		}
		list, err := next(ctx, provider, project, minecraft, ecosystem)
		if err != nil {
			return nil, err
		}
		id, err := upstream.CandidateProjectID(provider, list)
		if err != nil {
			return nil, err
		}
		key.id = id
		if target := chosen[key]; target != nil {
			return []upstream.Candidate{target.Candidate}, nil
		}
		return list, nil
	}, nil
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
