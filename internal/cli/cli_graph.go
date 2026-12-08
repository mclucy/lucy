package cli

import (
	"github.com/mclucy/lucy/depgraph"
	"github.com/spf13/cobra"
)

// registerGraphCommand binds a command that reports the workspace package
// graph. Both tree and leaves load the same lock-backed graph, keep its
// warnings on the returned document, and render one result. The document
// builder sees the command and output, so a human view can bound its work
// while the machine document stays complete.
func registerGraphCommand[R any](
	contracts *JSONContracts,
	inv *Invocation,
	cmd *cobra.Command,
	document func(*cobra.Command, *Output, *depgraph.Graph, []string) R,
	text func(*cobra.Command, *Output, []string, R) error,
) *cobra.Command {
	return Command[R]{
		Cobra: cmd,
		Sink:  Query,
		Run: func(cmd *cobra.Command, output *Output, _ []string) (R, error) {
			var zero R
			graph, err := depgraph.Load(inv.Directory)
			if err != nil {
				return zero, err
			}
			if err := cmd.Context().Err(); err != nil {
				return zero, err
			}
			return document(cmd, output, graph, output.Warnings()), nil
		},
		Text: text,
	}.Register(contracts, inv)
}
