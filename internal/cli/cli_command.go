package cli

import (
	"encoding/json/v2"

	"github.com/spf13/cobra"
)

// Command ties a Cobra command's path, result, and text renderer together.
// The same R goes to the wire encoder and the schema generator.
type Command[R any] struct {
	Cobra      *cobra.Command
	Sink       Sink
	Run        func(*cobra.Command, *Output, []string) (R, error)
	Text       func(*cobra.Command, *Output, []string, R) error
	Marshalers *json.Marshalers
}

func (spec Command[R]) Register(contracts *JSONContracts, inv *Invocation) *cobra.Command {
	cmd := spec.Cobra
	RegisterResult[R](contracts, cmd)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		output := NewOutput(cmd, inv, spec.Sink)
		defer output.Close()
		result, err := spec.Run(cmd, output, args)
		if err != nil {
			return err
		}
		return output.Render(&result, spec.Marshalers, func() error {
			return spec.Text(cmd, output, args, result)
		})
	}
	return cmd
}

// leaf binds one command to its action and text renderer.
func leaf[R any](
	contracts *JSONContracts,
	inv *Invocation,
	cmd *cobra.Command,
	sink Sink,
	run func(*cobra.Command, *Output, []string) (R, error),
	text func(*cobra.Command, *Output, []string, R) error,
) *cobra.Command {
	return Command[R]{Cobra: cmd, Sink: sink, Run: run, Text: text}.Register(contracts, inv)
}
