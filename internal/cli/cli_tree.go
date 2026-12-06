package cli

import (
	"fmt"
	"io"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/depgraph"
	"github.com/mclucy/lucy/internal/cli/help"
	"github.com/mclucy/lucy/server"
	"github.com/mclucy/lucy/terminal/style"
	"github.com/spf13/cobra"
)

var treeJSON JSONResult[treeOutput]

func NewTreeCommand(
	contracts *JSONContracts,
	inv *Invocation,
	_ *Dependencies,
) *cobra.Command {
	treeCmd := &cobra.Command{
		Use:   "tree",
		Short: help.TreeShort,
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return actionTree(cmd, inv, args)
		},
	}
	treeJSON.Bind(contracts, treeCmd)
	treeCmd.Flags().Int(
		"depth",
		0,
		"Limit dependency tree depth (0 = unlimited)",
	)
	return treeCmd
}

func actionTree(
	cmd *cobra.Command,
	inv *Invocation,
	_ []string,
) error {
	ctx, stop := CommandContext(cmd)
	defer stop()
	output := NewQueryOutput(cmd, inv)
	graph, err := depgraph.Load(inv.Directory)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	if output.JSON() {
		return treeJSON.Write(output, treeDocument(graph, output.Warnings()))
	}

	maxDepth, _ := cmd.Flags().GetInt("depth")
	return output.Document(func(out io.Writer, _ style.Terminal) error {
		for i, root := range graph.Roots {
			printTree(out, root, 0, i == len(graph.Roots)-1, "", make(map[string]bool), maxDepth)
		}
		return nil
	})
}

// nodeLabel renders one graph node. Node identity is always an explicit
// artifact coordinate or a native module ID; nothing is re-derived by
// parsing the label.
func nodeLabel(node depgraph.Node) string {
	switch node := node.(type) {
	case *depgraph.ArtifactNode:
		label := fmt.Sprintf("%s@%s", node.Coordinate(), node.Version)
		if node.Provider != catalog.ProviderUnspecified {
			label += fmt.Sprintf(" (%s)", node.Provider)
		}
		return label
	case *depgraph.ModuleNode:
		return fmt.Sprintf("%s@%s [module]", node.ID, node.Version)
	}
	return node.Identifier()
}

func printTree(
	w io.Writer,
	node depgraph.Node,
	depth int,
	isLast bool,
	prefix string,
	visited map[string]bool,
	maxDepth int,
) {
	branch := "├── "
	if isLast {
		branch = "└── "
	}

	label := nodeLabel(node)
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
		printTree(w, child, depth+1, i == len(children)-1, childPrefix, visited, maxDepth)
	}

	delete(visited, key)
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
}

// treeOutput is the complete machine-readable `tree` result.
type treeOutput struct {
	Roots    []*treeNode `json:"roots"`
	Warnings []string    `json:"warnings,omitempty"`
}

func treeDocument(graph *depgraph.Graph, warnings []string) treeOutput {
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

func buildJSONNode(node depgraph.Node, visited map[string]bool) *treeNode {
	t := &treeNode{
		Filename:    nodeFilename(node),
		Environment: string(nodeEnvironment(node)),
		Ecosystem:   nodeEcosystem(node).String(),
	}
	switch node := node.(type) {
	case *depgraph.ArtifactNode:
		t.ID = node.Coordinate()
		t.Version = node.Version
		t.Provider = node.Provider.String()
		if node.Provider == catalog.ProviderUnspecified {
			t.Provider = ""
		}
		t.Project = node.ProjectID
		t.Root = node.Root
	case *depgraph.ModuleNode:
		t.ID = node.ID
		t.Version = node.Version
		t.Artifact = node.Artifact
		t.Module = true
	}

	key := node.Key()
	if visited[key] {
		return t
	}
	visited[key] = true
	children := nodeChildren(node)
	if len(children) > 0 {
		t.Children = make([]*treeNode, 0, len(children))
		for _, child := range children {
			t.Children = append(t.Children, buildJSONNode(child, visited))
		}
	}
	delete(visited, key)
	return t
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

func nodeFilename(node depgraph.Node) string {
	switch node := node.(type) {
	case *depgraph.ArtifactNode:
		return node.Filename
	case *depgraph.ModuleNode:
		return node.Filename
	}
	return ""
}

func nodeEnvironment(node depgraph.Node) server.Environment {
	switch node := node.(type) {
	case *depgraph.ArtifactNode:
		return node.Environment
	case *depgraph.ModuleNode:
		return node.Environment
	}
	return ""
}

func nodeEcosystem(node depgraph.Node) catalog.Ecosystem {
	switch node := node.(type) {
	case *depgraph.ArtifactNode:
		return node.Ecosystem
	case *depgraph.ModuleNode:
		return node.Ecosystem
	}
	return catalog.EcosystemUnspecified
}
