package depgraph

import (
	"slices"
	"testing"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/server"
	"github.com/mclucy/lucy/upstream"
)

func TestOrderedArtifacts(t *testing.T) {
	const (
		environment = server.EnvironmentServer
		ecosystem   = catalog.EcosystemFabric
	)
	pin := func(id, dependency string) document.Package {
		module := catalog.DescriptorModule{ID: id}
		if dependency != "" {
			module.Dependencies = []catalog.DescriptorDependency{{
				ID:        dependency,
				Role:      catalog.DependencyRequired,
				Provider:  catalog.ProviderModrinth,
				ProjectID: dependency,
				ModuleID:  dependency,
			}}
		}
		return document.Package{
			Provider:    catalog.ProviderModrinth,
			ProjectID:   id,
			Environment: environment,
			Ecosystem:   ecosystem,
			Modules:     []catalog.DescriptorModule{module},
		}
	}
	ids := func(nodes []*ArtifactNode) []string {
		ids := make([]string, 0, len(nodes))
		for _, node := range nodes {
			ids = append(ids, node.Coordinate())
		}
		return ids
	}
	stableArtifacts := func(t *testing.T, graph *Graph) []string {
		t.Helper()
		want := ids(graph.OrderedArtifacts())
		seen := make(map[string]bool, len(want))
		for _, id := range want {
			if seen[id] {
				t.Fatalf("OrderedArtifacts() repeated %q: %v", id, want)
			}
			seen[id] = true
		}
		for range 50 {
			if got := ids(graph.OrderedArtifacts()); !slices.Equal(got, want) {
				t.Fatalf("OrderedArtifacts() = %v, first call = %v", got, want)
			}
		}
		return want
	}
	requireBefore := func(t *testing.T, order []string, dependency, dependent string) {
		t.Helper()
		dependencyIndex := slices.Index(order, dependency)
		dependentIndex := slices.Index(order, dependent)
		if dependencyIndex < 0 || dependentIndex < 0 {
			t.Fatalf("artifacts %q and %q missing from order %v", dependency, dependent, order)
		}
		if dependencyIndex > dependentIndex {
			t.Fatalf("dependency %q follows dependent %q in %v", dependency, dependent, order)
		}
	}

	t.Run("module provider precedes its dependent", func(t *testing.T) {
		bound := catalog.DescriptorDependency{
			ID:        "alias",
			Role:      catalog.DependencyRequired,
			Provider:  catalog.ProviderModrinth,
			ProjectID: "provider",
			ModuleID:  "provider-api",
		}
		graph := Build(&document.Lock{Packages: []document.Package{
			{
				Environment: environment,
				Ecosystem:   catalog.EcosystemQuilt,
				Provider:    catalog.ProviderModrinth,
				ProjectID:   "dependent",
				Modules: []catalog.DescriptorModule{
					{ID: "dependent", Dependencies: []catalog.DescriptorDependency{bound}},
				},
			},
			{
				Environment: environment,
				Ecosystem:   ecosystem,
				Provider:    catalog.ProviderModrinth,
				ProjectID:   "provider",
				Modules: []catalog.DescriptorModule{
					{ID: "provider-api", Provides: []string{"alias"}},
					{ID: "provider-deep", Dependencies: []catalog.DescriptorDependency{bound}},
				},
				// The upstream relationship would make a cycle, but neither
				// descriptor binds to the dependent.
				Dependencies: []upstream.ProjectDependency{{
					Provider:  catalog.ProviderModrinth,
					ProjectID: "dependent",
					Role:      catalog.DependencyRequired,
				}},
			},
		}})
		order := stableArtifacts(t, graph)
		requireBefore(t, order, "modrinth:provider", "modrinth:dependent")
		if got := ids(graph.Leaves()); !slices.Equal(got, []string{"modrinth:provider"}) {
			t.Fatalf("Leaves() = %v, want just the provider", got)
		}
	})

	t.Run("dependencies of dependencies come first", func(t *testing.T) {
		graph := Build(&document.Lock{Packages: []document.Package{
			pin("app", "library"),
			pin("library", "provider"),
			pin("provider", ""),
		}})
		order := stableArtifacts(t, graph)
		requireBefore(t, order, "modrinth:provider", "modrinth:library")
		requireBefore(t, order, "modrinth:library", "modrinth:app")
	})

	t.Run("cycle still lists every artifact once", func(t *testing.T) {
		graph := Build(&document.Lock{Packages: []document.Package{
			pin("provider", "dependent"),
			pin("dependent", "provider"),
		}})
		want := []string{"modrinth:dependent", "modrinth:provider"}
		if got := stableArtifacts(t, graph); !slices.Equal(got, want) {
			t.Fatalf("OrderedArtifacts() = %v, want %v", got, want)
		}
	})
}
