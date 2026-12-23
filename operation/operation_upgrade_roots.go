package operation

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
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

// rootChoice is one enabled direct manifest root and its locked build.
type rootChoice struct {
	Environment serverpkg.Environment
	Ecosystem   catalog.Ecosystem
	Reference   string
	Requirement document.Requirement
	Provider    catalog.Provider
	Project     string
	Previous    *document.Package
}

// Candidate sources receive the ecosystem, which also distinguishes MCDR
// from server packages. Only a provider or a lock establishes a project ID.
type candidateProjectKey struct {
	provider  catalog.Provider
	ecosystem catalog.Ecosystem
	project   string
}

func rootChoices(d *document.Manifest, old *document.Lock) ([]rootChoice, error) {
	var roots []rootChoice
	collect := func(
		environment serverpkg.Environment,
		ecosystem catalog.Ecosystem,
		packages map[string]document.Requirement,
	) {
		for ref, requirement := range packages {
			if requirement.State == document.RequirementDisabled {
				continue
			}
			roots = append(roots, rootChoice{
				Environment: environment,
				Ecosystem:   ecosystem,
				Reference:   ref,
				Requirement: requirement,
			})
		}
	}
	for ecosystem, packages := range d.Server.Packages {
		collect(serverpkg.EnvironmentServer, ecosystem, packages)
	}
	if d.MCDR != nil {
		collect(serverpkg.EnvironmentMCDR, catalog.EcosystemMCDR, d.MCDR.Packages)
	}
	slices.SortFunc(roots, func(a, b rootChoice) int {
		return cmp.Or(
			strings.Compare(string(a.Environment), string(b.Environment)),
			strings.Compare(string(a.Ecosystem), string(b.Ecosystem)),
			strings.Compare(a.Reference, b.Reference),
		)
	})
	for i := range roots {
		if err := roots[i].bind(old); err != nil {
			return nil, err
		}
	}
	return roots, nil
}

func (r *rootChoice) bind(old *document.Lock) error {
	var err error
	r.Provider, r.Project, err = document.ParseReference(r.Reference)
	if err != nil {
		return err
	}
	r.Previous = selectedRootPackage(old.Packages, *r)
	if r.Previous == nil {
		return fmt.Errorf("lock has no package for manifest root %s; run lucy install first", r.Reference)
	}
	return nil
}

func (r *rootChoice) projectKey() candidateProjectKey {
	return candidateProjectKey{
		provider:  r.Provider,
		ecosystem: r.Ecosystem,
		project:   r.Previous.ProjectID,
	}
}

func (r *rootChoice) validateCandidates(list []upstream.Candidate) error {
	id, err := upstream.CandidateProjectID(r.Provider, list)
	if err != nil {
		return fmt.Errorf("list %s builds: %w", r.Reference, err)
	}
	if id != "" && id != r.Previous.ProjectID {
		return fmt.Errorf("%s: expected project ID %q, got %q", r.Reference, r.Previous.ProjectID, id)
	}
	return nil
}

func upgradeTargets(roots []rootChoice, targets []string) (map[string]bool, error) {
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
			if string(request.Name) != root.Project {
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
	roots []rootChoice,
	selected map[string]bool,
) []document.Package {
	drop := make(map[*document.Package]bool, len(selected))
	for _, root := range roots {
		if selected[root.Reference] {
			drop[root.Previous] = true
		}
	}
	kept := make([]document.Package, 0, len(previous)-len(drop))
	for i := range previous {
		if !drop[&previous[i]] {
			kept = append(kept, previous[i])
		}
	}
	return kept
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
	case catalog.EcosystemUnspecified, catalog.EcosystemMinecraft,
		catalog.EcosystemFabric, catalog.EcosystemQuilt,
		catalog.EcosystemForge, catalog.EcosystemNeoForge,
		catalog.EcosystemBungeeCord, catalog.EcosystemVelocity,
		catalog.EcosystemSponge, catalog.EcosystemMCDR:
	}
	return versionpkg.DialectMaven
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
func (c *upgradeCatalogue) warnings(roots []rootChoice) []error {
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
	roots []rootChoice,
	selected map[string]bool,
	catalogue *upgradeCatalogue,
) resolve.CandidateSource {
	byProject := make(map[candidateProjectKey]*rootChoice, len(roots))
	for i := range roots {
		root := &roots[i]
		key := root.projectKey()
		// An unselected spelling still pins the shared file.
		if byProject[key] == nil || !selected[root.Reference] {
			byProject[key] = root
		}
		if root.Project != key.project {
			key.project = root.Project
			byProject[key] = root
		}
	}
	return func(
		ctx context.Context,
		provider catalog.Provider,
		project, minecraft string,
		ecosystem catalog.Ecosystem,
	) ([]upstream.Candidate, error) {
		key := candidateProjectKey{provider: provider, ecosystem: ecosystem, project: project}
		bound := byProject[key]
		if bound == nil {
			return next(ctx, provider, project, minecraft, ecosystem)
		}
		// The manifest slug can change owners after the lock is written.
		key.project = bound.Previous.ProjectID
		root := byProject[key]
		list, err := next(
			ctx,
			provider,
			key.project,
			minecraft,
			ecosystem,
		)
		if err != nil {
			if !selected[root.Reference] {
				return nil, err
			}
			return catalogue.fallbackListing(ctx, err, root.Previous)
		}
		if err := bound.validateCandidates(list); err != nil {
			return nil, err
		}
		if selected[root.Reference] {
			return newerUpgradeCandidates(list, root.Previous, provider), nil
		}
		return lockedUpgradeCandidates(list, root.Previous), nil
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
	for i := range list {
		if previous.SamePublishedFile(&list[i].Artifact) {
			kept = append(kept, list[i])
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
