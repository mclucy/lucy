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
	return registerGraphCommand(contracts, inv,
		&cobra.Command{Use: "leaves", Short: help.LeavesShort, Args: cobra.NoArgs},
		leavesDocument, renderLeavesResult)
}

func renderLeavesResult(
	_ *cobra.Command,
	output *Output,
	_ []string,
	result leavesOutput,
) error {
	return output.Document(func(out io.Writer, _ style.Terminal) error {
		if len(result.artifacts) == 0 {
			_, err := fmt.Fprintln(out, "No leaf packages found")
			return err
		}
		for _, leaf := range result.artifacts {
			if _, err := fmt.Fprintln(out, graphPackageLabel(&output.inv.Theme, leaf)); err != nil {
				return err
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

	artifacts []*depgraph.ArtifactNode
}

func leavesDocument(_ *cobra.Command, output *Output, graph *depgraph.Graph, warnings []string) leavesOutput {
	leaves := graph.Leaves()
	if !output.JSON() {
		return leavesOutput{artifacts: leaves, Warnings: warnings}
	}
	jsonLeaves := make([]leafNode, 0, len(leaves))
	for _, leaf := range leaves {
		jsonLeaves = append(jsonLeaves, leafNode{
			ID:          leaf.Coordinate(),
			Version:     leaf.Version,
			Provider:    leaf.Provider.String(),
			Project:     leaf.ProjectID,
			Filename:    leaf.Filename,
			Environment: string(leaf.Environment),
			Ecosystem:   leaf.Ecosystem.String(),
		})
	}
	return leavesOutput{Leaves: jsonLeaves, Warnings: warnings}
}
