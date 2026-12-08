package cli

import (
	"fmt"

	"github.com/mclucy/lucy/internal/cli/help"
	"github.com/spf13/cobra"
)

// deinitDocument is the machine-readable outcome of one deinitialization.
type deinitDocument struct {
	Removed   []string `json:"removed"`
	Displaced string   `json:"displaced,omitempty"`
	Warnings  []string `json:"warnings,omitempty"`
}

func NewDeinitCommand(contracts *JSONContracts, inv *Invocation, apps AppProvider) *cobra.Command {
	deinitCmd := &cobra.Command{
		Use:   "deinit",
		Short: help.DeinitShort,
		Long:  help.DeinitLong,
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return actionDeinit(cmd, inv, apps)
		},
	}
	RegisterResult[deinitDocument](contracts, deinitCmd)
	return deinitCmd
}

func actionDeinit(cmd *cobra.Command, inv *Invocation, apps AppProvider) error {
	output := NewOutput(cmd, inv, Operation)
	machine, err := apps()
	if err != nil {
		return err
	}
	result, err := machine.Operations.Deinitialize(inv.Directory)
	if err != nil {
		return err
	}
	for _, warning := range result.Warnings {
		output.Warn(warning)
	}
	document := deinitDocument{
		Removed:   result.Removed,
		Displaced: result.Displaced,
		Warnings:  output.Warnings(),
	}
	if output.JSON() {
		return output.WriteJSON(document)
	}
	out := output.Human()
	for _, name := range result.Removed {
		if _, err := fmt.Fprintf(out, "removed %s\n", name); err != nil {
			return err
		}
	}
	if result.Displaced != "" {
		if _, err := fmt.Fprintf(out, "kept displaced files in %s/\n", result.Displaced); err != nil {
			return err
		}
	}
	_, err = fmt.Fprintln(out, "Lucy no longer manages this server")
	return err
}
