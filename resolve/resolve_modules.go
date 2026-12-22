package resolve

import (
	"fmt"
	"slices"
	"strings"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/document"
	serverpkg "github.com/mclucy/lucy/server"

	versionpkg "github.com/mclucy/lucy/version"
)

// Only descriptors excluded by the loader can soften a server requirement.
// The spelling alone is insufficient: a disabled candidate must also match.
func clientOnlyVersions(
	packages []document.Package,
	target Target,
) map[ModuleIdentity][]versionpkg.Version {
	if target.Product != serverpkg.ProductFabric && target.Product != serverpkg.ProductQuilt {
		return nil
	}
	var identities map[ModuleIdentity][]versionpkg.Version
	add := func(
		environment serverpkg.Environment,
		module *catalog.DescriptorModule,
	) {
		for name, versions := range module.ClientOnlyVersions {
			key := target.ModuleIdentity(environment, module.Ecosystem, name)
			if key.ID != "" {
				if identities == nil {
					identities = make(map[ModuleIdentity][]versionpkg.Version)
				}
				identities[key] = append(identities[key], versions...)
			}
		}
	}
	for pi := range packages {
		p := &packages[pi]
		if !p.Enabled() {
			continue
		}
		for i := range p.Modules {
			add(p.Environment, &p.Modules[i])
		}
	}
	for i := range target.CoreModules {
		add(serverpkg.EnvironmentServer, &target.CoreModules[i])
	}
	return identities
}

// A provided name may expose a different version from its declaring module.
type moduleProvider struct {
	packageIndex int
	module       *catalog.DescriptorModule
	version      versionpkg.Version
}

// EvaluateModules projects enabled packages onto the target's effective
// modules, binds their dependencies and reports unsatisfied loader checks.
// It preserves package order and never modifies the input. The projection
// shares unchanged descriptor data with the input; treat both as read-only.
func EvaluateModules(
	packages []document.Package,
	target Target,
) ([]document.Package, []ModuleProblem, error) {
	graph, err := newModuleRules(target).evaluate(slices.Clone(packages))
	return graph.packages, graph.problems, err
}

// The target and its runtime modules stay fixed across search branches.
type moduleRules struct {
	target  Target
	runtime map[string]catalog.DescriptorModule
}

func newModuleRules(target Target) moduleRules {
	return moduleRules{target: target, runtime: runtimeModules(target)}
}

// evaluate owns the package slice, but not the descriptors shared with the
// original candidates. Only selected modules need writable dependencies.
func (rules moduleRules) evaluate(packages []document.Package) (projectedGraph, error) {
	index, err := rules.buildModuleIndex(packages)
	if err != nil {
		return projectedGraph{}, err
	}
	scope := moduleScope{moduleRules: rules, index: index, packages: packages}
	for pi := range packages {
		p := &packages[pi]
		if !p.Enabled() {
			continue
		}
		// Only implicit selections have provisional parents during search.
		// Keep an empty graph for them even if all their edges disappear.
		if scope.required == nil && len(p.Dependents()) != 0 {
			scope.required = make([][]int, len(packages))
		}
		modules := make([]catalog.DescriptorModule, 0, len(p.Modules))
		for mi := range p.Modules {
			m := &p.Modules[mi]
			owner := index[rules.target.ModuleIdentity(p.Environment, m.Ecosystem, m.ID)]
			if owner.packageIndex != pi || owner.module != m {
				continue
			}
			modules = append(modules, *m)
			modules[len(modules)-1].Dependencies = slices.Clone(m.Dependencies)
		}
		if len(modules) < len(p.Modules) {
			p.ModuleCoverage = document.ModuleCoverageFiltered
		}
		p.Modules = modules
	}

	scope.clientOnly = clientOnlyVersions(packages, rules.target)
	for pi := range packages {
		p := &packages[pi]
		if !p.Enabled() {
			continue
		}
		scope.environment = p.Environment
		for mi := range p.Modules {
			m := &p.Modules[mi]
			scope.ecosystem = m.Ecosystem
			scope.dialect = m.VersionDialect
			scope.fabricSchema = m.FabricSchemaVersion
			scope.checkModuleDependencies(pi, m)
		}
	}
	// A provisional demand can enable a disabled root during search. Replace
	// it only after checking all modules, and only with actual loader edges.
	if scope.dependents == nil && scope.required == nil {
		return scope.projectedGraph, nil
	}
	for pi := range packages {
		p := &packages[pi]
		var dependents []catalog.Ref
		if scope.dependents != nil {
			dependents = scope.dependents[pi]
		}
		if len(dependents) != 0 || (len(p.Dependents()) != 0 && p.Enabled()) {
			p.Binding = document.BindPackage(p.Requirements(), dependents, document.DependencyRequired)
		}
	}
	return scope.projectedGraph, nil
}

// moduleIdentities lists every identity a module answers: its ID, the
// identities it provides, and its group-qualified ID.
func moduleIdentities(m catalog.DescriptorModule) []string {
	names := make([]string, 0, len(m.Provides)+2)
	names = append(names, m.ID)
	names = append(names, m.Provides...)
	if m.Group != "" {
		names = append(names, m.Group+":"+m.ID)
	}
	return names
}

// ModuleIdentity scopes a descriptor name to the loader's module namespace.
func (t Target) ModuleIdentity(
	environment serverpkg.Environment,
	ecosystem catalog.Ecosystem,
	id string,
) ModuleIdentity {
	return ModuleIdentity{
		Environment: environment,
		Namespace:   t.moduleNamespace(ecosystem),
		ID:          normalizeModuleID(ecosystem, id),
	}
}

// ModuleIdentityKeys returns every scoped identity a module answers.
func (t Target) ModuleIdentityKeys(
	environment serverpkg.Environment,
	ecosystem catalog.Ecosystem,
	m catalog.DescriptorModule,
) []ModuleIdentity {
	names := moduleIdentities(m)
	identities := make([]ModuleIdentity, 0, len(names))
	for _, name := range names {
		identities = append(identities, t.ModuleIdentity(environment, ecosystem, name))
	}
	return identities
}

// ModuleOrder compares two modules that answer one identity. A native module
// outranks a nested one; otherwise the higher version wins. It returns 0 when
// the versions are equal or unparseable.
func ModuleOrder(a, b catalog.DescriptorModule) int {
	switch {
	case a.NestedPath == "" && b.NestedPath != "":
		return 1
	case a.NestedPath != "" && b.NestedPath == "":
		return -1
	}
	aVersion, err := versionpkg.ParseVersion(a.Version, a.VersionDialect)
	if err != nil {
		return 0
	}
	bVersion, err := versionpkg.ParseVersion(b.Version, b.VersionDialect)
	if err != nil {
		return 0
	}
	comparison, canCompare := versionpkg.Compare(aVersion, bVersion)
	if !canCompare {
		return 0
	}
	return comparison
}

// Choose primary declarations before publishing any aliases. A losing
// bundled variant cannot provide a different name, a version, or a group.
func (rules moduleRules) buildModuleIndex(packages []document.Package) (map[ModuleIdentity]moduleProvider, error) {
	target := rules.target
	index := make(map[ModuleIdentity]moduleProvider, len(packages))
	claim := func(owners map[ModuleIdentity]moduleProvider, key ModuleIdentity, candidate moduleProvider, name string) error {
		if previous, ok := owners[key]; ok {
			keep, err := rules.moduleWins(previous, candidate, packages, key.ID)
			if err != nil || keep {
				return err
			}
		}
		owners[key] = candidate
		return nil
	}
	// Resolve variants within each package before comparing versions between
	// packages. Otherwise a third copy can hide the compatible variant during
	// the comparison. Keep declaration order for deterministic errors and ties.
	local := make(map[ModuleIdentity]moduleProvider)
	var order []ModuleIdentity
	for _, nested := range []bool{false, true} {
		for pi := range packages {
			p := &packages[pi]
			if !p.Enabled() {
				continue
			}
			clear(local)
			order = order[:0]
			for mi := range p.Modules {
				m := &p.Modules[mi]
				if (m.NestedPath != "") != nested {
					continue
				}
				key := target.ModuleIdentity(p.Environment, m.Ecosystem, m.ID)
				candidate := moduleProvider{packageIndex: pi, module: m, version: m.Version}
				if !nested {
					if err := claim(index, key, candidate, m.ID); err != nil {
						return nil, err
					}
					continue
				}
				if winner := index[key].module; winner != nil && winner.NestedPath == "" {
					continue
				}
				if _, seen := local[key]; !seen {
					order = append(order, key)
				}
				if err := claim(local, key, candidate, m.ID); err != nil {
					return nil, err
				}
			}
			for _, key := range order {
				if err := claim(index, key, local[key], key.ID); err != nil {
					return nil, err
				}
			}
		}
		// Native aliases outrank bundled modules. Within the nested tier
		// a primary declaration owns its ID ahead of an alias.
		for pi := range packages {
			p := &packages[pi]
			if !p.Enabled() {
				continue
			}
			for mi := range p.Modules {
				m := &p.Modules[mi]
				hasAliases := len(m.Provides) != 0 || m.Group != ""
				if (m.NestedPath != "") != nested || !hasAliases {
					continue
				}
				key := target.ModuleIdentity(p.Environment, m.Ecosystem, m.ID)
				owner := index[key]
				if owner.packageIndex != pi || owner.module != m {
					continue
				}
				for _, name := range moduleIdentities(*m)[1:] {
					alias := target.ModuleIdentity(p.Environment, m.Ecosystem, name)
					if alias == key {
						continue
					}
					if existing := index[alias].module; nested && existing != nil &&
						normalizeModuleID(existing.Ecosystem, existing.ID) == alias.ID {
						continue
					}
					owner.version = m.ProvidedVersion(name)
					if err := claim(index, alias, owner, name); err != nil {
						return nil, err
					}
				}
			}
		}
	}
	return index, nil
}

// claimNativeModules reserves identities for a direct requirement only after
// every identity is free. The caller releases the returned keys on backtrack.
func claimNativeModules(
	owners map[ModuleIdentity]projectKey,
	owner projectKey,
	p document.Package,
	target Target,
) ([]ModuleIdentity, *DuplicateModule) {
	var keys []ModuleIdentity
	var primaries []ModuleIdentity
	for _, module := range p.Modules {
		if module.NestedPath != "" {
			continue
		}
		if len(p.Modules) > 1 {
			primary := target.ModuleIdentity(p.Environment, module.Ecosystem, module.ID)
			if slices.Contains(primaries, primary) {
				continue
			}
			primaries = append(primaries, primary)
		}
		for _, name := range moduleIdentities(module) {
			key := target.ModuleIdentity(p.Environment, module.Ecosystem, name)
			if other, ok := owners[key]; ok {
				return nil, &DuplicateModule{
					ID:  name,
					key: duplicateKey{module: key, other: other},
				}
			}
			keys = append(keys, key)
		}
	}
	for _, key := range keys {
		owners[key] = owner
	}
	return keys, nil
}

func duplicateNativeModule(
	duplicate *DuplicateModule,
	candidate, previous *document.Package,
	manifest *document.Manifest,
) ModuleProblem {
	duplicate.key.other = packageKey(previous)
	duplicate.build = buildKey{release: candidate.ReleaseID, file: candidate.FileID}
	if duplicate.build.release == "" {
		duplicate.build.release = string(candidate.Version)
	}
	var labels [2]string
	bothDeclared := true
	for i, p := range []*document.Package{candidate, previous} {
		var declared map[string]document.Requirement
		if manifest != nil {
			declared = manifest.Server.Packages[p.Ecosystem]
			if p.Environment == serverpkg.EnvironmentMCDR && manifest.MCDR != nil {
				declared = manifest.MCDR.Packages
			}
		}
		for _, binding := range p.Requirements() {
			if binding.State != document.RequirementEnabled {
				continue
			}
			if req, ok := declared[binding.Reference]; manifest != nil && (!ok || req.State != document.RequirementEnabled) {
				continue
			}
			if labels[i] == "" {
				labels[i] = binding.Reference
			}
			duplicate.Roots = append(duplicate.Roots, binding.Reference)
		}
		if labels[i] == "" {
			bothDeclared = false
			labels[i] = p.Filename
			if p.Provider.IsPackageRegistry() && p.ProjectID != "" {
				labels[i] = packageKey(p).ref().String()
			}
		}
	}
	if !bothDeclared {
		duplicate.Roots = nil
	}
	slices.Sort(duplicate.Roots)
	duplicate.Roots = slices.Compact(duplicate.Roots)
	return ModuleProblem{
		Environment: candidate.Environment,
		Ecosystem:   candidate.Ecosystem,
		Provider:    candidate.Provider,
		ProjectID:   candidate.ProjectID,
		Filename:    candidate.Filename,
		Duplicate:   duplicate,
		Message:     fmt.Sprintf("duplicate native module %s in %s and %s", duplicate.ID, labels[0], labels[1]),
	}
}

// moduleWins reports whether the module already indexed keeps the identity.
func (rules moduleRules) moduleWins(
	previous, candidate moduleProvider,
	packages []document.Package,
	name string,
) (bool, error) {
	previousNative := previous.module.NestedPath == ""
	candidateNative := candidate.module.NestedPath == ""
	if previousNative && candidateNative {
		if previous.packageIndex == candidate.packageIndex {
			return true, nil
		}
		return false, duplicateNativeModule(
			name,
			packages[candidate.packageIndex].Filename,
			packages[previous.packageIndex].Filename,
		)
	}
	if previousNative {
		return true, nil
	}
	if candidateNative {
		return false, nil
	}
	if previous.packageIndex == candidate.packageIndex {
		previousServes, previousKnown := rules.servesTarget(previous.module)
		candidateServes, candidateKnown := rules.servesTarget(candidate.module)
		if previousKnown && candidateKnown && previousServes != candidateServes {
			return previousServes, nil
		}
	}
	a, err := versionpkg.ParseVersion(
		previous.version,
		previous.module.VersionDialect,
	)
	if err != nil {
		return false, err
	}
	b, err := versionpkg.ParseVersion(
		candidate.version,
		candidate.module.VersionDialect,
	)
	if err != nil {
		return false, err
	}
	comparison, canCompare := versionpkg.Compare(a, b)
	if !canCompare {
		return false, fmt.Errorf(
			"incomparable nested module versions %s and %s",
			previous.version,
			candidate.version,
		)
	}
	return comparison >= 0, nil
}

// servesTarget reports whether the requirements a module places on the modules
// the server itself provides hold for target. A wrapper that bundles one nested
// jar per Minecraft line publishes every variant under one identity with
// disjoint requirements, and the loader loads the variant the running version
// satisfies. The second result is false when a requirement cannot be
// evaluated, so the caller keeps its version order instead of guessing.
func (rules moduleRules) servesTarget(m *catalog.DescriptorModule) (bool, bool) {
	scope := moduleScope{moduleRules: rules, ecosystem: m.Ecosystem, dialect: m.VersionDialect}
	for di := range m.Dependencies {
		dep := &m.Dependencies[di]
		if dep.Role != catalog.DependencyRequired || !scope.checks(dep) {
			continue
		}
		outcome, err := scope.evaluate(dep, false)
		if err != nil {
			return false, false
		}
		if outcome.present && !outcome.matched {
			return false, true
		}
	}
	return true, true
}

func normalizeModuleID(ecosystem catalog.Ecosystem, id string) string {
	if ecosystem == catalog.EcosystemBukkit || ecosystem == catalog.EcosystemPaper {
		return strings.ToLower(id)
	}
	return id
}
