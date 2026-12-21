package resolve

import (
	"cmp"
	"slices"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/document"
	serverpkg "github.com/mclucy/lucy/server"
	versionpkg "github.com/mclucy/lucy/version"
)

func packageKey(p *document.Package) projectKey {
	return projectKey{p.Environment, p.Ecosystem, p.Provider, p.ProjectID}
}

func (k projectKey) ref() catalog.Ref {
	return catalog.Ref{Provider: k.provider, Name: catalog.Name(k.project)}
}

// A locked edge locates a possible supplier, even when the current release
// does not list it. Dependents contains the effective required edges but
// omits the parent's ecosystem, so skip ambiguous parent references.
func (l lockIndex) lockedEdges(packages []document.Package, target Target) map[projectKey][]projectKey {
	if len(packages) == 0 {
		return nil
	}
	unique := make(map[projectKey]projectKey, len(l.byProject))
	for key, pin := range l.byProject {
		ref := key
		ref.ecosystem = catalog.EcosystemUnspecified
		if _, exists := unique[ref]; exists || pin == nil {
			unique[ref] = projectKey{}
		} else {
			unique[ref] = key
		}
	}
	edges := make(map[projectKey][]projectKey)
	for i := range packages {
		p := &packages[i]
		key := packageKey(p)
		if l.byProject[key] == nil || len(p.Dependents()) == 0 {
			continue
		}
		if p.Environment == serverpkg.EnvironmentServer && !SupportsPackages(target, p.Ecosystem) {
			continue
		}
		for _, ref := range p.Dependents() {
			parent := unique[projectKey{
				environment: p.Environment,
				provider:    ref.Provider,
				project:     string(ref.Name),
			}]
			if parent.project != "" && key != parent {
				edges[parent] = append(edges[parent], key)
			}
		}
	}
	for parent, children := range edges {
		slices.SortFunc(children, func(a, b projectKey) int {
			return cmp.Or(
				cmp.Compare(a.ecosystem, b.ecosystem),
				cmp.Compare(a.provider, b.provider),
				cmp.Compare(a.project, b.project),
			)
		})
		edges[parent] = slices.Compact(children)
	}
	return edges
}

// Optional projects are explicit requests. Required project records instead
// supply alternatives for the missing descriptor requirements of this parent.
func (s *packageSearch) dependencies(parent projectKey, missing []ModuleProblem) []projectRequest {
	var requests []projectRequest
	add := func(key projectKey, release string) {
		if _, selected := s.chosen[key]; selected && len(missing) != 0 {
			return
		}
		i := slices.IndexFunc(requests, func(r projectRequest) bool { return r.key == key })
		if i == -1 {
			r := projectRequest{key: key, origin: originDependency, parent: parent, missing: missing}
			if len(missing) == 0 {
				r.requirements = []document.RequirementBinding{{
					Reference: key.ref().String(),
					Selector:  versionpkg.Stable,
				}}
			}
			i = len(requests)
			requests = append(requests, r)
		}
		if release != "" {
			requests[i].releaseHints = append(requests[i].releaseHints, releaseHint{releaseID: release})
		}
	}
	role := catalog.DependencyOptional
	if len(missing) != 0 {
		role = catalog.DependencyRequired
		for _, child := range s.locked[parent] {
			add(child, s.previous.byProject[child].ReleaseID)
		}
	}
	for _, dep := range s.chosen[parent].pkg.Dependencies {
		if dep.Role != role || !dep.Provider.IsPackageRegistry() || dep.ProjectID == "" {
			continue
		}
		add(projectKey{parent.environment, parent.ecosystem, dep.Provider, dep.ProjectID}, dep.ReleaseID)
	}
	return requests
}
