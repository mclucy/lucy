package cli

import (
	"fmt"
	"io"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/depgraph"
	"github.com/mclucy/lucy/internal/cli/help"
	"github.com/mclucy/lucy/terminal/style"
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
			_ *cobra.Command,
			output *Output,
			graph *depgraph.Graph,
			warnings []string,
		) treeOutput {
			if !output.JSON() {
				// The human tree streams from the graph, so its default
				// unlimited depth keeps no path occurrence in memory.
				return treeOutput{graph: graph, Warnings: warnings}
			}
			return treeDocument(graph, warnings)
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
	maxDepth, _ := cmd.Flags().GetInt(flagTreeDepthName)
	if result.graph == nil {
		return nil
	}
	return output.Document(func(out io.Writer, _ style.Terminal) error {
		roots := result.graph.Roots
		for i, root := range roots {
			writeGraphNode(
				out,
				root,
				i == len(roots)-1,
				"",
				make(map[string]bool),
				maxDepth,
				0,
			)
		}
		return nil
	})
}

// writeGraphNode renders one graph node as the human tree. Traversal keeps one
// visited map per root, so memory follows the rendered depth rather than the
// number of distinct paths through a shared dependency.
func writeGraphNode(
	w io.Writer,
	node depgraph.Node,
	isLast bool,
	prefix string,
	visited map[string]bool,
	maxDepth int,
	depth int,
) {
	branch := "├── "
	if isLast {
		branch = "└── "
	}
	label := treeNodeLabel(treeNodeFrom(node))
	key := node.Key()
	if visited[key] {
		fmt.Fprintf(w, "%s%s%s [shown above]\n", prefix, branch, label)
		return
	}
	fmt.Fprintf(w, "%s%s%s\n", prefix, branch, label)
	if maxDepth > 0 && depth >= maxDepth {
		return
	}
	visited[key] = true
	childPrefix := prefix + "│   "
	if isLast {
		childPrefix = prefix + "    "
	}
	children := nodeChildren(node)
	for i, child := range children {
		writeGraphNode(
			w,
			child,
			i == len(children)-1,
			childPrefix,
			visited,
			maxDepth,
			depth+1,
		)
	}
	delete(visited, key)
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

	// shown marks a node whose subtree the document already expanded earlier
	// in the same path. It is not encoded; an omitted child list states it.
	shown bool
}

// treeOutput is the complete machine-readable `tree` result. The human view
// keeps the loaded graph instead of the projected document, because the
// document repeats every shared dependency once per path.
type treeOutput struct {
	Roots    []*treeNode `json:"roots"`
	Warnings []string    `json:"warnings,omitempty"`

	graph *depgraph.Graph
}

func treeDocument(
	graph *depgraph.Graph,
	warnings []string,
) treeOutput {
	visited := make(map[string]bool)
	jsonRoots := make([]*treeNode, 0, len(graph.Roots))
	for _, root := range graph.Roots {
		jsonRoots = append(jsonRoots, buildJSONNode(root, visited))
	}
	return treeOutput{
		Roots:    jsonRoots,
		Warnings: warnings,
	}
}

// buildJSONNode projects one graph node and its descendants. The machine
// document is the complete graph.
func buildJSONNode(
	node depgraph.Node,
	visited map[string]bool,
) *treeNode {
	t := treeNodeFrom(node)
	key := node.Key()
	if visited[key] {
		t.shown = true
		return t
	}
	visited[key] = true
	children := nodeChildren(node)
	if len(children) > 0 {
		t.Children = make([]*treeNode, 0, len(children))
		for _, child := range children {
			t.Children = append(
				t.Children,
				buildJSONNode(child, visited),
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
