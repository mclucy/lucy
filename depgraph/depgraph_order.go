package depgraph

import (
	"slices"
)

// Leaves returns artifacts with no dependency on another artifact. Being
// selected by a manifest requirement does not disqualify a package.
func (g *Graph) Leaves() []*ArtifactNode {
	artifacts, owner := g.artifactOwners()
	dependent := make(map[*ArtifactNode]bool)
	for _, node := range g.Nodes {
		module, ok := node.(*ModuleNode)
		if !ok || len(module.Children) == 0 {
			continue
		}
		artifact := owner[module]
		if artifact == nil {
			continue
		}
		for _, child := range module.Children {
			if owner[child] != artifact {
				dependent[artifact] = true
				break
			}
		}
	}
	leaves := make([]*ArtifactNode, 0, len(artifacts))
	for _, artifact := range artifacts {
		if dependent[artifact] {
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
	dependencies := make(map[*ArtifactNode]map[*ArtifactNode]bool, len(artifacts))
	dependents := make(map[*ArtifactNode][]*ArtifactNode, len(artifacts))
	for _, node := range g.Nodes {
		dependent := owner[node]
		if dependent == nil {
			continue
		}
		for _, child := range nodeChildren(node) {
			dependency := owner[child]
			if dependency == nil || dependency == dependent {
				continue
			}
			if dependencies[dependent] == nil {
				dependencies[dependent] = make(map[*ArtifactNode]bool)
			}
			if dependencies[dependent][dependency] {
				continue
			}
			dependencies[dependent][dependency] = true
			dependents[dependency] = append(dependents[dependency], dependent)
		}
	}

	remaining := make(map[*ArtifactNode]int, len(artifacts))
	queue := make([]*ArtifactNode, 0, len(artifacts))
	for _, artifact := range artifacts {
		remaining[artifact] = len(dependencies[artifact])
		if remaining[artifact] == 0 {
			queue = append(queue, artifact)
		}
	}

	// Each artifact enters the queue at most once, so insertion reuses the
	// preallocated capacity.
	ordered := make([]*ArtifactNode, 0, len(artifacts))
	for head := 0; head < len(queue); head++ {
		artifact := queue[head]
		ordered = append(ordered, artifact)
		for _, dependent := range dependents[artifact] {
			remaining[dependent]--
			if remaining[dependent] != 0 {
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
		return artifacts
	}
	return ordered
}

// Ownership is an explicit shipping edge. A project can pin several files,
// and a file can ship modules from more than one ecosystem.
func (g *Graph) artifactOwners() ([]*ArtifactNode, map[Node]*ArtifactNode) {
	artifacts := make([]*ArtifactNode, 0, len(g.Nodes))
	owner := make(map[Node]*ArtifactNode, len(g.Nodes))
	for _, node := range g.Nodes {
		artifact, ok := node.(*ArtifactNode)
		if !ok {
			continue
		}
		artifacts = append(artifacts, artifact)
		owner[artifact] = artifact
		for _, child := range artifact.Children {
			if module, ok := child.(*ModuleNode); ok {
				owner[module] = artifact
			}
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
