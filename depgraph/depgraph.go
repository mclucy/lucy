// Package depgraph models the package graph recorded in a workspace lock and
// traverses it. It returns graph facts only; commands own presentation.
package depgraph

import (
	"cmp"
	"iter"
	"slices"
	"strconv"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/server"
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
	position    int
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
	position int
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
	return nodeKey(n.Environment, n.Ecosystem, n.Coordinate(), n.position)
}

// Identifier returns the artifact's provider:project coordinate.
func (n *ArtifactNode) Identifier() string { return n.Coordinate() }

// Coordinate renders the artifact's explicit provider coordinates.
func (n *ArtifactNode) Coordinate() string {
	return artifactCoordinate(n.Provider, n.ProjectID)
}

// Key returns the scoped identity used to address the node within a graph.
func (n *ModuleNode) Key() string {
	return nodeKey(n.Environment, n.Ecosystem, n.ID, n.position)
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

// The position in the lock projection distinguishes files of one project,
// repeated module declarations and module IDs that look like coordinates.
func nodeKey(
	environment server.Environment,
	ecosystem catalog.Ecosystem,
	id string,
	position int,
) string {
	return string(environment) + "|" + string(ecosystem) + "|" + id + "|" + strconv.Itoa(position)
}

func artifactCoordinate(provider catalog.Provider, projectID string) string {
	return provider.String() + ":" + projectID
}

// ModuleIndex locates a descriptor in packages[Package].Modules[Module].
type ModuleIndex struct {
	Package int
	Module  int
}

type bindingKey struct {
	environment server.Environment
	provider    catalog.Provider
	projectID   string
	moduleID    string
}

// Bindings yields the source and target of each positive descriptor binding
// between selected package modules. The lock names the answering module, not
// necessarily the alias or alternative the descriptor requested. It omits the
// target ecosystem, so the binding must be unique across the environment.
func Bindings(packages []document.Package) iter.Seq2[ModuleIndex, ModuleIndex] {
	return bindings(packages, false)
}

// RequiredBindings yields only descriptor bindings that the target lock
// package records as required by the source project.
func RequiredBindings(packages []document.Package) iter.Seq2[ModuleIndex, ModuleIndex] {
	return bindings(packages, true)
}

func bindings(packages []document.Package, requiredOnly bool) iter.Seq2[ModuleIndex, ModuleIndex] {
	return func(yield func(ModuleIndex, ModuleIndex) bool) {
		targets := make(map[bindingKey]ModuleIndex, len(packages))
		for pi := range packages {
			p := &packages[pi]
			if !p.Enabled() || p.Provider == catalog.ProviderUnspecified ||
				p.Provider == catalog.ProviderUnknown || p.ProjectID == "" {
				continue
			}
			for mi := range p.Modules {
				m := &p.Modules[mi]
				if m.ID == "" || m.ClientSideOnly {
					continue
				}
				key := bindingKey{p.Environment, p.Provider, p.ProjectID, m.ID}
				if _, exists := targets[key]; exists {
					targets[key] = ModuleIndex{Package: -1}
				} else {
					targets[key] = ModuleIndex{pi, mi}
				}
			}
		}
		for pi := range packages {
			p := &packages[pi]
			if !p.Enabled() {
				continue
			}
			for mi := range p.Modules {
				m := &p.Modules[mi]
				if m.ClientSideOnly {
					continue
				}
				source := ModuleIndex{pi, mi}
				for di := range m.Dependencies {
					dep := &m.Dependencies[di]
					if dep.Role == catalog.DependencyIncompatible || dep.Role == catalog.DependencyConflict ||
						dep.Role == catalog.DependencyPython {
						continue
					}
					key := bindingKey{p.Environment, dep.Provider, dep.ProjectID, dep.ModuleID}
					target, ok := targets[key]
					if !ok || target.Package < 0 || target == source {
						continue
					}
					if requiredOnly {
						supplier := &packages[target.Package]
						parent := catalog.Ref{Provider: p.Provider, Name: catalog.Name(p.ProjectID)}
						// An alternative can supply the effective role of a group.
						if (dep.Role != catalog.DependencyRequired && len(dep.AnyOf) == 0) ||
							supplier.Demand() != document.DependencyRequired ||
							!slices.Contains(supplier.Dependents(), parent) ||
							(p.Ecosystem != supplier.Ecosystem &&
								!slices.Contains(p.Ecosystem.LoadedAlongside(), supplier.Ecosystem)) {
							continue
						}
					}
					if !yield(source, target) {
						return
					}
				}
			}
		}
	}
}

// Build projects pinned artifacts, the modules each ships and their locked
// bindings. Upstream project relationships are not module dependencies.
func Build(lock *document.Lock) *Graph {
	graph := &Graph{Nodes: make(map[string]Node, len(lock.Packages))}
	artifacts := make([]*ArtifactNode, len(lock.Packages))
	for pi := range lock.Packages {
		p := &lock.Packages[pi]
		artifact := &ArtifactNode{
			position:    len(graph.Nodes),
			Version:     p.Version.String(),
			Filename:    p.Filename,
			Environment: p.Environment,
			Ecosystem:   p.Ecosystem,
			Provider:    p.Provider,
			ProjectID:   p.ProjectID,
		}
		artifacts[pi] = artifact
		graph.Nodes[artifact.Key()] = artifact
		for _, binding := range p.Requirements() {
			if binding.Reference == "" {
				continue
			}
			if !slices.Contains(artifact.Requirements, binding.Reference) {
				artifact.Requirements = append(artifact.Requirements, binding.Reference)
			}
			if binding.State == document.RequirementEnabled {
				artifact.Root = true
			}
		}
		if artifact.Root {
			graph.Roots = append(graph.Roots, artifact)
		}
		coordinate := artifact.Coordinate()
		artifact.Children = make([]Node, len(p.Modules))
		for mi := range p.Modules {
			m := &p.Modules[mi]
			module := &ModuleNode{
				position:    len(graph.Nodes),
				ID:          m.ID,
				Version:     m.Version.String(),
				Filename:    p.Filename,
				Artifact:    coordinate,
				Environment: p.Environment,
				Ecosystem:   cmp.Or(m.Ecosystem, p.Ecosystem),
				Parents:     []Node{artifact},
			}
			graph.Nodes[module.Key()] = module
			artifact.Children[mi] = module
		}
	}
	for source, target := range Bindings(lock.Packages) {
		parent := artifacts[source.Package].Children[source.Module].(*ModuleNode)
		child := artifacts[target.Package].Children[target.Module].(*ModuleNode)
		if !slices.Contains(parent.Children, Node(child)) {
			parent.Children = append(parent.Children, child)
			child.Parents = append(child.Parents, parent)
		}
	}
	sortArtifacts(graph.Roots)
	return graph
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
