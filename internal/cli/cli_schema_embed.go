package cli

import (
	"encoding/json/jsontext"
	"errors"

	"github.com/spf13/cobra"
)

type contractTypes struct{}

func recordContract[R any](*JSONContracts, *cobra.Command) {}

func readSchema(string) (jsontext.Value, error) {
	return nil, errors.New("generated schema unavailable")
}
