package depgraph

import (
	"slices"
)

// Leaves returns artifact nodes that declare no dependencies. An artifact is
// a leaf when neither a module it ships nor the artifact itself depends on
// another artifact. Being selected by a manifest requirement does not
// disqualify a package: leaves describe the dependency graph, not
// removability.
func (g *Graph) Leaves() []*ArtifactNode {
	artifacts, owner := g.artifactOwners()
	dependent := make(map[string]bool)
	for _, node := range g.Nodes {
		module, ok := node.(*ModuleNode)
		if !ok || len(module.Children) == 0 {
			continue
		}
		artifact, ok := g.Nodes[nodeKey(
			module.Environment,
			module.Ecosystem,
			module.Artifact,
		)].(*ArtifactNode)
		if !ok {
			continue
		}
		for _, child := range module.Children {
			if owner[child.Key()] != artifact {
				dependent[artifact.Key()] = true
			}
		}
	}
	leaves := make([]*ArtifactNode, 0, len(artifacts))
	for _, artifact := range artifacts {
		if dependent[artifact.Key()] {
			continue
		}
		if slices.ContainsFunc(artifact.Children, func(child Node) bool {
			_, isArtifact := child.(*ArtifactNode)
			return isArtifact
		}) {
			continue
		}
		leaves = append(leaves, artifact)
	}
	sortArtifacts(leaves)
	return leaves
}

// OrderedArtifacts returns every artifact node in dependency-first order.
//
// The order is computed on the artifact graph. An artifact only becomes ready
// after every module it ships, while a dependent only waits for the module it
// needs, so collapsing each module onto its artifact first keeps the edge from
// that dependent to the package that provides the required module.
func (g *Graph) OrderedArtifacts() []*ArtifactNode {
	artifacts, owner := g.artifactOwners()
	sortArtifacts(artifacts)

	// Lift edges onto owning artifacts, dropping the tree-only
	// artifact-to-own-module self edges.
	dependencies := make(map[string]map[string]bool, len(artifacts))
	dependents := make(map[string][]*ArtifactNode, len(artifacts))
	for _, node := range g.Nodes {
		dependent := owner[node.Key()]
		if dependent == nil {
			continue
		}
		dependentKey := dependent.Key()
		for _, child := range nodeChildren(node) {
			dependency := owner[child.Key()]
			if dependency == nil || dependency == dependent {
				continue
			}
			dependencyKey := dependency.Key()
			if dependencies[dependentKey] == nil {
				dependencies[dependentKey] = make(map[string]bool)
			}
			if dependencies[dependentKey][dependencyKey] {
				continue
			}
			dependencies[dependentKey][dependencyKey] = true
			dependents[dependencyKey] = append(dependents[dependencyKey], dependent)
		}
	}

	remaining := make(map[string]int, len(artifacts))
	queue := make([]*ArtifactNode, 0, len(artifacts))
	for _, artifact := range artifacts {
		key := artifact.Key()
		remaining[key] = len(dependencies[key])
		if remaining[key] == 0 {
			queue = append(queue, artifact)
		}
	}
	sortArtifacts(queue)

	// Each artifact enters the queue at most once, so insertion reuses the
	// preallocated capacity.
	ordered := make([]*ArtifactNode, 0, len(artifacts))
	for head := 0; head < len(queue); head++ {
		artifact := queue[head]
		ordered = append(ordered, artifact)
		for _, dependent := range dependents[artifact.Key()] {
			dependentKey := dependent.Key()
			remaining[dependentKey]--
			if remaining[dependentKey] != 0 {
				continue
			}
			index, _ := slices.BinarySearchFunc(
				queue[head+1:],
				dependent,
				compareArtifacts,
			)
			queue = slices.Insert(queue, head+1+index, dependent)
		}
	}
	if len(ordered) != len(artifacts) {
		sortArtifacts(artifacts)
		return artifacts
	}
	return ordered
}

// artifactOwners returns every artifact and maps each node key to the artifact
// it belongs to. A module belongs to the artifact that ships it.
func (g *Graph) artifactOwners() ([]*ArtifactNode, map[string]*ArtifactNode) {
	artifacts := make([]*ArtifactNode, 0, len(g.Nodes))
	owner := make(map[string]*ArtifactNode, len(g.Nodes))
	for key, node := range g.Nodes {
		if artifact, ok := node.(*ArtifactNode); ok {
			artifacts = append(artifacts, artifact)
			owner[key] = artifact
		}
	}
	for key, node := range g.Nodes {
		module, ok := node.(*ModuleNode)
		if !ok {
			continue
		}
		artifact, ok := g.Nodes[nodeKey(
			module.Environment,
			module.Ecosystem,
			module.Artifact,
		)].(*ArtifactNode)
		if ok {
			owner[key] = artifact
		}
	}
	return artifacts, owner
}

func nodeChildren(node Node) []Node {
	switch node := node.(type) {
	case *ArtifactNode:
		return node.Children
	case *ModuleNode:
		return node.Children
	}
	return nil
}
