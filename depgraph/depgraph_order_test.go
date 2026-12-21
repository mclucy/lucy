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
	artifact := func(id string) *ArtifactNode {
		return &ArtifactNode{
			Provider:    catalog.ProviderModrinth,
			ProjectID:   id,
			Environment: environment,
			Ecosystem:   ecosystem,
		}
	}
	link := func(parent, child Node) {
		switch parent := parent.(type) {
		case *ArtifactNode:
			parent.Children = append(parent.Children, child)
		case *ModuleNode:
			parent.Children = append(parent.Children, child)
		}
		switch child := child.(type) {
		case *ArtifactNode:
			child.Parents = append(child.Parents, parent)
		case *ModuleNode:
			child.Parents = append(child.Parents, parent)
		}
	}
	buildGraph := func(nodes ...Node) *Graph {
		built := &Graph{Nodes: make(map[string]Node, len(nodes))}
		for _, node := range nodes {
			built.Nodes[node.Key()] = node
		}
		return built
	}
	ids := func(nodes []*ArtifactNode) []string {
		ids := make([]string, 0, len(nodes))
		for _, node := range nodes {
			ids = append(ids, node.Identifier())
		}
		return ids
	}
	// The graph is map-backed, so callers rely on the same order on every call
	// and on each artifact appearing exactly once.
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

	t.Run("direct artifact edge is preserved", func(t *testing.T) {
		provider := artifact("provider")
		dependent := artifact("dependent")
		link(dependent, provider)

		order := stableArtifacts(t, buildGraph(provider, dependent))
		requireBefore(t, order, provider.Identifier(), dependent.Identifier())
	})

	t.Run("cycle still lists every artifact once", func(t *testing.T) {
		provider := artifact("provider")
		dependent := artifact("dependent")
		link(dependent, provider)
		link(provider, dependent)

		stableArtifacts(t, buildGraph(provider, dependent))
	})
}
