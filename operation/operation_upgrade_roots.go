package operation

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/input"
	"github.com/mclucy/lucy/install"
	"github.com/mclucy/lucy/resolve"
	serverpkg "github.com/mclucy/lucy/server"
	"github.com/mclucy/lucy/upstream"
	versionpkg "github.com/mclucy/lucy/version"
)

type upgradeRoot struct {
	Environment serverpkg.Environment
	Ecosystem   catalog.Ecosystem
	Reference   string
	Requirement document.Requirement
	Provider    catalog.Provider
	Project     string
	Previous    *document.Package
}

func upgradeRoots(d *document.Manifest, old *document.Lock) ([]upgradeRoot, error) {
	var roots []upgradeRoot
	for _, ecosystem := range sortedEcosystems(d.Server.Packages) {
		for ref, requirement := range d.Server.Packages[ecosystem] {
			if requirement.State == document.RequirementDisabled {
				continue
			}
			root, err := newUpgradeRoot(serverpkg.EnvironmentServer, ecosystem, ref, requirement, old)
			if err != nil {
				return nil, err
			}
			roots = append(roots, root)
		}
	}
	if d.MCDR != nil {
		for ref, requirement := range d.MCDR.Packages {
			if requirement.State == document.RequirementDisabled {
				continue
			}
			root, err := newUpgradeRoot(serverpkg.EnvironmentMCDR, catalog.EcosystemMCDR, ref, requirement, old)
			if err != nil {
				return nil, err
			}
			roots = append(roots, root)
		}
	}
	sort.Slice(roots, func(i, j int) bool {
		if n := strings.Compare(string(roots[i].Environment), string(roots[j].Environment)); n != 0 {
			return n < 0
		}
		if n := strings.Compare(string(roots[i].Ecosystem), string(roots[j].Ecosystem)); n != 0 {
			return n < 0
		}
		return roots[i].Reference < roots[j].Reference
	})
	return roots, nil
}

func newUpgradeRoot(
	environment serverpkg.Environment,
	ecosystem catalog.Ecosystem,
	ref string,
	requirement document.Requirement,
	old *document.Lock,
) (upgradeRoot, error) {
	provider, project, err := document.ParseReference(ref)
	if err != nil {
		return upgradeRoot{}, err
	}
	previous := previousRootPackage(old, environment, ecosystem, ref, provider, project)
	if previous == nil {
		return upgradeRoot{}, fmt.Errorf("lock has no package for manifest root %s; run lucy install first", ref)
	}
	return upgradeRoot{
		Environment: environment,
		Ecosystem:   ecosystem,
		Reference:   ref,
		Requirement: requirement,
		Provider:    provider,
		Project:     project,
		Previous:    previous,
	}, nil
}

func previousRootPackage(
	old *document.Lock,
	environment serverpkg.Environment,
	ecosystem catalog.Ecosystem,
	ref string,
	provider catalog.Provider,
	project string,
) *document.Package {
	for i := range old.Packages {
		p := &old.Packages[i]
		if p.Environment != environment || p.Ecosystem != ecosystem {
			continue
		}
		for _, binding := range p.Requirements() {
			if binding.Reference == ref {
				return p
			}
		}
	}
	for i := range old.Packages {
		p := &old.Packages[i]
		if p.Environment == environment && p.Ecosystem == ecosystem &&
			p.Provider == provider && p.ProjectID == project {
			return p
		}
	}
	return nil
}

func upgradeTargets(roots []upgradeRoot, targets []string) (map[string]bool, error) {
	if len(targets) == 0 {
		selected := make(map[string]bool, len(roots))
		for _, root := range roots {
			selected[root.Reference] = true
		}
		return selected, nil
	}
	selected := map[string]bool{}
	for _, raw := range targets {
		request, err := input.Parse(raw)
		if err != nil {
			return nil, err
		}
		if request.Version != "" && request.Version != versionpkg.Any {
			return nil, fmt.Errorf("upgrade targets name packages, not versions: %s", raw)
		}
		var matched []string
		for _, root := range roots {
			if request.Provider != catalog.ProviderUnspecified && request.Provider != root.Provider {
				continue
			}
			if !strings.EqualFold(string(request.Name), root.Project) {
				continue
			}
			matched = append(matched, root.Reference)
		}
		switch len(matched) {
		case 0:
			return nil, fmt.Errorf("package %s is not an enabled manifest root", raw)
		case 1:
			selected[matched[0]] = true
		default:
			return nil, fmt.Errorf("package %s is ambiguous: %s", raw, strings.Join(matched, ", "))
		}
	}
	return selected, nil
}

// upgradePreviousPackages drops the packages a target root answers. Resolution
// orders a previous package first, so keeping it would select the locked build
// instead of the newest compatible one. Non-target roots are pinned by selector.
func upgradePreviousPackages(
	previous []document.Package,
	roots []upgradeRoot,
	selected map[string]bool,
) []document.Package {
	drop := make(map[*document.Package]bool, len(roots))
	for _, root := range roots {
		if selected[root.Reference] {
			drop[root.Previous] = true
		}
	}
	kept := make([]document.Package, 0, len(previous))
	for i := range previous {
		if drop[&previous[i]] {
			continue
		}
		kept = append(kept, previous[i])
	}
	return kept
}

func upgradeTarget(old *document.Lock, coreModules []catalog.DescriptorModule) resolve.Target {
	mcdrVersion := ""
	if old.MCDR != nil {
		mcdrVersion = string(old.MCDR.Version)
	}
	return resolve.Target{
		Product:     old.Server.Product,
		Minecraft:   old.Server.Minecraft,
		CoreVersion: old.Server.CoreVersion,
		MCDRVersion: mcdrVersion,
		CoreModules: coreModules,
	}
}

// bindRootRequirements copies the requirement of the declaring section onto
// the resolved binding. One reference can appear in several sections, and each
// binding must keep the values its own section declares.
func bindRootRequirements(d *document.Manifest, packages []document.Package) {
	for i := range packages {
		bindings := packages[i].Requirements()
		for j := range bindings {
			binding := &bindings[j]
			_, requirement, ok := manifestRootRequirement(
				d,
				packages[i].Ecosystem,
				binding.Reference,
			)
			if !ok {
				continue
			}
			binding.Requirement = requirement
		}
		packages[i].Binding = document.BindPackage(
			bindings,
			packages[i].Dependents(),
			packages[i].Demand(),
		)
	}
}

func setRootSelector(
	d *document.Manifest,
	environment serverpkg.Environment,
	ecosystem catalog.Ecosystem,
	ref string,
	selector versionpkg.Version,
) error {
	if environment == serverpkg.EnvironmentMCDR {
		if d.MCDR == nil {
			return fmt.Errorf("manifest has no MCDR runtime")
		}
		requirement, ok := d.MCDR.Packages[ref]
		if !ok {
			return fmt.Errorf("manifest root %s is missing", ref)
		}
		requirement.Selector = selector
		d.MCDR.Packages[ref] = requirement
		return nil
	}
	packages, ok := d.Server.Packages[ecosystem]
	if !ok {
		return fmt.Errorf("manifest ecosystem %s is missing", ecosystem)
	}
	requirement, ok := packages[ref]
	if !ok {
		return fmt.Errorf("manifest root %s is missing", ref)
	}
	requirement.Selector = selector
	packages[ref] = requirement
	return nil
}

func cloneManifest(d *document.Manifest) (*document.Manifest, error) {
	data, err := d.CanonicalBytes()
	if err != nil {
		return nil, err
	}
	return document.DecodeManifest(bytes.NewReader(data))
}

func sortedEcosystems(packages map[catalog.Ecosystem]map[string]document.Requirement) []catalog.Ecosystem {
	ecosystems := make([]catalog.Ecosystem, 0, len(packages))
	for ecosystem := range packages {
		ecosystems = append(ecosystems, ecosystem)
	}
	sort.Slice(ecosystems, func(i, j int) bool {
		return ecosystems[i] < ecosystems[j]
	})
	return ecosystems
}

func upgradeBuildSelector(previous *document.Package) versionpkg.Version {
	if previous.ReleaseID != "" {
		return versionpkg.Version(previous.ReleaseID)
	}
	return previous.Version
}

// upgradePinSelector keeps the identity kind of the exact selector an upgrade
// replaces. A version label can belong to more than one release or file, so a
// repin by label alone would not name the build the plan chose.
func upgradePinSelector(
	previous, chosen *document.Package,
	selector versionpkg.Version,
) versionpkg.Version {
	switch {
	case previous.ReleaseID != "" && string(selector) == previous.ReleaseID:
		if chosen.ReleaseID != "" {
			return versionpkg.Version(chosen.ReleaseID)
		}
	case previous.FileID != "" && string(selector) == previous.FileID:
		if chosen.FileID != "" {
			return versionpkg.Version(chosen.FileID)
		}
	case previous.Filename != "" && string(selector) == previous.Filename:
		if chosen.Filename != "" {
			return versionpkg.Version(chosen.Filename)
		}
	}
	return chosen.Version
}

func upgradeResolveTrace(trace *install.Trace) resolve.Trace {
	if trace == nil {
		return resolve.Trace{}
	}
	return trace.Resolve
}

func upgradeArtifactDialect(ecosystem catalog.Ecosystem) versionpkg.Dialect {
	switch ecosystem {
	case catalog.EcosystemBukkit, catalog.EcosystemPaper:
		return versionpkg.DialectOpaque
	default:
		return versionpkg.DialectMaven
	}
}

// upgradeCatalogue records the roots a bulk upgrade keeps at their locked
// build because their catalogue was unavailable.
type upgradeCatalogue struct {
	fallback bool

	mu   sync.Mutex
	kept map[*document.Package]error
}

func (c *upgradeCatalogue) keep(previous *document.Package, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.kept == nil {
		c.kept = make(map[*document.Package]error)
	}
	c.kept[previous] = err
}

// warnings names every root a catalogue error kept at its locked build.
func (c *upgradeCatalogue) warnings(roots []upgradeRoot) []error {
	c.mu.Lock()
	defer c.mu.Unlock()
	var warnings []error
	for _, root := range roots {
		if err, ok := c.kept[root.Previous]; ok {
			warnings = append(warnings, fmt.Errorf(
				"keep %s at %s: %w",
				root.Reference,
				root.Previous.Version,
				err,
			))
		}
	}
	return warnings
}

// upgradeCandidateSource applies the locked floor even when a dependency asks
// for the same project by its canonical identity instead of the manifest slug.
// An unselected root offers only its locked file, and a bulk upgrade keeps a
// root whose catalogue fails at its locked build.
func upgradeCandidateSource(
	next resolve.CandidateSource,
	roots []upgradeRoot,
	selected map[string]bool,
	catalogue *upgradeCatalogue,
) resolve.CandidateSource {
	type key struct {
		provider  catalog.Provider
		ecosystem catalog.Ecosystem
		project   string
	}
	floors := make(map[key]*document.Package, len(selected))
	pins := make(map[key]*document.Package, len(roots))
	for _, root := range roots {
		identities := []key{
			{root.Provider, root.Ecosystem, root.Project},
			{root.Provider, root.Ecosystem, root.Previous.ProjectID},
		}
		for _, identity := range identities {
			if selected[root.Reference] {
				floors[identity] = root.Previous
			} else {
				pins[identity] = root.Previous
			}
		}
	}
	return func(
		ctx context.Context,
		provider catalog.Provider,
		project, minecraft string,
		ecosystem catalog.Ecosystem,
	) ([]upstream.Candidate, error) {
		list, err := next(ctx, provider, project, minecraft, ecosystem)
		if err != nil {
			return catalogue.fallbackListing(
				ctx,
				err,
				floors[key{provider, ecosystem, project}],
			)
		}
		identity := key{provider, ecosystem, project}
		floor, pin := floors[identity], pins[identity]
		if (floor == nil || pin == nil) && len(list) > 0 {
			canonical := key{provider, ecosystem, list[0].ProjectID}
			if floor == nil {
				floor = floors[canonical]
			}
			if pin == nil {
				pin = pins[canonical]
			}
		}
		switch {
		case floor != nil:
			return newerUpgradeCandidates(list, floor, provider), nil
		case pin != nil:
			return lockedUpgradeCandidates(list, pin), nil
		default:
			return list, nil
		}
	}
}

// fallbackListing keeps a failure of the given root at its locked build during
// a bulk upgrade. A targeted upgrade and a cancellation stay fatal.
func (c *upgradeCatalogue) fallbackListing(
	ctx context.Context,
	err error,
	previous *document.Package,
) ([]upstream.Candidate, error) {
	if c == nil || !c.fallback || previous == nil || ctx.Err() != nil ||
		errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return nil, err
	}
	locked, ok := resolve.LockedCandidate(previous)
	if !ok {
		return nil, err
	}
	c.keep(previous, err)
	locked.Knowledge |= upstream.KnowledgeCompatibilityUnknown
	return []upstream.Candidate{locked}, nil
}

// lockedUpgradeCandidates holds an unselected root on the artifact its lock
// selected. A release can publish several files, and another file of the same
// release would replace a build the user did not target.
func lockedUpgradeCandidates(
	list []upstream.Candidate,
	previous *document.Package,
) []upstream.Candidate {
	kept := make([]upstream.Candidate, 0, 1)
	for _, candidate := range list {
		if lockedUpgradeFile(candidate, previous) {
			kept = append(kept, candidate)
		}
	}
	if len(kept) > 0 {
		return kept
	}
	locked, ok := resolve.LockedCandidate(previous)
	if !ok {
		return list
	}
	locked.Knowledge |= upstream.KnowledgeCompatibilityUnknown
	return []upstream.Candidate{locked}
}

func lockedUpgradeFile(candidate upstream.Candidate, previous *document.Package) bool {
	if previous.FileID != "" {
		return candidate.FileID == previous.FileID
	}
	return candidate.ReleaseID == previous.ReleaseID &&
		candidate.Version == previous.Version &&
		candidate.Filename == previous.Filename
}

func newerUpgradeCandidates(
	list []upstream.Candidate,
	floor *document.Package,
	provider catalog.Provider,
) []upstream.Candidate {
	dialect := upgradeArtifactDialect(floor.Ecosystem)
	lockedVersion := orderedUpgradeVersion(floor.Version, dialect)
	var lockedDate time.Time
	for _, candidate := range list {
		if candidate.ReleaseID == floor.ReleaseID && candidate.Version == floor.Version &&
			candidate.PublishedAt.After(lockedDate) {
			lockedDate = candidate.PublishedAt
		}
	}
	var choices []upstream.Candidate
	for _, candidate := range list {
		order, comparable := versionpkg.Compare(
			orderedUpgradeVersion(candidate.Version, dialect),
			lockedVersion,
		)
		switch {
		case comparable && order > 0:
			choices = append(choices, candidate)
		case !lockedDate.IsZero() && candidate.PublishedAt.After(lockedDate) &&
			(!comparable || (order == 0 && !sameUpgradeRelease(candidate, floor))):
			// Releases can repeat a version label; publication date separates
			// them. A strictly lower comparable version never qualifies.
			choices = append(choices, candidate)
		}
	}
	// Spiget lists only its current release, so it omits the locked one. A
	// non-comparable label leaves the date check without a reference, and the
	// sole different release is then the only candidate. A provider that
	// lists a history can leave an older release as the only one, so this
	// rule stays with the current-only source.
	if provider == catalog.ProviderSpiget && lockedVersion == nil && lockedDate.IsZero() &&
		len(list) == 1 && !sameUpgradeRelease(list[0], floor) {
		choices = append(choices, list[0])
	}
	// A catalogue may no longer list the locked release or file variant.
	if locked, ok := resolve.LockedCandidate(floor); ok {
		choices = append(choices, locked)
	}
	return choices
}

func sameUpgradeRelease(candidate upstream.Candidate, floor *document.Package) bool {
	return candidate.ReleaseID == floor.ReleaseID &&
		candidate.Version == floor.Version
}

func orderedUpgradeVersion(label versionpkg.Version, dialect versionpkg.Dialect) versionpkg.ResolvableVersion {
	if dialect == versionpkg.DialectOpaque {
		parsed, _ := versionpkg.ParseVersion(label, versionpkg.DialectFabric)
		// Pragmatic support for numeric plugin versions, without treating
		// arbitrary labels as lexically ordered.
		if _, ok := parsed.(*versionpkg.SemverVersion); ok {
			return parsed
		}
		return nil
	}
	parsed, _ := versionpkg.ParseVersion(label, dialect)
	return parsed
}
