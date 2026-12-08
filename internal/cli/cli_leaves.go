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

func NewLeavesCommand(
	contracts *JSONContracts,
	inv *Invocation,
	_ AppProvider,
) *cobra.Command {
	leavesCmd := &cobra.Command{
		Use:   "leaves",
		Short: help.LeavesShort,
		Args:  cobra.NoArgs,
	}
	return registerGraphCommand(
		contracts,
		inv,
		leavesCmd,
		func(
			_ *cobra.Command,
			_ *Output,
			graph *depgraph.Graph,
			warnings []string,
		) leavesOutput {
			return leavesDocument(graph, warnings)
		},
		renderLeavesResult,
	)
}

func renderLeavesResult(
	_ *cobra.Command,
	output *Output,
	_ []string,
	result leavesOutput,
) error {
	return output.Document(func(out io.Writer, _ style.Terminal) error {
		if len(result.Leaves) == 0 {
			_, err := fmt.Fprintln(out, "No leaf packages found")
			return err
		}
		for _, leaf := range result.Leaves {
			label := leaf.ID + "@" + leaf.Version
			if leaf.Provider != catalog.ProviderUnspecified.String() {
				label += " (" + leaf.Provider + ")"
			}
			fmt.Fprintln(out, label)
		}
		return nil
	})
}

type leafNode struct {
	ID          string `json:"id"`
	Version     string `json:"version"`
	Provider    string `json:"provider,omitempty"`
	Project     string `json:"project,omitempty"`
	Filename    string `json:"filename,omitempty"`
	Environment string `json:"environment"`
	Ecosystem   string `json:"ecosystem"`
}

// leavesOutput is the complete machine-readable `leaves` result.
type leavesOutput struct {
	Leaves   []leafNode `json:"leaves"`
	Warnings []string   `json:"warnings,omitempty"`
}

func leavesDocument(graph *depgraph.Graph, warnings []string) leavesOutput {
	leaves := graph.Leaves()
	jsonLeaves := make([]leafNode, 0, len(leaves))
	for _, leaf := range leaves {
		jsonLeaves = append(
			jsonLeaves, leafNode{
				ID:          leaf.Coordinate(),
				Version:     leaf.Version,
				Provider:    leaf.Provider.String(),
				Project:     leaf.ProjectID,
				Filename:    leaf.Filename,
				Environment: string(leaf.Environment),
				Ecosystem:   leaf.Ecosystem.String(),
			},
		)
	}

	return leavesOutput{
		Leaves:   jsonLeaves,
		Warnings: warnings,
	}
}
