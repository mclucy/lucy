package cli

import (
	"encoding/json/jsontext"
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"
)

// JSONContracts records output modes for one Cobra tree. Go type metadata is
// present only in the schema generator build.
type JSONContracts struct {
	contractTypes
	results map[*cobra.Command]struct{}
	ignored map[*cobra.Command]bool
	native  map[*cobra.Command]bool
}

func NewJSONContracts() *JSONContracts {
	return &JSONContracts{
		results: make(map[*cobra.Command]struct{}),
		ignored: make(map[*cobra.Command]bool),
		native:  make(map[*cobra.Command]bool),
	}
}

func RegisterResult[R any](contracts *JSONContracts, cmd *cobra.Command) {
	contracts.results[cmd] = struct{}{}
	recordContract[R](contracts, cmd)
}

func (c *JSONContracts) Ignore(cmd *cobra.Command) { c.ignored[cmd] = true }

func (c *JSONContracts) Native(cmd *cobra.Command) { c.native[cmd] = true }

func (c *JSONContracts) Ignores(cmd *cobra.Command) bool {
	for current := cmd; current != nil; current = current.Parent() {
		if c.ignored[current] {
			return true
		}
	}
	return false
}

func (c *JSONContracts) IsNative(cmd *cobra.Command) bool { return c.native[cmd] }

func (c *JSONContracts) Supports(cmd *cobra.Command) bool {
	_, registered := c.results[cmd]
	return registered || c.IsNative(cmd)
}

func (c *JSONContracts) Paths(root *cobra.Command) []string {
	paths := make([]string, 0)
	for cmd := range c.results {
		for ancestor := cmd; ancestor != nil; ancestor = ancestor.Parent() {
			if ancestor == root {
				paths = append(paths, contractPath(cmd))
				break
			}
		}
	}
	slices.Sort(paths)
	return paths
}

func contractPath(cmd *cobra.Command) string {
	return strings.TrimPrefix(cmd.CommandPath(), cmd.Root().Name()+" ")
}

func SchemaFilename(path string) string {
	return strings.ReplaceAll(path, " ", "-") + ".json"
}

func (c *JSONContracts) Schema(cmd *cobra.Command) (jsontext.Value, error) {
	if _, ok := c.results[cmd]; !ok {
		return nil, fmt.Errorf("%s does not provide a JSON result schema", cmd.CommandPath())
	}
	return readSchema(SchemaFilename(contractPath(cmd)))
}
