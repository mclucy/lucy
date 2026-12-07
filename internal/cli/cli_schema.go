package cli

import (
	"encoding/json/jsontext"
	"fmt"
	"strings"

	"github.com/mclucy/lucy/terminal/report"
	"github.com/spf13/cobra"
)

func NewSchemaCommand(
	contracts *JSONContracts,
	inv *Invocation,
) *cobra.Command {
	cmd := &cobra.Command{
		Use:    "schema [COMMAND...]",
		Short:  "Describe a command's JSON result",
		Hidden: true,
		Args:   cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			output := NewOutput(cmd, inv, Query)
			if !output.JSON() {
				output.SetJSONRendering(JSONPretty)
			}
			failure, _ := cmd.Flags().GetBool("error")
			if failure {
				if len(args) != 0 {
					return &report.Detail{
						Title: "--error describes shared failures and does not accept a command path",
						Code:  CodeInvalidInvocation,
						Hint:  "Run lucy schema --error without a command path.",
					}
				}
				schema, err := readSchema(SchemaFilename("_error"))
				if err != nil {
					return err
				}
				return output.WriteJSON(schema)
			}
			target := cmd.Root()
			if len(args) != 0 {
				found, remaining, err := cmd.Root().Find(args)
				if err != nil || len(remaining) != 0 {
					return &report.Detail{
						Title: fmt.Sprintf("unknown command path %q", strings.Join(args, " ")),
						Code:  CodeInvalidInvocation,
						Hint:  "Run lucy schema to list supported command paths.",
					}
				}
				target = found
			}
			if _, registered := contracts.results[target]; !registered {
				paths := contracts.Paths(target)
				if target == cmd.Root() || len(paths) != 0 {
					return output.WriteJSON(paths)
				}
				return &report.Detail{
					Title: fmt.Sprintf("%s does not provide a JSON result schema", target.CommandPath()),
					Code:  "usage.unsupported_output",
					Hint:  "Run lucy schema to list supported command paths.",
				}
			}
			schema, err := contracts.Schema(target)
			if err != nil {
				return err
			}
			return output.WriteJSON(schema)
		},
	}
	cmd.Flags().Bool("error", false, "Describe the shared JSON failure document on stderr")
	RegisterResult[jsontext.Value](contracts, cmd)
	RegisterResult[[]string](contracts, cmd)
	contracts.Native(cmd)
	return cmd
}
