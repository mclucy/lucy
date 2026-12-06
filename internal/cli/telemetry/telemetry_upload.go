package telemetry

import (
	"context"

	"github.com/spf13/cobra"
)

// NewUploadCommand builds the hidden command a detached copy of the binary
// runs to drain the outbox.
func NewUploadCommand(upload func(context.Context) error) *cobra.Command {
	return &cobra.Command{
		Use:    "upload",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return upload(cmd.Context())
		},
	}
}
