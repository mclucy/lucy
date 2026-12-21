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
	identities := map[ModuleIdentity][]versionpkg.Version{}
	add := func(
		environment serverpkg.Environment,
		module *catalog.DescriptorModule,
	) {
		for name, versions := range module.ClientOnlyVersions {
			key := target.ModuleIdentity(environment, module.Ecosystem, name)
			if key.ID != "" {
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
	return evaluateModules(packages, target, nil)
}

func evaluateModules(
	packages []document.Package,
	target Target,
	required [][]int,
) ([]document.Package, []ModuleProblem, error) {
	runtime := runtimeModules(target)
	index, err := buildModuleIndex(packages, target, runtime)
	if err != nil {
		return nil, nil, err
	}
	projected := slices.Clone(packages)
	for pi := range packages {
		p := &projected[pi]
		if !p.Enabled() {
			continue
		}
		modules := make([]catalog.DescriptorModule, 0, len(p.Modules))
		for mi := range p.Modules {
			m := &p.Modules[mi]
			owner := index[target.ModuleIdentity(p.Environment, m.Ecosystem, m.ID)]
			if owner.packageIndex != pi || owner.module != m {
				continue
			}
			selected := *m
			selected.Dependencies = slices.Clone(m.Dependencies)
			modules = append(modules, selected)
		}
		if len(modules) < len(p.Modules) {
			p.ModuleCoverage = document.ModuleCoverageFiltered
		}
		p.Modules = modules
	}

	scope := moduleScope{
		target:     target,
		runtime:    runtime,
		index:      index,
		clientOnly: clientOnlyVersions(projected, target),
		packages:   projected,
		dependents: make([][]catalog.Ref, len(projected)),
		required:   required,
	}
	var problems []ModuleProblem
	for pi := range projected {
		p := &projected[pi]
		if !p.Enabled() {
			continue
		}
		scope.environment = p.Environment
		for mi := range p.Modules {
			m := &p.Modules[mi]
			scope.ecosystem = m.Ecosystem
			scope.dialect = m.VersionDialect
			scope.fabricSchema = m.FabricSchemaVersion
			problems = append(problems, scope.checkModuleDependencies(pi, m)...)
		}
	}
	// A provisional demand can enable a disabled root during search. Replace
	// it only after checking all modules, and only with actual loader edges.
	for pi, dependents := range scope.dependents {
		p := &projected[pi]
		if p.Enabled() && (len(dependents) != 0 || len(p.Dependents()) != 0) {
			p.Binding = document.BindPackage(p.Requirements(), dependents, document.DependencyRequired)
		}
	}
	return projected, problems, nil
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
	aNative := a.NestedPath == ""
	bNative := b.NestedPath == ""
	if aNative != bNative {
		if aNative {
			return 1
		}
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
func buildModuleIndex(
	packages []document.Package,
	target Target,
	runtime map[string]catalog.DescriptorModule,
) (map[ModuleIdentity]moduleProvider, error) {
	index := make(map[ModuleIdentity]moduleProvider, len(packages))
	claim := func(owners map[ModuleIdentity]moduleProvider, key ModuleIdentity, candidate moduleProvider) error {
		if previous, ok := owners[key]; ok {
			keep, err := moduleWins(
				previous,
				candidate,
				packages[previous.packageIndex].Filename,
				packages[candidate.packageIndex].Filename,
				key.ID,
				target,
				runtime,
			)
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
					if err := claim(index, key, candidate); err != nil {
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
				if err := claim(local, key, candidate); err != nil {
					return nil, err
				}
			}
			for _, key := range order {
				if err := claim(index, key, local[key]); err != nil {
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
					if err := claim(index, alias, owner); err != nil {
						return nil, err
					}
				}
			}
		}
	}
	return index, nil
}

type nativeOwner struct {
	project projectKey
	file    string
}

// claimNativeModules reserves identities for a direct requirement only after
// every identity is free. The caller releases the returned keys on backtrack.
func claimNativeModules(
	owners map[ModuleIdentity]nativeOwner,
	owner projectKey,
	p document.Package,
	target Target,
) ([]ModuleIdentity, projectKey, error) {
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
				return nil, other.project, duplicateNativeModule(name, p.Filename, other.file)
			}
			keys = append(keys, key)
		}
	}
	for _, key := range keys {
		owners[key] = nativeOwner{owner, p.Filename}
	}
	return keys, projectKey{}, nil
}

func duplicateNativeModule(name, candidate, previous string) error {
	return fmt.Errorf("duplicate native module %s in %s and %s", name, candidate, previous)
}

// moduleWins reports whether the module already indexed keeps the identity.
func moduleWins(
	previous moduleProvider,
	candidate moduleProvider,
	previousFile string,
	candidateFile string,
	name string,
	target Target,
	runtime map[string]catalog.DescriptorModule,
) (bool, error) {
	previousNative := previous.module.NestedPath == ""
	candidateNative := candidate.module.NestedPath == ""
	if previousNative && candidateNative {
		if previous.packageIndex == candidate.packageIndex {
			return true, nil
		}
		return false, duplicateNativeModule(name, candidateFile, previousFile)
	}
	if previousNative {
		return true, nil
	}
	if candidateNative {
		return false, nil
	}
	if previous.packageIndex == candidate.packageIndex {
		previousServes, previousKnown := servesTarget(*previous.module, target, runtime)
		candidateServes, candidateKnown := servesTarget(*candidate.module, target, runtime)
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
func servesTarget(
	m catalog.DescriptorModule,
	target Target,
	runtime map[string]catalog.DescriptorModule,
) (bool, bool) {
	scope := moduleScope{
		target:    target,
		ecosystem: m.Ecosystem,
		dialect:   m.VersionDialect,
		runtime:   runtime,
	}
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
