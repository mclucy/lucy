package operation

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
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
	id        string
}

// eachManifestRoot visits every declared root, server packages first.
func eachManifestRoot(
	d *document.Manifest,
	fn func(serverpkg.Environment, catalog.Ecosystem, string, document.Requirement) error,
) error {
	for _, ecosystem := range slices.Sorted(maps.Keys(d.Server.Packages)) {
		packages := d.Server.Packages[ecosystem]
		for _, ref := range slices.Sorted(maps.Keys(packages)) {
			if err := fn(serverpkg.EnvironmentServer, ecosystem, ref, packages[ref]); err != nil {
				return err
			}
		}
	}
	if d.MCDR == nil {
		return nil
	}
	for _, ref := range slices.Sorted(maps.Keys(d.MCDR.Packages)) {
		if err := fn(serverpkg.EnvironmentMCDR, catalog.EcosystemMCDR, ref, d.MCDR.Packages[ref]); err != nil {
			return err
		}
	}
	return nil
}

func rootChoices(d *document.Manifest, old *document.Lock) ([]rootChoice, error) {
	var roots []rootChoice
	err := eachManifestRoot(d, func(
		environment serverpkg.Environment,
		ecosystem catalog.Ecosystem,
		ref string,
		requirement document.Requirement,
	) error {
		if requirement.State == document.RequirementDisabled {
			return nil
		}
		root, err := newRootChoice(environment, ecosystem, ref, requirement, old, true)
		if err != nil {
			return err
		}
		roots = append(roots, root)
		return nil
	})
	if err != nil {
		return nil, err
	}
	slices.SortFunc(roots, func(a, b rootChoice) int {
		return cmp.Or(
			strings.Compare(string(a.Environment), string(b.Environment)),
			strings.Compare(string(a.Ecosystem), string(b.Ecosystem)),
			strings.Compare(a.Reference, b.Reference),
		)
	})
	return roots, nil
}

func newRootChoice(
	environment serverpkg.Environment,
	ecosystem catalog.Ecosystem,
	ref string,
	requirement document.Requirement,
	old *document.Lock,
	allowProjectID bool,
) (rootChoice, error) {
	provider, project, err := document.ParseReference(ref)
	if err != nil {
		return rootChoice{}, err
	}
	// A literal binding identifies a file. A project ID alone does so only
	// when the lock has one file for that project in this scope.
	var previous, byID *document.Package
	var multipleFiles bool
	for i := range old.Packages {
		p := &old.Packages[i]
		if p.Environment != environment || p.Ecosystem != ecosystem {
			continue
		}
		if p.Provider == provider && p.ProjectID == project {
			multipleFiles = byID != nil
			byID = p
		}
		for _, binding := range p.Requirements() {
			if binding.Reference != ref {
				continue
			}
			if p.Provider != provider || p.ProjectID == "" {
				return rootChoice{}, fmt.Errorf("invalid locked project %s:%q for %s", p.Provider, p.ProjectID, ref)
			}
			if previous != nil && !previous.SamePublishedFile(&p.Artifact) {
				return rootChoice{}, fmt.Errorf("lock binds %s to multiple files in %s", ref, ecosystem)
			}
			previous = p
			break
		}
	}
	if previous != nil && byID != nil && !previous.SameProject(byID) {
		return rootChoice{}, fmt.Errorf("locked reference %q conflicts with project ID %q", ref, project)
	}
	if previous == nil && allowProjectID {
		if multipleFiles {
			return rootChoice{}, fmt.Errorf("lock has multiple files for %s in %s", ref, ecosystem)
		}
		previous = byID
	}
	if previous == nil {
		return rootChoice{}, fmt.Errorf("lock has no package for manifest root %s; run lucy install first", ref)
	}
	return rootChoice{
		Environment: environment,
		Ecosystem:   ecosystem,
		Reference:   ref,
		Requirement: requirement,
		Provider:    provider,
		Project:     project,
		Previous:    previous,
	}, nil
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
	drop := make(map[*document.Package]bool, len(roots))
	for _, root := range roots {
		if selected[root.Reference] {
			drop[root.Previous] = true
		}
	}
	kept := make([]document.Package, 0, len(previous))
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
	byID := make(map[candidateProjectKey]*rootChoice, len(roots))
	byName := make(map[candidateProjectKey]*rootChoice, len(roots))
	for i := range roots {
		root := &roots[i]
		key := candidateProjectKey{provider: root.Provider, ecosystem: root.Ecosystem, id: root.Previous.ProjectID}
		prior, exists := byID[key]
		switch {
		case !exists:
			byID[key] = root
		case prior == nil || prior.Previous != root.Previous && !prior.Previous.SamePublishedFile(&root.Previous.Artifact):
			// Several files may share a project. Only an explicit binding
			// can identify which locked file this request needs.
			byID[key] = nil
		case !selected[root.Reference]:
			// A second spelling of a targeted project may still pin the file.
			byID[key] = root
		}
		key.id = root.Project
		byName[key] = root
	}
	return func(
		ctx context.Context,
		provider catalog.Provider,
		project, minecraft string,
		ecosystem catalog.Ecosystem,
	) ([]upstream.Candidate, error) {
		list, err := next(ctx, provider, project, minecraft, ecosystem)
		key := candidateProjectKey{provider: provider, ecosystem: ecosystem, id: project}
		bound := byName[key]
		if err == nil {
			id, validationErr := upstream.CandidateProjectID(provider, list)
			if validationErr != nil {
				return nil, validationErr
			}
			if id != "" {
				if bound != nil && id != bound.Previous.ProjectID {
					return nil, fmt.Errorf("%s: expected project ID %q, got %q", bound.Reference, bound.Previous.ProjectID, id)
				}
				key.id = id
			}
		}
		// Only empty or failed listings need the lock's spelling to recover
		// the identity. Never use a spelling as a second project's floor.
		if bound != nil {
			key.id = bound.Previous.ProjectID
		}
		root, known := byID[key]
		if root == nil {
			root = bound
		}
		if err != nil {
			if root == nil || !selected[root.Reference] {
				return nil, err
			}
			return catalogue.fallbackListing(ctx, err, root.Previous)
		}
		if root == nil {
			if known {
				return nil, fmt.Errorf("multiple locked files for %s:%s in %s", provider, key.id, ecosystem)
			}
			return list, nil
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
