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
	AddLongFlag(treeCmd)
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
	long, _ := cmd.Flags().GetBool(FlagLong)
	maxDepth, _ := cmd.Flags().GetInt(flagTreeDepthName)
	return output.Document(func(out io.Writer, _ style.Terminal) error {
		tree := treeRenderer{
			out:      out,
			theme:    &output.inv.Theme,
			long:     long,
			maxDepth: maxDepth,
			path:     make(map[*depgraph.ArtifactNode]bool),
		}
		return tree.write(result.graph.Roots, "", 0)
	})
}

type treeRenderer struct {
	out      io.Writer
	theme    *style.Theme
	long     bool
	maxDepth int
	path     map[*depgraph.ArtifactNode]bool
}

// Track only the current path so that shared dependencies appear under each
// package but a cycle never expands twice.
func (t *treeRenderer) write(artifacts []*depgraph.ArtifactNode, prefix string, depth int) error {
	for i, artifact := range artifacts {
		branch, indent := treeBranch(i == len(artifacts)-1)
		label := graphPackageLabel(t.theme, artifact)
		cycle := t.path[artifact]
		if cycle {
			label += " [shown above]"
		}
		if _, err := fmt.Fprintln(t.out, prefix+branch+label); err != nil {
			return err
		}
		if cycle || (t.maxDepth > 0 && depth >= t.maxDepth) {
			continue
		}
		if len(artifact.Dependencies) == 0 && (!t.long || len(artifact.Modules) == 0) {
			continue
		}
		childPrefix := prefix + indent
		if t.long {
			for j, module := range artifact.Modules {
				last := j == len(artifact.Modules)-1 && len(artifact.Dependencies) == 0
				branch, _ := treeBranch(last)
				detail := t.theme.Muted(module.Version + " [module]")
				if _, err := fmt.Fprintln(t.out, childPrefix+branch+module.ID, detail); err != nil {
					return err
				}
			}
		}
		if len(artifact.Dependencies) != 0 {
			t.path[artifact] = true
			if err := t.write(artifact.Dependencies, childPrefix, depth+1); err != nil {
				return err
			}
			delete(t.path, artifact)
		}
	}
	return nil
}

func treeBranch(last bool) (branch, indent string) {
	if last {
		return "└── ", "    "
	}
	return "├── ", "│   "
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
	path := make(map[*depgraph.ModuleNode]bool)
	jsonRoots := make([]*treeNode, 0, len(graph.Roots))
	for _, root := range graph.Roots {
		provider := root.Provider.String()
		if root.Provider == catalog.ProviderUnspecified {
			provider = ""
		}
		jsonRoots = append(jsonRoots, &treeNode{
			ID:          root.Coordinate(),
			Version:     root.Version,
			Provider:    provider,
			Project:     root.ProjectID,
			Filename:    root.Filename,
			Environment: string(root.Environment),
			Ecosystem:   root.Ecosystem.String(),
			Root:        root.Root,
			Children:    treeModules(root.Modules, path),
		})
	}
	return treeOutput{
		Roots:    jsonRoots,
		Warnings: warnings,
	}
}

// JSON follows each descriptor binding, including those within one artifact.
func treeModules(modules []*depgraph.ModuleNode, path map[*depgraph.ModuleNode]bool) []*treeNode {
	nodes := make([]*treeNode, len(modules))
	for i, module := range modules {
		artifact := module.Artifact
		nodes[i] = &treeNode{
			ID:          module.ID,
			Version:     module.Version,
			Artifact:    artifact.Coordinate(),
			Filename:    artifact.Filename,
			Environment: string(artifact.Environment),
			Ecosystem:   module.Ecosystem.String(),
			Module:      true,
		}
		if len(module.Requires) != 0 && !path[module] {
			path[module] = true
			nodes[i].Children = treeModules(module.Requires, path)
			delete(path, module)
		}
	}
	return nodes
}
