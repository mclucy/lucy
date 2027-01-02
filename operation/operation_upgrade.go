package operation

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/mclucy/lucy/artifact"
	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/install"
	"github.com/mclucy/lucy/javaruntime"
	"github.com/mclucy/lucy/resolve"
	"github.com/mclucy/lucy/upstream/routing"
	versionpkg "github.com/mclucy/lucy/version"
)

// UpgradePlan is a previewed upgrade and the installation operation that
// applies it.
type UpgradePlan struct {
	Result *install.Result
	Apply  install.Apply
}

// pinnedRoots reads a workspace that plans a change to direct roots. Both
// documents are required, and the lock must still match the manifest.
func pinnedRoots(
	w *workspaceSession,
) (*document.Manifest, *document.Lock, install.WorkspaceDocuments, error) {
	d, old, err := w.documents()
	if err != nil {
		return nil, nil, install.WorkspaceDocuments{}, err
	}
	if d == nil {
		return nil, nil, install.WorkspaceDocuments{}, fmt.Errorf("lucy.yaml is required; run lucy init first")
	}
	if old == nil {
		return nil, nil, install.WorkspaceDocuments{}, fmt.Errorf("lucy-lock.yaml is required; run lucy install first")
	}
	fingerprint, err := d.Fingerprint()
	if err != nil {
		return nil, nil, install.WorkspaceDocuments{}, err
	}
	if old.ManifestFingerprint != fingerprint {
		return nil, nil, install.WorkspaceDocuments{}, fmt.Errorf("manifest changed since the lock; run lucy install first")
	}
	documents, err := w.pin()
	if err != nil {
		return nil, nil, install.WorkspaceDocuments{}, err
	}
	return d, old, documents, nil
}

// lockedResolutionTarget describes the frozen runtime of a lock.
func (s *Service) lockedResolutionTarget(
	ctx context.Context,
	old *document.Lock,
	materialize artifact.Materializer,
) (resolve.Target, error) {
	// The lock's core modules describe the frozen runtime. A lock that
	// predates recording them needs the artifact, and failing to read it
	// would make the resolution answer a different runtime.
	coreModules, err := routing.CoreModules(
		ctx, old.Server.Product, old.Server.Artifact, materialize,
	)
	if err != nil {
		return resolve.Target{}, fmt.Errorf("read server core modules: %w", err)
	}
	target := targetFromLock(old)
	target.CoreModules = coreModules
	return target, nil
}

func targetFromLock(old *document.Lock) resolve.Target {
	mcdrVersion := ""
	if old.MCDR != nil {
		mcdrVersion = string(old.MCDR.Version)
	}
	return resolve.Target{
		Product:     old.Server.Product,
		Minecraft:   old.Server.Minecraft,
		CoreVersion: old.Server.CoreVersion,
		MCDRVersion: mcdrVersion,
		CoreModules: old.Server.Artifact.Modules,
	}
}

// resolutionLock builds the lock a root change publishes from the runtime the
// previous lock recorded.
func resolutionLock(
	manifest *document.Manifest,
	old *document.Lock,
	packages []document.Package,
) (*document.Lock, error) {
	fingerprint, err := manifest.Fingerprint()
	if err != nil {
		return nil, err
	}
	return &document.Lock{
		SchemaVersion:       document.LockSchemaVersion,
		ManifestFingerprint: fingerprint,
		Server:              old.Server,
		MCDR:                old.MCDR,
		Packages:            packages,
		Files:               slices.Clone(manifest.Files),
	}, nil
}

// bindRootRequirements copies the requirement of the declaring section onto
// the resolved binding. One reference can appear in several sections, and each
// binding must keep the values its own section declares.
func bindRootRequirements(manifest *document.Manifest, packages []document.Package) {
	for i := range packages {
		bindings := packages[i].Requirements()
		for j := range bindings {
			_, requirement, ok := manifestRootRequirement(
				manifest,
				packages[i].Ecosystem,
				bindings[j].Reference,
			)
			if ok {
				bindings[j].Requirement = requirement
			}
		}
	}
}

// PlanUpgrade resolves the chosen manifest roots to their newest compatible
// versions without staging or committing. An empty targets list advances every
// enabled root; roots that are not chosen stay at their locked builds.
func (s *Service) PlanUpgrade(
	ctx context.Context,
	root string,
	targets []string,
	opts install.Acquisition,
) (plan *UpgradePlan, resultErr error) {
	if opts.Offline {
		return nil, fmt.Errorf("upgrade cannot run with --offline; newer versions require network access")
	}
	root, err := absoluteRoot(root)
	if err != nil {
		return nil, err
	}
	lease, err := s.install.AcquireArtifactLease()
	if err != nil {
		return nil, err
	}
	defer func() { resultErr = errors.Join(resultErr, lease.Close()) }()
	resultErr = s.withWorkspace(root, func(w *workspaceSession) error {
		var planErr error
		plan, planErr = s.planUpgrade(ctx, w, targets, opts)
		return planErr
	})
	return plan, resultErr
}

// planUpgrade resolves the chosen roots of an opened workspace. The caller
// holds the writer lock through the preview.
func (s *Service) planUpgrade(
	ctx context.Context,
	w *workspaceSession,
	targets []string,
	opts install.Acquisition,
) (*UpgradePlan, error) {
	d, old, baseDocuments, err := pinnedRoots(w)
	if err != nil {
		return nil, err
	}
	fixedJava, err := s.upgradePreflight(ctx, w.Root, d, old)
	if err != nil {
		return nil, err
	}
	roots, err := rootChoices(d, old)
	if err != nil {
		return nil, err
	}
	selected, err := upgradeTargets(roots, targets)
	if err != nil {
		return nil, err
	}
	resolutionManifest, err := d.Clone()
	if err != nil {
		return nil, err
	}
	finalManifest, err := d.Clone()
	if err != nil {
		return nil, err
	}
	for _, manifestRoot := range roots {
		selector := manifestRoot.Requirement.Selector
		if selected[manifestRoot.Reference] {
			// A concrete pin selects one version, so clear it. A floating
			// selector already asks for the newest compatible build.
			if selector != "" && !selector.CanInfer() {
				selector = versionpkg.Any
			}
		} else {
			selector = upgradeBuildSelector(manifestRoot.Previous)
		}
		if err := resolutionManifest.SetRootSelector(
			manifestRoot.Environment, manifestRoot.Ecosystem,
			manifestRoot.Reference, selector,
		); err != nil {
			return nil, err
		}
	}
	if err := resolutionManifest.Normalize(); err != nil {
		return nil, err
	}
	materialize, fetch := s.install.Materializer(opts)
	lockTarget, err := s.lockedResolutionTarget(ctx, old, materialize)
	if err != nil {
		return nil, err
	}
	lockTarget.JavaMajor = fixedJava
	analysis := resolve.NewAnalysisCache()
	// The filtered Previous list keeps target pins from winning, but every
	// locked package still supplies verified descriptor analysis.
	analysis.SeedPrevious(old.Packages, lockTarget, lockTarget)
	catalogue := &upgradeCatalogue{fallback: len(targets) == 0}
	packages, warnings, err := resolve.Packages(resolve.PackagesRequest{
		Context:        ctx,
		Manifest:       resolutionManifest,
		Previous:       upgradePreviousPackages(old.Packages, roots, selected),
		PreviousTarget: lockTarget,
		PinPolicy:      resolve.PinPreserve,
		Target:         lockTarget,
		Candidates:     upgradeCandidateSource(s.source.Candidates, roots, selected, catalogue),
		Materialize:    materialize,
		Strictness:     resolve.StrictnessStrict,
		Dependencies:   resolve.DependenciesRequired,
		Cache:          analysis,
		Logger:         s.logger,
		Trace:          resolveTrace(opts.Trace),
	})
	if err != nil {
		return nil, err
	}
	warnings = append(warnings, catalogue.warnings(roots)...)
	var manifestChanges []install.ManifestChange
	for _, manifestRoot := range roots {
		if !selected[manifestRoot.Reference] {
			continue
		}
		chosen := selectedRootPackage(packages, manifestRoot)
		if chosen == nil {
			return nil, fmt.Errorf("resolution did not select %s", manifestRoot.Reference)
		}
		selector := manifestRoot.Requirement.Selector
		if selector == "" || selector.CanInfer() {
			continue
		}
		// A new artifact can reuse the locked version label, so the pin must
		// also follow the release and file identities.
		if chosen.Version == manifestRoot.Previous.Version && chosen.SamePublishedFile(&manifestRoot.Previous.Artifact) {
			continue
		}
		pin := upgradePinSelector(manifestRoot.Previous, chosen, selector)
		if pin == selector {
			continue
		}
		if err := finalManifest.SetRootSelector(
			manifestRoot.Environment,
			manifestRoot.Ecosystem,
			manifestRoot.Reference,
			pin,
		); err != nil {
			return nil, err
		}
		manifestChanges = append(manifestChanges, install.ManifestChange{
			Reference:        manifestRoot.Reference,
			PreviousSelector: selector,
			Selector:         pin,
		})
	}
	if err := finalManifest.Normalize(); err != nil {
		return nil, err
	}
	bindRootRequirements(finalManifest, packages)
	resolved, err := resolutionLock(finalManifest, old, packages)
	if err != nil {
		return nil, err
	}
	baseManifest, err := d.Fingerprint()
	if err != nil {
		return nil, err
	}
	publishManifest := resolved.ManifestFingerprint != baseManifest
	preview := install.Preview{
		Base:            baseDocuments,
		Manifest:        finalManifest,
		Previous:        old,
		Resolved:        resolved,
		PublishManifest: publishManifest,
		PublishLock:     true,
	}
	result, err := s.install.Sync(ctx, w.Root, preview)
	if err != nil {
		return nil, err
	}
	// An upgrade with the same builds does not publish metadata-only changes.
	if !publishManifest && len(result.Packages) == 0 {
		preview.Resolved = old
		preview.PublishLock = false
		result.PublishedLock = false
	}
	result.ManifestChanges = manifestChanges
	result.Warnings = warnings
	result.Fetch = *fetch
	preview.Facts = result
	return &UpgradePlan{
		Result: result,
		Apply: install.Apply{
			Preview:     preview,
			Acquisition: opts,
		},
	}, nil
}

// ApplyUpgrade applies a planned upgrade through the install transaction. The
// configured runtime can change after planning, so the proposed lock is
// checked again before the transaction commits.
func (s *Service) ApplyUpgrade(
	ctx context.Context,
	root string,
	plan *UpgradePlan,
	opts install.Acquisition,
) (*install.Result, error) {
	root, err := absoluteRoot(root)
	if err != nil {
		return nil, err
	}
	if plan == nil || plan.Apply.Resolved == nil {
		return nil, fmt.Errorf("installation plan is required")
	}
	check, err := s.install.CheckJava(ctx, root, plan.Apply.Resolved)
	if err != nil {
		return nil, err
	}
	if !check.Satisfied() {
		if problems := check.Problems(); len(problems) > 0 {
			return nil, fmt.Errorf(
				"Java runtime does not satisfy the upgrade: %s",
				strings.Join(problems, "; "),
			)
		}
		return nil, fmt.Errorf(
			"Java %d is required; run lucy install --java",
			check.Target().Major,
		)
	}
	apply := plan.Apply
	apply.Acquisition = opts
	return s.install.Sync(ctx, root, apply)
}

func selectedRootPackage(packages []document.Package, choice rootChoice) *document.Package {
	for i := range packages {
		p := &packages[i]
		if p.Environment != choice.Environment || p.Ecosystem != choice.Ecosystem {
			continue
		}
		for _, binding := range p.Requirements() {
			if binding.Reference == choice.Reference {
				return p
			}
		}
	}
	return nil
}

func resolveTrace(trace *install.Trace) resolve.Trace {
	if trace == nil {
		return resolve.Trace{}
	}
	return trace.Resolve
}

func upgradeFloating(v versionpkg.Version) bool {
	switch v {
	case "", versionpkg.Any, versionpkg.Beta, versionpkg.Stable, "latest":
		return true
	}
	return false
}

func (s *Service) upgradePreflight(
	ctx context.Context,
	root string,
	d *document.Manifest,
	old *document.Lock,
) (int, error) {
	if d.Server.Minecraft != old.Server.Minecraft {
		return 0, fmt.Errorf("Minecraft %s differs from locked %s; run lucy migrate", d.Server.Minecraft, old.Server.Minecraft)
	}
	if d.Server.Core.Product != old.Server.Product {
		return 0, fmt.Errorf("server product %s differs from locked %s; run lucy migrate", d.Server.Core.Product, old.Server.Product)
	}
	if !upgradeFloating(d.Server.Core.ProductVersion) && d.Server.Core.ProductVersion != old.Server.CoreVersion {
		return 0, fmt.Errorf("server core %s differs from locked %s; run lucy migrate", d.Server.Core.ProductVersion, old.Server.CoreVersion)
	}
	switch {
	case d.MCDR == nil && old.MCDR != nil:
		return 0, fmt.Errorf("manifest removed MCDR; run lucy install or lucy migrate")
	case d.MCDR != nil && old.MCDR == nil:
		return 0, fmt.Errorf("manifest added MCDR; run lucy install or lucy migrate")
	case d.MCDR != nil && old.MCDR != nil &&
		!upgradeFloating(d.MCDR.Version) && d.MCDR.Version != old.MCDR.Version:
		return 0, fmt.Errorf("MCDR %s differs from locked %s; run lucy install or lucy migrate", d.MCDR.Version, old.MCDR.Version)
	}
	check, err := s.install.CheckJava(ctx, root, old)
	if err != nil {
		return 0, err
	}
	if !check.Satisfied() {
		if problems := check.Problems(); len(problems) > 0 {
			return 0, fmt.Errorf("Java runtime does not satisfy the lock: %s", strings.Join(problems, "; "))
		}
		return 0, fmt.Errorf("Java %d is required; run lucy install --java", check.Target().Major)
	}
	_, configured := check.(javaruntime.Configured)
	if old.Server.Java.Selection.Major() != 0 || configured {
		if runtime, ok := check.Selected(); ok {
			return runtime.Major, nil
		}
	}
	return 0, nil
}
