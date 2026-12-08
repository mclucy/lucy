//go:build e2e

package cmd

import (
	"strings"

	"github.com/mclucy/lucy/internal/cli"
)

// JSONInvocation identifies the canonical result contract for raw test arguments.
func JSONInvocation(args []string) (string, bool) {
	runner := NewRunner(args, RunnerOptions{})
	defer runner.Close()
	command := runner.invocationCommand()
	mode, _ := cli.JSONRequestFromArgs(command, args)
	return strings.TrimPrefix(command.CommandPath(), "lucy "), mode != cli.JSONNone && !runner.contracts.Ignores(command)
}
