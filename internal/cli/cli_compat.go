package cli

// Temporary bridge for commands that the typed output pipeline has not
// converted yet. Remove once every command returns through Command[R].

import (
	"github.com/mclucy/lucy/install"
	"github.com/spf13/cobra"
)

type JSONResult[T any] struct{}

func (JSONResult[T]) Bind(contracts *JSONContracts, cmd *cobra.Command) {
	RegisterResult[T](contracts, cmd)
}

func (JSONResult[T]) Write(output *Output, value T) error {
	return output.writeJSON(output.cmd.OutOrStdout(), value)
}

func NewQueryOutput(cmd *cobra.Command, inv *Invocation) *Output {
	return NewOutput(cmd, inv, Query)
}

func NewOperationOutput(cmd *cobra.Command, inv *Invocation) *Output {
	return NewOutput(cmd, inv, Operation)
}

type installResultJSON struct{}

func (installResultJSON) Bind(contracts *JSONContracts, cmd *cobra.Command) {
	RegisterResult[*install.Result](contracts, cmd)
}

func (installResultJSON) Write(output *Output, value *install.Result) error {
	return output.writeJSON(output.cmd.OutOrStdout(), value)
}

var installJSON installResultJSON

func JSONFlagsPresent(args []string) bool {
	for _, arg := range args {
		if arg == "--" {
			break
		}
		if arg == "--json" ||
			hasPrefix(arg, "--json=") ||
			arg == "--json-compact" ||
			hasPrefix(arg, "--json-compact=") {
			return true
		}
	}
	return false
}

func JSONModeFromArgs(cmd *cobra.Command, args []string) JSONRendering {
	mode, _ := JSONRequestFromArgs(cmd, args)
	return mode
}

func IsFrameworkUsageError(err error) bool {
	return ClassifyUsage(err) == FrameworkUsage
}

func hasPrefix(value, prefix string) bool {
	return len(value) >= len(prefix) && value[:len(prefix)] == prefix
}
