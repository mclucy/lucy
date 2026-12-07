package cli

import (
	"fmt"
	"io"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/depgraph"
	"github.com/mclucy/lucy/internal/cli/help"
	"github.com/spf13/cobra"
)

const flagTreeDepthName = "depth"

func NewTreeCommand(
	contracts *JSONContracts,
	inv *Invocation,
	_ AppProvider,
) *cobra.Command {
	treeCmd := &cobra.Command{
		Use:   "tree",
		Short: help.TreeShort,
		Args:  cobra.NoArgs,
	}
	treeCmd.Flags().Int(
		flagTreeDepthName,
		0,
		"Limit dependency tree depth (0 = unlimited)",
	)
	return registerGraphCommand(
		contracts,
		inv,
		treeCmd,
		func(
			cmd *cobra.Command,
			output *Output,
			graph *depgraph.Graph,
			warnings []string,
		) treeOutput {
			maxDepth, _ := cmd.Flags().GetInt(flagTreeDepthName)
			if output.JSON() {
				maxDepth = 0
			}
			return treeDocument(graph, warnings, maxDepth)
		},
		renderTreeResult,
	)
}

func renderTreeResult(
	cmd *cobra.Command,
	output *Output,
	_ []string,
	result treeOutput,
) error {
	maxDepth, _ := cmd.Flags().GetInt("depth")
	out := output.Human()
	for i, root := range result.Roots {
		writeTreeNode(out, root, i == len(result.Roots)-1, "", maxDepth, 0)
	}
	return nil
}

// writeTreeNode renders one machine node as the human tree.
func writeTreeNode(
	w io.Writer,
	node *treeNode,
	isLast bool,
	prefix string,
	maxDepth int,
	depth int,
) {
	branch := "├── "
	if isLast {
		branch = "└── "
	}
	label := treeNodeLabel(node)
	if node.shown {
		fmt.Fprintf(w, "%s%s%s [shown above]\n", prefix, branch, label)
		return
	}
	fmt.Fprintf(w, "%s%s%s\n", prefix, branch, label)
	if maxDepth > 0 && depth >= maxDepth {
		return
	}
	childPrefix := prefix + "│   "
	if isLast {
		childPrefix = prefix + "    "
	}
	for i, child := range node.Children {
		writeTreeNode(
			w,
			child,
			i == len(node.Children)-1,
			childPrefix,
			maxDepth,
			depth+1,
		)
	}
}

// treeNodeLabel renders one node from its explicit identity; nothing is
// re-derived by parsing the label.
func treeNodeLabel(node *treeNode) string {
	if node.Module {
		return fmt.Sprintf("%s@%s [module]", node.ID, node.Version)
	}
	label := fmt.Sprintf("%s@%s", node.ID, node.Version)
	if node.Provider != "" {
		label += fmt.Sprintf(" (%s)", node.Provider)
	}
	return label
}

type treeNode struct {
	ID          string      `json:"id"`
	Version     string      `json:"version"`
	Provider    string      `json:"provider,omitempty"`
	Project     string      `json:"project,omitempty"`
	Artifact    string      `json:"artifact,omitempty"`
	Filename    string      `json:"filename,omitempty"`
	Environment string      `json:"environment"`
	Ecosystem   string      `json:"ecosystem"`
	Module      bool        `json:"module,omitzero"`
	Root        bool        `json:"root,omitzero"`
	Children    []*treeNode `json:"children,omitempty"`

	// shown marks a node the document reported earlier, so the human tree
	// prints it once instead of expanding the same subtree again.
	shown bool
}

// treeOutput is the complete machine-readable `tree` result.
type treeOutput struct {
	Roots    []*treeNode `json:"roots"`
	Warnings []string    `json:"warnings,omitempty"`
}

func treeDocument(
	graph *depgraph.Graph,
	warnings []string,
	maxDepth int,
) treeOutput {
	visited := make(map[string]bool)
	jsonRoots := make([]*treeNode, 0, len(graph.Roots))
	for _, root := range graph.Roots {
		jsonRoots = append(jsonRoots, buildJSONNode(root, visited, 0, maxDepth))
	}
	return treeOutput{
		Roots:    jsonRoots,
		Warnings: warnings,
	}
}

// buildJSONNode projects one graph node and its descendants. A positive
// maxDepth stops expansion at that depth, so a shallow human tree never
// allocates the paths below it.
func buildJSONNode(
	node depgraph.Node,
	visited map[string]bool,
	depth int,
	maxDepth int,
) *treeNode {
	t := treeNodeFrom(node)
	key := node.Key()
	if visited[key] {
		t.shown = true
		return t
	}
	visited[key] = true
	children := nodeChildren(node)
	if len(children) > 0 && (maxDepth <= 0 || depth < maxDepth) {
		t.Children = make([]*treeNode, 0, len(children))
		for _, child := range children {
			t.Children = append(
				t.Children,
				buildJSONNode(child, visited, depth+1, maxDepth),
			)
		}
	}
	delete(visited, key)
	return t
}

// treeNodeFrom projects one graph node onto the machine result.
func treeNodeFrom(node depgraph.Node) *treeNode {
	switch node := node.(type) {
	case *depgraph.ArtifactNode:
		provider := node.Provider.String()
		if node.Provider == catalog.ProviderUnspecified {
			provider = ""
		}
		return &treeNode{
			ID:          node.Coordinate(),
			Version:     node.Version,
			Provider:    provider,
			Project:     node.ProjectID,
			Filename:    node.Filename,
			Environment: string(node.Environment),
			Ecosystem:   node.Ecosystem.String(),
			Root:        node.Root,
		}
	case *depgraph.ModuleNode:
		return &treeNode{
			ID:          node.ID,
			Version:     node.Version,
			Artifact:    node.Artifact,
			Filename:    node.Filename,
			Environment: string(node.Environment),
			Ecosystem:   node.Ecosystem.String(),
			Module:      true,
		}
	}
	return &treeNode{}
}

func nodeChildren(node depgraph.Node) []depgraph.Node {
	switch node := node.(type) {
	case *depgraph.ArtifactNode:
		return node.Children
	case *depgraph.ModuleNode:
		return node.Children
	}
	return nil
}
