package cli

import (
	"fmt"
	"io"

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
		RunE: func(cmd *cobra.Command, args []string) error {
			return actionLeaves(cmd, inv, args)
		},
	}
	RegisterResult[leavesOutput](contracts, leavesCmd)
	return leavesCmd
}

func actionLeaves(
	cmd *cobra.Command,
	inv *Invocation,
	_ []string,
) error {
	ctx := cmd.Context()
	output := NewOutput(cmd, inv, Query)
	graph, err := depgraph.Load(inv.Directory)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	if output.JSON() {
		return output.WriteJSON(leavesDocument(graph, output.Warnings()))
	}

	return output.Document(func(out io.Writer, _ style.Terminal) error {
		leaves := graph.Leaves()
		if len(leaves) == 0 {
			fmt.Fprintln(out, "No leaf packages found")
		} else {
			for _, leaf := range leaves {
				fmt.Fprintln(out, nodeLabel(leaf))
			}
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
