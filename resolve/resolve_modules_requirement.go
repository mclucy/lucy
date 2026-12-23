package resolve

import (
	"fmt"
	"slices"
	"strings"

	"github.com/mclucy/lucy/catalog"
	serverpkg "github.com/mclucy/lucy/server"

	versionpkg "github.com/mclucy/lucy/version"
)

// moduleScope evaluates the dependency tree of one module against the modules
// a graph selects. Identities are scoped by the environment of the declaring
// package and by the target's module namespace for the module's ecosystem.
type moduleScope struct {
	moduleRules
	environment  serverpkg.Environment
	ecosystem    catalog.Ecosystem
	dialect      versionpkg.Dialect
	fabricSchema int
	// The package graph is absent when comparing variants against the runtime.
	index      map[ModuleIdentity]moduleProvider
	clientOnly map[ModuleIdentity][]versionpkg.Version
	projectedGraph
	dependents [][]catalog.Ref
}

// requirementOutcome is the state of the selected graph that one dependency
// node observes.
type requirementOutcome struct {
	// present reports that a module answers an identity the node names.
	present bool
	// matched reports that the node holds.
	matched bool
	// waived reports a node that holds without a module to bind: an unless
	// condition holds, an any-of group has an absent optional alternative, or
	// a matching candidate was disabled for this environment.
	waived    bool
	value     string
	owner     moduleProvider
	matchedID string
	role      catalog.DependencyRole
	bundled   []string
	missing   []string
}

func (s *moduleScope) key(id string) ModuleIdentity {
	return s.target.ModuleIdentity(s.environment, s.ecosystem, id)
}

// lookup returns the selected version of an identity and the package module
// that answers it. A runtime module answers before any package and has no
// owner.
func (s *moduleScope) lookup(id string) (string, moduleProvider, bool) {
	if module, ok := s.runtime[normalizeModuleID(s.ecosystem, id)]; ok {
		return string(module.Version), moduleProvider{}, true
	}
	provider, ok := s.index[s.key(id)]
	return string(provider.version), provider, ok
}

// evaluate decides one dependency node. A node holds when its own identity or
// one of its AnyOf alternatives holds, and every AllOf node holds too. A
// holding Unless condition waives the node; a waived break does not apply.
// grouped marks a node that is an alternative of an any-of group.
func (s *moduleScope) evaluate(
	dep *catalog.DescriptorDependency,
	grouped bool,
) (requirementOutcome, error) {
	exempt, err := s.exempted(dep)
	if err != nil {
		return requirementOutcome{}, err
	}
	if exempt {
		holds := dep.Role != catalog.DependencyIncompatible
		return requirementOutcome{matched: holds, waived: holds}, nil
	}
	outcome, err := s.leaf(dep, grouped || len(dep.AnyOf) > 0)
	if err != nil {
		return outcome, err
	}
	for i := 0; !outcome.matched && i < len(dep.AnyOf); i++ {
		alternative, err := s.evaluate(&dep.AnyOf[i], true)
		if err != nil {
			return outcome, err
		}
		if alternative.matched {
			outcome = alternative
			break
		}
		outcome.missing = append(outcome.missing, alternative.missing...)
		outcome.bundled = append(outcome.bundled, alternative.bundled...)
		if !outcome.present && alternative.present {
			outcome.present = true
			outcome.value = alternative.value
			outcome.owner = alternative.owner
		}
	}
	if !outcome.matched || outcome.waived {
		return outcome, nil
	}
	for i := range dep.AllOf {
		condition, err := s.evaluate(&dep.AllOf[i], false)
		if err != nil {
			return outcome, err
		}
		if !condition.matched {
			return condition, nil
		}
	}
	return outcome, nil
}

// leaf decides the identity a node names, without its alternatives.
func (s *moduleScope) leaf(
	dep *catalog.DescriptorDependency,
	grouped bool,
) (requirementOutcome, error) {
	value, owner, present := s.lookup(dep.ID)
	outcome := requirementOutcome{present: present, value: value, owner: owner, role: dep.Role}
	var err error
	switch {
	case value != "":
		outcome.matched, err = matchModuleConstraint(dep, value, s.target, s.dialect)
	case dep.Constraint != "":
		// A loader support matrix can answer a module no package selects.
		outcome.matched, err = matchesLoaderCompatibility(
			dep.Constraint,
			dep.ID,
			s.target,
			s.dialect,
		)
	}
	if err != nil {
		return outcome, err
	}
	if outcome.matched {
		outcome.matchedID = dep.ID
		return outcome, nil
	}
	if dep.Role != catalog.DependencyRequired && dep.Role != catalog.DependencyOptional {
		return outcome, nil
	}
	if !present && grouped && dep.Role == catalog.DependencyOptional {
		return requirementOutcome{matched: true, waived: true}, nil
	}
	// Fabric softens positive dependencies on disabled mods only for legacy
	// schemas. Quilt ignores valid options excluded by the environment.
	fabric := s.target.Product == serverpkg.ProductFabric && !present && s.fabricSchema < 2
	if s.clientOnly != nil && (fabric || s.target.Product == serverpkg.ProductQuilt) {
		for _, disabled := range s.clientOnly[s.key(dep.ID)] {
			matched, err := matchModuleConstraint(dep, string(disabled), s.target, s.dialect)
			if err != nil {
				return outcome, err
			}
			if matched {
				return requirementOutcome{matched: true, waived: true}, nil
			}
		}
	}
	if s.index != nil && dep.Role == catalog.DependencyRequired {
		if !present {
			outcome.missing = []string{dep.ID}
		} else if owner.module != nil && owner.module.NestedPath != "" {
			outcome.bundled = []string{dep.ID}
		}
	}
	return outcome, nil
}

// exempted reports whether an Unless condition of dep holds. A condition
// holds only when a selected module answers it.
func (s *moduleScope) exempted(dep *catalog.DescriptorDependency) (bool, error) {
	for i := range dep.Unless {
		condition, err := s.evaluate(&dep.Unless[i], false)
		if err != nil {
			return false, err
		}
		if condition.present && condition.matched {
			return true, nil
		}
	}
	return false, nil
}

// matchModuleConstraint applies one dependency constraint to a selected
// version, including the loader support matrices that substitute versions for
// modules the loader knows about.
func matchModuleConstraint(
	dep *catalog.DescriptorDependency,
	value string,
	target Target,
	dialect versionpkg.Dialect,
) (bool, error) {
	if fmlLoader(target) && value == "0.0NONE" {
		// FMLLoader treats the 0.0NONE sentinel as satisfying every range.
		return true, nil
	}
	if dep.Constraint == "" {
		return true, nil
	}
	matched, err := versionpkg.Match(dep.Constraint, versionpkg.Version(value), dialect)
	if err != nil || matched {
		return matched, err
	}
	return matchesLoaderCompatibility(dep.Constraint, dep.ID, target, dialect)
}

func (s *moduleScope) checks(dep *catalog.DescriptorDependency) bool {
	return dep.Role != catalog.DependencyPython &&
		(dep.ID != "java" || s.target.JavaMajor != 0)
}

func (s *moduleScope) fixedByRuntime(dep *catalog.DescriptorDependency) bool {
	if s.runtime[normalizeModuleID(s.ecosystem, dep.ID)].Version == "" {
		return false
	}
	for _, group := range [][]catalog.DescriptorDependency{dep.AnyOf, dep.AllOf, dep.Unless} {
		for i := range group {
			if !s.fixedByRuntime(&group[i]) {
				return false
			}
		}
	}
	return true
}

// checkModuleDependencies reports the problems of one module's dependencies
// and binds each holding dependency to the package module that answers it.
func (s *moduleScope) checkModuleDependencies(pi int, m *catalog.DescriptorModule) {
	p := &s.packages[pi]
	for di := range m.Dependencies {
		dep := &m.Dependencies[di]
		// A lock may supply descriptor analysis, never an answer from a prior graph.
		dep.Provider, dep.ProjectID, dep.ModuleID = catalog.ProviderUnspecified, "", ""
		if !s.checks(dep) {
			continue
		}
		outcome, err := s.evaluate(dep, false)
		if err != nil {
			entry := moduleProblem(
				p,
				m.ID,
				*dep,
				outcome.value,
				false,
				fmt.Sprintf("module %s requires %s: %v", m.ID, dep.ID, err),
			)
			entry.dependencyIndex = di
			entry.cause = err
			s.problems = append(s.problems, entry)
			continue
		}
		if problem := dependencyProblem(m.ID, dep, outcome); problem != nil {
			entry := moduleProblem(
				p,
				m.ID,
				*dep,
				outcome.value,
				outcome.owner.module == nil && outcome.present && len(outcome.missing) == 0,
				problem.Error(),
			)
			entry.cause = problem
			entry.dependencyIndex = di
			entry.Missing = outcome.missing
			entry.bundled = outcome.bundled
			// Only native modules are guaranteed to survive later additions.
			if m.NestedPath == "" {
				simple := len(dep.AnyOf)+len(dep.AllOf)+len(dep.Unless) == 0
				owner := outcome.owner
				// Quilt can waive a positive mismatch if a matching client-only
				// option appears later. A break is never waived this way.
				fixed := s.target.Product != serverpkg.ProductQuilt || dep.Role == catalog.DependencyIncompatible
				entry.fixedRuntime = fixed && s.fixedByRuntime(dep)
				nativeSupplier := owner.module != nil && owner.module.NestedPath == ""
				if simple && fixed && nativeSupplier {
					supplier := &s.packages[owner.packageIndex]
					entry.fixedProvider = &projectKey{
						environment: supplier.Environment,
						ecosystem:   supplier.Ecosystem,
						provider:    supplier.Provider,
						project:     supplier.ProjectID,
					}
				}
			}
			s.problems = append(s.problems, entry)
		}
		if !outcome.matched || outcome.waived {
			continue
		}
		owner := outcome.owner
		if owner.module == nil {
			dep.ModuleID = outcome.matchedID
			continue
		}
		supplier := &s.packages[owner.packageIndex]
		dep.Provider = supplier.Provider
		dep.ProjectID = supplier.ProjectID
		dep.ModuleID = owner.module.ID
		if outcome.role != catalog.DependencyRequired || owner.packageIndex == pi || p.ProjectID == "" {
			continue
		}
		if s.required != nil {
			s.required[pi] = append(s.required[pi], owner.packageIndex)
		}
		if s.dependents == nil {
			s.dependents = make([][]catalog.Ref, len(s.packages))
		}
		ref := catalog.Ref{Provider: p.Provider, Name: catalog.Name(p.ProjectID)}
		dependents := s.dependents[owner.packageIndex]
		if !slices.Contains(dependents, ref) {
			s.dependents[owner.packageIndex] = append(dependents, ref)
		}
	}
}

// dependencyProblem describes the problem an evaluated dependency causes, or
// returns nil when it causes none. An optional dependency outside an any-of
// group is checked only when a module answers it.
func dependencyProblem(
	requiredBy string,
	dep *catalog.DescriptorDependency,
	outcome requirementOutcome,
) error {
	switch {
	case dep.Role == catalog.DependencyIncompatible:
		if outcome.matched {
			breaks := dep.ID
			if outcome.matchedID != "" {
				breaks = outcome.matchedID
			}
			return fmt.Errorf("module %s breaks %s %s", requiredBy, breaks, outcome.value)
		}
	case dep.Role == catalog.DependencyRequired ||
		(dep.Role == catalog.DependencyOptional && len(dep.AnyOf) > 0):
		if outcome.matched {
			return nil
		}
		requirement := dependencyRequirementText(dep)
		if outcome.value == "" {
			return fmt.Errorf(
				"module %s requires %s, but no package provides it",
				requiredBy,
				requirement,
			)
		}
		return fmt.Errorf(
			"module %s requires %s (selected %s)",
			requiredBy,
			requirement,
			outcome.value,
		)
	case dep.Role == catalog.DependencyOptional:
		if outcome.present && !outcome.matched {
			return fmt.Errorf(
				"module %s optionally requires %s (selected %s)",
				requiredBy,
				dependencyRequirementText(dep),
				outcome.value,
			)
		}
	}
	return nil
}

func dependencyRequirementText(dep *catalog.DescriptorDependency) string {
	parts := make([]string, 0, 1+len(dep.AnyOf))
	parts = append(parts, strings.TrimSpace(dep.ID+" "+dep.Constraint))
	for i := range dep.AnyOf {
		alternative := &dep.AnyOf[i]
		parts = append(
			parts,
			strings.TrimSpace(alternative.ID+" "+alternative.Constraint),
		)
	}
	if len(parts) == 1 {
		return parts[0]
	}
	return "one of " + strings.Join(parts, ", ")
}
