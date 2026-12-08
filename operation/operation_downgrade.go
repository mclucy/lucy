package operation

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"

	"github.com/mclucy/lucy/artifactstore"
	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/filetrack"
	"github.com/mclucy/lucy/install"
	"github.com/mclucy/lucy/internal/workspacewrite"
	"github.com/mclucy/lucy/resolve"
	serverpkg "github.com/mclucy/lucy/server"
	"github.com/mclucy/lucy/upstream/routing"
)

// DowngradeOptions selects an older published version for direct manifest
// roots. Every target moves by the same number of eligible versions.
type DowngradeOptions struct {
	// Steps counts eligible older versions to move: one selects the version
	// immediately older than the lock, two the next one, and so on. Zero means
	// one; negative values are invalid.
	Steps int
	// Install carries the shared installation options. Locked and Offline are
	// rejected because a downgrade must resolve candidate history.
	Install install.Converge
}

// Downgrade moves each requested direct root to an older published version,
// then resolves and installs the whole graph as one transaction. The runtime
// and the packages nobody requested stay at their locked versions where the
// dependency graph allows it.
func (s *Service) Downgrade(
	ctx context.Context,
	root string,
	args []string,
	ecosystem catalog.Ecosystem,
	opts DowngradeOptions,
) (result *install.Result, resultErr error) {
	steps := opts.Steps
	switch {
	case steps < 0:
		return nil, fmt.Errorf("downgrade steps must not be negative")
	case steps == 0:
		steps = 1
	}
	if len(args) == 0 {
		return nil, fmt.Errorf("downgrade requires at least one direct package")
	}
	if opts.Install.Locking == install.LockedRefused {
		return nil, fmt.Errorf("downgrade cannot run with --locked; it must resolve an older version")
	}
	if opts.Install.Offline {
		return nil, fmt.Errorf("downgrade cannot run with --offline; candidate history requires network access")
	}
	switch opts.Install.Strictness {
	case resolve.StrictnessStrict, resolve.StrictnessAcceptPackageConflicts:
	default:
		return nil, fmt.Errorf("downgrade cannot accept a graph with runtime problems")
	}
	absolute, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	root = absolute
	d, old, err := commandDocuments(root, s.logger)
	if err != nil {
		return nil, err
	}
	if old == nil {
		return nil, fmt.Errorf("lucy-lock.yaml is required; run lucy install first")
	}
	baseManifest, err := d.Fingerprint()
	if err != nil {
		return nil, err
	}
	if old.ManifestFingerprint != baseManifest {
		return nil, fmt.Errorf("manifest changed since the lock; run lucy install first")
	}
	baseLock, err := old.Fingerprint()
	if err != nil {
		return nil, err
	}
	lease, err := artifactstore.AcquireOperation()
	if err != nil {
		return nil, err
	}
	defer func() { resultErr = errors.Join(resultErr, lease.Close()) }()
	writer, err := workspacewrite.Lock(root, s.logger)
	if err != nil {
		return nil, err
	}
	defer func() { resultErr = errors.Join(resultErr, writer.Close()) }()
	if err := filetrack.RecoverLocked(root, s.logger); err != nil {
		return nil, err
	}
	// Recovery may have replaced documents, so capture their exact state now:
	// this is the base the plan answers, and ApplyPlan may write nothing else.
	baseDocuments, err := install.CaptureWorkspaceDocuments(root)
	if err != nil {
		return nil, err
	}
	if err := verifyRecoveredBase(
		baseDocuments,
		baseManifest,
		d.Name,
		baseLock,
		"downgrade",
	); err != nil {
		return nil, err
	}
	targets, err := s.selectDowngradeTargets(ctx, d, old, args, ecosystem, steps)
	if err != nil {
		return nil, err
	}
	materialize, fetch := s.install.Materializer(opts.Install.Acquisition)
	// The lock's core modules describe the frozen runtime. A lock that
	// predates recording them needs the artifact, and failing to read it
	// would make the resolution answer a different runtime.
	coreModules, err := routing.CoreModules(
		ctx,
		old.Server.Product,
		old.Server.Artifact,
		materialize,
	)
	if err != nil {
		return nil, fmt.Errorf("read server core modules: %w", err)
	}
	nextManifest, err := cloneManifest(d)
	if err != nil {
		return nil, err
	}
	var manifestChanges []install.ManifestChange
	for _, target := range targets {
		if err := setDowngradeSelector(nextManifest, target, target.Version); err != nil {
			return nil, err
		}
		if target.Requirement.Selector == target.Version {
			continue
		}
		manifestChanges = append(manifestChanges, install.ManifestChange{
			Reference:        target.Reference,
			PreviousSelector: target.Requirement.Selector,
			Selector:         target.Version,
		})
	}
	candidates, err := downgradeCandidateSource(s.source.Candidates, targets)
	if err != nil {
		return nil, err
	}
	lockTarget := upgradeTarget(old, coreModules)
	dependencies := opts.Install.Dependencies.ResolveMode()
	if dependencies == resolve.DependenciesDeclaredOnly {
		dependencies = resolve.DependenciesRequired
	}
	var trace resolve.Trace
	if opts.Install.Acquisition.Trace != nil {
		trace = opts.Install.Acquisition.Trace.Resolve
	}
	packages, warnings, err := resolve.Packages(resolve.PackagesRequest{
		Context:        ctx,
		Manifest:       nextManifest,
		Previous:       old.Packages,
		PreviousTarget: lockTarget,
		Target:         lockTarget,
		Candidates:     candidates,
		Materialize:    materialize,
		Strictness:     opts.Install.Strictness,
		Dependencies:   dependencies,
		Cache:          resolve.NewAnalysisCache(),
		Logger:         s.logger,
		Trace:          trace,
	})
	if err != nil {
		return nil, err
	}
	if err := verifyDowngradeSelection(packages, targets); err != nil {
		return nil, err
	}
	if opts.Install.Dependencies == install.OptionalDependencies {
		if err := recordResolvedRequirements(nextManifest, packages); err != nil {
			return nil, err
		}
	}
	if err := nextManifest.Normalize(); err != nil {
		return nil, err
	}
	bindRootRequirements(nextManifest, packages)
	nextFingerprint, err := nextManifest.Fingerprint()
	if err != nil {
		return nil, err
	}
	resolved := &document.Lock{
		SchemaVersion:       document.LockSchemaVersion,
		ManifestFingerprint: nextFingerprint,
		Server:              old.Server,
		MCDR:                old.MCDR,
		Packages:            packages,
		Files:               slices.Clone(nextManifest.Files),
	}
	if err := resolved.Validate(); err != nil {
		return nil, err
	}
	publishManifest := true
	preview := install.Preview{
		Base:            baseDocuments,
		Manifest:        nextManifest,
		Previous:        old,
		Resolved:        resolved,
		PublishManifest: publishManifest,
		PublishLock:     true,
	}
	result, err = s.install.Sync(ctx, root, preview)
	if err != nil {
		return nil, err
	}
	result.Outcome = install.Resolved{Reason: "package downgrade"}
	result.ManifestChanges = manifestChanges
	result.Warnings = warningStrings(warnings)
	result.Fetch = *fetch
	preview.Facts = result
	// The commit takes the writer lock itself and rechecks the fingerprints
	// this decision recorded, so the planning lock must be released first.
	if err := writer.Close(); err != nil {
		return nil, err
	}
	return s.install.Sync(ctx, root, install.Apply{
		Preview:     preview,
		Acquisition: opts.Install.Acquisition,
	})
}

// recordResolvedRequirements adds optional dependencies without replacing
// selectors, file patterns, or enabled state already declared in the manifest.
func recordResolvedRequirements(d *document.Manifest, packages []document.Package) error {
	for i := range packages {
		p := &packages[i]
		for _, requirement := range p.Requirements() {
			if _, _, declared := manifestRootRequirement(d, p.Ecosystem, requirement.Reference); declared {
				continue
			}
			recorded := requirement.Requirement
			if p.Environment == serverpkg.EnvironmentMCDR {
				if d.MCDR == nil {
					return fmt.Errorf("resolution selected MCDR package %s but the manifest has no MCDR runtime", p.ProjectID)
				}
				d.MCDR.Packages[requirement.Reference] = recorded
				continue
			}
			if d.Server.Packages[p.Ecosystem] == nil {
				d.Server.Packages[p.Ecosystem] = map[string]document.Requirement{}
			}
			d.Server.Packages[p.Ecosystem][requirement.Reference] = recorded
		}
	}
	return nil
}
