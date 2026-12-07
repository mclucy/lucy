package operation

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/mclucy/lucy/artifactstore"
	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/filetrack"
	"github.com/mclucy/lucy/install"
	"github.com/mclucy/lucy/internal/workspacewrite"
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
	absolute, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	root = absolute
	d, err := document.ManifestFile(root).Read()
	if err != nil {
		return nil, err
	}
	old, err := document.LockFile(root).Read()
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("lucy-lock.yaml is required; run lucy install first")
		}
		return nil, err
	}
	baseManifest, err := d.Fingerprint()
	if err != nil {
		return nil, err
	}
	if old.ManifestFingerprint != baseManifest {
		return nil, fmt.Errorf("manifest changed since the lock; run lucy install first")
	}
	fixedJava, err := s.upgradePreflight(ctx, root, d, old)
	if err != nil {
		return nil, err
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
		"upgrade",
	); err != nil {
		return nil, err
	}
	roots, err := upgradeRoots(d, old)
	if err != nil {
		return nil, err
	}
	selected, err := upgradeTargets(roots, targets)
	if err != nil {
		return nil, err
	}
	resolutionManifest, err := cloneManifest(d)
	if err != nil {
		return nil, err
	}
	finalManifest, err := cloneManifest(d)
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
		if err := setRootSelector(
			resolutionManifest,
			manifestRoot.Environment,
			manifestRoot.Ecosystem,
			manifestRoot.Reference,
			selector,
		); err != nil {
			return nil, err
		}
	}
	if err := resolutionManifest.Normalize(); err != nil {
		return nil, err
	}
	materialize, fetch := s.install.Materializer(opts)
	coreModules, err := routing.CoreModules(
		ctx,
		old.Server.Product,
		old.Server.Artifact,
		materialize,
	)
	if err != nil {
		return nil, fmt.Errorf("read server core modules: %w", err)
	}
	lockTarget := upgradeTarget(old, coreModules)
	lockTarget.JavaMajor = fixedJava
	analysis := resolve.NewAnalysisCache()
	// The filtered Previous list keeps target pins from winning, but every
	// locked package still supplies verified descriptor analysis.
	analysis.SeedPrevious(old.Packages, lockTarget, lockTarget)
	var trace resolve.Trace
	if opts.Trace != nil {
		trace = opts.Trace.Resolve
	}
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
		Trace:          trace,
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
		if chosen.Version == manifestRoot.Previous.Version &&
			chosen.ReleaseID == manifestRoot.Previous.ReleaseID &&
			chosen.FileID == manifestRoot.Previous.FileID {
			continue
		}
		pin := upgradePinSelector(manifestRoot.Previous, chosen, selector)
		if err := setRootSelector(
			finalManifest,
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
	finalFingerprint, err := finalManifest.Fingerprint()
	if err != nil {
		return nil, err
	}
	resolved := &document.Lock{
		SchemaVersion:       document.LockSchemaVersion,
		ManifestFingerprint: finalFingerprint,
		Server:              old.Server,
		MCDR:                old.MCDR,
		Packages:            packages,
		Files:               slices.Clone(finalManifest.Files),
	}
	publishManifest := finalFingerprint != baseManifest
	preview := install.Preview{
		Base:            baseDocuments,
		Manifest:        finalManifest,
		Previous:        old,
		Resolved:        resolved,
		PublishManifest: publishManifest,
		PublishLock:     true,
	}
	result, err := s.install.Sync(ctx, root, preview)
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
	result.Warnings = warningStrings(warnings)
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

func selectedRootPackage(packages []document.Package, root upgradeRoot) *document.Package {
	for i := range packages {
		p := &packages[i]
		if p.Environment != root.Environment || p.Ecosystem != root.Ecosystem {
			continue
		}
		for _, binding := range p.Requirements() {
			if binding.Reference == root.Reference {
				return p
			}
		}
	}
	return nil
}

// verifyRecoveredBase fails when journal recovery left different documents
// than the early manifest and lock the caller selected its roots from.
func verifyRecoveredBase(
	baseDocuments install.WorkspaceDocuments,
	manifestFingerprint string,
	manifestName string,
	lockFingerprint string,
	action string,
) error {
	recoveredManifest, recoveredLock, err := baseDocuments.Decode()
	if err != nil {
		return err
	}
	recoveredManifestFingerprint, recoveredLockFingerprint := "", ""
	if recoveredManifest != nil {
		if recoveredManifestFingerprint, err = recoveredManifest.Fingerprint(); err != nil {
			return err
		}
		if recoveredManifest.Name != manifestName {
			return fmt.Errorf("manifest name changed during %s planning; retry", action)
		}
	}
	if recoveredLock != nil {
		if recoveredLockFingerprint, err = recoveredLock.Fingerprint(); err != nil {
			return err
		}
	}
	if recoveredManifestFingerprint != manifestFingerprint {
		return fmt.Errorf("manifest changed during %s planning; retry", action)
	}
	if recoveredLockFingerprint != lockFingerprint {
		return fmt.Errorf("lock changed during %s planning; retry", action)
	}
	return nil
}

func upgradeFloating(v versionpkg.Version) bool {
	switch v {
	case "", versionpkg.Any, versionpkg.Beta, versionpkg.Stable, "latest":
		return true
	default:
		return false
	}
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
