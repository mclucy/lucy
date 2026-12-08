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

func NewDeinitCommand(
	contracts *JSONContracts,
	inv *Invocation,
	apps AppProvider,
) *cobra.Command {
	return (Command[deinitDocument]{
		Cobra: &cobra.Command{
			Use:   "deinit",
			Short: help.DeinitShort,
			Long:  help.DeinitLong,
			Args:  cobra.NoArgs,
		},
		Sink: Operation,
		Run: func(cmd *cobra.Command, out *Output, args []string) (deinitDocument, error) {
			return actionDeinit(cmd, out, inv, apps, args)
		},
		Text: renderDeinitResult,
	}).Register(contracts, inv)
}

func actionDeinit(
	cmd *cobra.Command,
	out *Output,
	inv *Invocation,
	apps AppProvider,
	_ []string,
) (deinitDocument, error) {
	machine, err := apps()
	if err != nil {
		return deinitDocument{}, err
	}
	result, err := machine.Operations.Deinitialize(inv.Directory)
	if err != nil {
		return deinitDocument{}, err
	}
	for _, warning := range result.Warnings {
		out.Warn(warning)
	}
	return deinitDocument{
		Removed:   result.Removed,
		Displaced: result.Displaced,
		Warnings:  out.Warnings(),
	}, nil
}

func renderDeinitResult(
	_ *cobra.Command,
	out *Output,
	_ []string,
	result deinitDocument,
) error {
	writer := out.Human()
	for _, name := range result.Removed {
		if _, err := fmt.Fprintf(writer, "removed %s\n", name); err != nil {
			return err
		}
	}
	if result.Displaced != "" {
		if _, err := fmt.Fprintf(writer, "kept displaced files in %s/\n", result.Displaced); err != nil {
			return err
		}
	}
	_, err := fmt.Fprintln(writer, "Lucy no longer manages this server")
	return err
}
