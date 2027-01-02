package depgraph

import (
	"slices"
)

// Leaves returns artifacts with no dependency on another artifact. Being
// selected by a manifest requirement does not disqualify a package.
func (g *Graph) Leaves() []*ArtifactNode {
	leaves := make([]*ArtifactNode, 0, len(g.Artifacts))
	for _, artifact := range g.Artifacts {
		if len(artifact.Dependencies) != 0 {
			continue
		}
		leaves = append(leaves, artifact)
	}
	return leaves
}

// OrderedArtifacts returns every artifact node in dependency-first order.
// On cycles it returns coordinate order instead.
func (g *Graph) OrderedArtifacts() []*ArtifactNode {
	dependents := make(map[*ArtifactNode][]*ArtifactNode, len(g.Artifacts))
	remaining := make(map[*ArtifactNode]int, len(g.Artifacts))
	queue := make([]*ArtifactNode, 0, len(g.Artifacts))
	for _, artifact := range g.Artifacts {
		remaining[artifact] = len(artifact.Dependencies)
		if remaining[artifact] == 0 {
			queue = append(queue, artifact)
		}
		for _, dependency := range artifact.Dependencies {
			dependents[dependency] = append(dependents[dependency], artifact)
		}
	}

	// Each artifact enters the queue at most once. The processed prefix is
	// already in dependency order.
	for head := 0; head < len(queue); head++ {
		artifact := queue[head]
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
	if len(queue) != len(g.Artifacts) {
		queue = append(queue[:0], g.Artifacts...)
	}
	return queue
}
