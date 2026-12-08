// Package depgraph models the package graph recorded in a workspace lock and
// traverses it. It returns graph facts only; commands own presentation.
package depgraph

import (
	"cmp"
	"slices"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/server"
	"github.com/mclucy/lucy/upstream"
)

// Node is one node of a resolved package graph: an upstream artifact or a
// descriptor module an artifact ships. Identity is always an explicit field;
// nothing is recovered by parsing a display string.
//
//sumtype:decl
type Node interface {
	isNode()
	// Key is the scoped identity used to address the node within a graph.
	Key() string
	// Identifier is the artifact coordinate or the native module ID.
	Identifier() string
}

// ArtifactNode is one upstream artifact the lock pins.
type ArtifactNode struct {
	Version     string
	Filename    string
	Environment server.Environment
	Ecosystem   catalog.Ecosystem

	// Provider and ProjectID are the artifact's upstream coordinates.
	Provider  catalog.Provider
	ProjectID string

	// Requirements lists the manifest requirement references bound to this
	// artifact. One artifact can satisfy several declared references.
	Requirements []string

	// Root reports that an enabled manifest requirement selects the artifact.
	Root bool

	Children []Node
	Parents  []Node
}

// ModuleNode is one descriptor module shipped by an artifact.
type ModuleNode struct {
	ID       string
	Version  string
	Filename string

	// Artifact is the provider:project coordinate of the shipping artifact.
	Artifact    string
	Environment server.Environment
	Ecosystem   catalog.Ecosystem

	Children []Node
	Parents  []Node
}

func (*ArtifactNode) isNode() {}
func (*ModuleNode) isNode()   {}

// Key returns the scoped identity used to address the node within a graph.
func (n *ArtifactNode) Key() string {
	return nodeKey(n.Environment, n.Ecosystem, n.Coordinate())
}

// Identifier returns the artifact's provider:project coordinate.
func (n *ArtifactNode) Identifier() string { return n.Coordinate() }

// Coordinate renders the artifact's explicit provider coordinates.
func (n *ArtifactNode) Coordinate() string {
	return artifactCoordinate(n.Provider, n.ProjectID)
}

// Key returns the scoped identity used to address the node within a graph.
func (n *ModuleNode) Key() string {
	return nodeKey(n.Environment, n.Ecosystem, n.ID)
}

// Identifier returns the native module ID.
func (n *ModuleNode) Identifier() string { return n.ID }

// Graph is one resolved package universe. Nodes are unique by scoped
// identity, and Roots are the artifacts an enabled requirement selects.
type Graph struct {
	// Nodes are keyed by the scoped node key, so identically named modules in
	// different environments or ecosystems stay distinct.
	Nodes map[string]Node

	// Roots are the artifacts an enabled manifest requirement selects.
	Roots []*ArtifactNode
}

// nodeKey scopes an identity so edges never cross environments or
// ecosystems.
func nodeKey(
	environment server.Environment,
	ecosystem catalog.Ecosystem,
	id string,
) string {
	return string(environment) + "|" + string(ecosystem) + "|" + id
}

func artifactCoordinate(provider catalog.Provider, projectID string) string {
	return provider.String() + ":" + projectID
}

// normalizedPackage is one lock package reduced to the facts the graph
// builder consumes.
type normalizedPackage struct {
	environment  server.Environment
	ecosystem    catalog.Ecosystem
	provider     catalog.Provider
	projectID    string
	version      string
	filename     string
	modules      []catalog.DescriptorModule
	dependencies []upstream.ProjectDependency
	requirements []string
	root         bool
}

// Build builds the graph from a lock's resolved packages.
//
// Roots are the artifacts selected by an enabled manifest requirement. Edges
// come from each artifact's native module descriptors and from the project
// relationships the lock records. The server core and bootstrap inputs are
// lock inputs, not packages, so they never become graph nodes.
func Build(lock *document.Lock) *Graph {
	packages := normalizePackages(lock)
	return buildGraph(packages)
}

func normalizePackages(lock *document.Lock) []normalizedPackage {
	packs := make([]normalizedPackage, 0, len(lock.Packages))
	for _, pkg := range lock.Packages {
		p := normalizedPackage{
			environment:  pkg.Environment,
			ecosystem:    pkg.Ecosystem,
			provider:     pkg.Provider,
			projectID:    pkg.ProjectID,
			version:      pkg.Version.String(),
			filename:     pkg.Filename,
			modules:      pkg.Modules,
			dependencies: pkg.Dependencies,
		}
		for _, binding := range pkg.Requirements() {
			if binding.Reference == "" {
				continue
			}
			if !slices.Contains(p.requirements, binding.Reference) {
				p.requirements = append(p.requirements, binding.Reference)
			}
			if binding.State == document.RequirementEnabled {
				p.root = true
			}
		}
		packs = append(packs, p)
	}
	return packs
}

func buildGraph(packages []normalizedPackage) *Graph {
	graph := &Graph{
		Nodes: make(map[string]Node, len(packages)),
	}
	// artifacts keeps package order so children come out the same on every
	// build.
	artifacts := make([]*ArtifactNode, 0, len(packages))
	moduleDependencies := make(map[string][]catalog.DescriptorDependency)
	projectDependencies := make(map[string][]upstream.ProjectDependency)
	// shipped maps an artifact key to the module nodes it introduced.
	shipped := make(map[string][]*ModuleNode)

	for _, pkg := range packages {
		coordinate := artifactCoordinate(pkg.provider, pkg.projectID)
		key := nodeKey(pkg.environment, pkg.ecosystem, coordinate)
		artifact, ok := graph.Nodes[key].(*ArtifactNode)
		if !ok {
			artifact = &ArtifactNode{
				Version:     pkg.version,
				Filename:    pkg.filename,
				Environment: pkg.environment,
				Ecosystem:   pkg.ecosystem,
				Provider:    pkg.provider,
				ProjectID:   pkg.projectID,
			}
			graph.Nodes[key] = artifact
			artifacts = append(artifacts, artifact)
		}
		for _, reference := range pkg.requirements {
			if !slices.Contains(artifact.Requirements, reference) {
				artifact.Requirements = append(artifact.Requirements, reference)
			}
		}
		if pkg.root && !artifact.Root {
			artifact.Root = true
			graph.Roots = append(graph.Roots, artifact)
		}

		for _, module := range pkg.modules {
			moduleKey := nodeKey(pkg.environment, pkg.ecosystem, module.ID)
			if _, occupied := graph.Nodes[moduleKey]; !occupied {
				moduleNode := &ModuleNode{
					ID:          module.ID,
					Version:     module.Version.String(),
					Filename:    pkg.filename,
					Artifact:    coordinate,
					Environment: pkg.environment,
					Ecosystem:   pkg.ecosystem,
				}
				graph.Nodes[moduleKey] = moduleNode
				shipped[key] = append(shipped[key], moduleNode)
			}
			moduleDependencies[moduleKey] = module.Dependencies
		}
		projectDependencies[key] = append(
			projectDependencies[key],
			pkg.dependencies...,
		)
	}

	// Every artifact hangs the modules it ships, so a tree that reaches an
	// artifact below the roots still shows what that artifact ships.
	for _, artifact := range artifacts {
		for _, module := range shipped[artifact.Key()] {
			artifact.Children = append(artifact.Children, module)
			module.Parents = append(module.Parents, artifact)
		}
	}

	// A release also records project-level dependencies outside its module
	// descriptors, and the lock keeps them.
	for _, artifact := range artifacts {
		for _, dep := range projectDependencies[artifact.Key()] {
			if negativeDependency(dep.Role) {
				continue
			}
			child := resolveProjectDependency(graph, artifact, dep)
			if child == nil || child == artifact ||
				slices.Contains(artifact.Children, Node(child)) {
				continue
			}
			artifact.Children = append(artifact.Children, child)
			child.Parents = append(child.Parents, artifact)
		}
	}

	// Dependency edges stay inside one environment/ecosystem scope.
	for key, deps := range moduleDependencies {
		node, ok := graph.Nodes[key].(*ModuleNode)
		if !ok {
			continue
		}
		for _, dep := range deps {
			if negativeDependency(dep.Role) {
				continue
			}
			child := resolveDependencyNode(graph, node, dep)
			if child == nil || child == Node(node) || slices.Contains(node.Children, child) {
				continue
			}
			node.Children = append(node.Children, child)
			switch child := child.(type) {
			case *ArtifactNode:
				child.Parents = append(child.Parents, node)
			case *ModuleNode:
				child.Parents = append(child.Parents, node)
			}
		}
	}

	sortArtifacts(graph.Roots)
	return graph
}

// resolveProjectDependency maps a recorded project relationship onto the
// artifact that provides it in the declaring artifact's scope.
func resolveProjectDependency(
	graph *Graph,
	artifact *ArtifactNode,
	dep upstream.ProjectDependency,
) *ArtifactNode {
	if dep.Provider == catalog.ProviderUnspecified || dep.ProjectID == "" {
		return nil
	}
	node, _ := graph.Nodes[nodeKey(
		artifact.Environment,
		artifact.Ecosystem,
		artifactCoordinate(dep.Provider, dep.ProjectID),
	)].(*ArtifactNode)
	if node == artifact {
		return nil
	}
	return node
}

// negativeDependency reports a relationship that forbids another package
// instead of requiring it, so the graph draws no edge for it.
func negativeDependency(role catalog.DependencyRole) bool {
	return role == catalog.DependencyIncompatible ||
		role == catalog.DependencyConflict
}

// resolveDependencyNode maps a declared dependency onto a graph node. A native
// dependency names a module ID; when it instead carries upstream project
// coordinates, it resolves to the artifact that ships them. An any-of group
// resolves through the first alternative the graph holds, as the resolver
// accepts any one alternative.
func resolveDependencyNode(
	graph *Graph,
	module *ModuleNode,
	dep catalog.DescriptorDependency,
) Node {
	if node := resolveDependencyIdentity(graph, module, dep); node != nil {
		return node
	}
	for _, alternative := range dep.AnyOf {
		if node := resolveDependencyNode(graph, module, alternative); node != nil {
			return node
		}
	}
	return nil
}

func resolveDependencyIdentity(
	graph *Graph,
	module *ModuleNode,
	dep catalog.DescriptorDependency,
) Node {
	lookup := func(id string) Node {
		return graph.Nodes[nodeKey(module.Environment, module.Ecosystem, id)]
	}
	if dep.ModuleID != "" {
		if node := lookup(dep.ModuleID); node != nil {
			return node
		}
	}
	if dep.Provider != catalog.ProviderUnspecified && dep.ProjectID != "" {
		if node := lookup(artifactCoordinate(dep.Provider, dep.ProjectID)); node != nil {
			return node
		}
	}
	if dep.ModuleID == "" && dep.ID != "" {
		if node := lookup(dep.ID); node != nil {
			return node
		}
	}
	return nil
}

// sortArtifacts orders artifacts by identifier, then by scoped identity.
func sortArtifacts(nodes []*ArtifactNode) {
	slices.SortFunc(nodes, compareArtifacts)
}

func compareArtifacts(a, b *ArtifactNode) int {
	if c := cmp.Compare(a.Identifier(), b.Identifier()); c != 0 {
		return c
	}
	return cmp.Compare(a.Key(), b.Key())
}
