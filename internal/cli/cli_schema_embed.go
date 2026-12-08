//go:build !schemagen

package cli

import (
	"embed"
	"encoding/json/jsontext"

	"github.com/spf13/cobra"
)

//go:embed schema/*.json
var schemaFiles embed.FS

type contractTypes struct{}

func recordContract[R any](*JSONContracts, *cobra.Command) {}

func readSchema(name string) (jsontext.Value, error) {
	return schemaFiles.ReadFile("schema/" + name)
}
