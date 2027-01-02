// Package depgraph models the package graph recorded in a workspace lock and
// traverses it. It returns graph facts only; commands own presentation.
package depgraph

import (
	"cmp"
	"iter"
	"path/filepath"
	"slices"
	"strings"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/server"
)

// ArtifactNode is one upstream artifact the lock pins.
type ArtifactNode struct {
	Name        string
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

	Modules []*ModuleNode
	// Dependencies lists each other artifact bound by these modules once.
	Dependencies []*ArtifactNode
}

// ModuleNode is one descriptor module shipped by an artifact.
type ModuleNode struct {
	ID        string
	Version   string
	Ecosystem catalog.Ecosystem
	Artifact  *ArtifactNode
	Requires  []*ModuleNode
}

// Coordinate renders the artifact's explicit provider coordinates.
func (n *ArtifactNode) Coordinate() string {
	return n.Provider.String() + ":" + n.ProjectID
}

// Graph keeps distinct files and modules even when their coordinates match.
type Graph struct {
	Artifacts []*ArtifactNode

	// Roots are the artifacts an enabled manifest requirement selects.
	Roots []*ArtifactNode
}

// PackageReference prefers an enabled declaration. A disabled package or a
// removed pin can still carry the reference that originally selected it.
func PackageReference(p *document.Package) string {
	bindings := p.Requirements()
	for _, binding := range bindings {
		if binding.State == document.RequirementEnabled {
			return binding.Reference
		}
	}
	if len(bindings) != 0 {
		return bindings[0].Reference
	}
	return ""
}

// PackageName uses the declared name before the module that other packages
// bind to. Neither name changes the upstream project identity.
func PackageName(p *document.Package, reference, moduleID string) string {
	if reference == "" {
		reference = PackageReference(p)
	}
	if reference != "" {
		_, name, err := document.ParseReference(reference)
		if err != nil {
			return reference
		}
		return name
	}
	if name := cmp.Or(moduleID, p.ProjectID); name != "" {
		return name
	}
	return strings.TrimSuffix(p.Filename, filepath.Ext(p.Filename))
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
	artifacts := make([]*ArtifactNode, len(lock.Packages))
	for pi := range lock.Packages {
		p := &lock.Packages[pi]
		artifact := &ArtifactNode{
			Root:        p.Root(),
			Version:     p.Version.String(),
			Filename:    p.Filename,
			Environment: p.Environment,
			Ecosystem:   p.Ecosystem,
			Provider:    p.Provider,
			ProjectID:   p.ProjectID,
		}
		artifacts[pi] = artifact
		artifact.Modules = make([]*ModuleNode, len(p.Modules))
		for _, binding := range p.Requirements() {
			if binding.Reference == "" {
				continue
			}
			if !slices.Contains(artifact.Requirements, binding.Reference) {
				artifact.Requirements = append(artifact.Requirements, binding.Reference)
			}
		}
		for mi := range p.Modules {
			m := &p.Modules[mi]
			artifact.Modules[mi] = &ModuleNode{
				ID:        m.ID,
				Version:   m.Version.String(),
				Artifact:  artifact,
				Ecosystem: cmp.Or(m.Ecosystem, p.Ecosystem),
			}
		}
	}
	for source, target := range Bindings(lock.Packages) {
		parent := artifacts[source.Package].Modules[source.Module]
		child := artifacts[target.Package].Modules[target.Module]
		if !slices.Contains(parent.Requires, child) {
			parent.Requires = append(parent.Requires, child)
		}
		if parent.Artifact != child.Artifact {
			child.Artifact.Name = child.ID
			if !slices.Contains(parent.Artifact.Dependencies, child.Artifact) {
				parent.Artifact.Dependencies = append(parent.Artifact.Dependencies, child.Artifact)
			}
		}
	}
	for i, artifact := range artifacts {
		artifact.Name = PackageName(&lock.Packages[i], "", artifact.Name)
	}
	slices.SortStableFunc(artifacts, compareArtifacts)
	graph := &Graph{Artifacts: artifacts}
	for _, artifact := range artifacts {
		if artifact.Root {
			graph.Roots = append(graph.Roots, artifact)
		}
	}
	return graph
}

func compareArtifacts(a, b *ArtifactNode) int {
	return cmp.Or(
		cmp.Compare(a.Coordinate(), b.Coordinate()),
		cmp.Compare(a.Environment, b.Environment),
		cmp.Compare(a.Ecosystem, b.Ecosystem),
	)
}
