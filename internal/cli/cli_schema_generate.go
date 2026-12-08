//go:build schemagen

package cli

import (
	"encoding/json/jsontext"
	"io/fs"
	"reflect"
	"slices"

	"github.com/mclucy/lucy/cache"
	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/install"
	"github.com/mclucy/lucy/internal/union"
	"github.com/mclucy/lucy/javaruntime"
	"github.com/mclucy/lucy/operation"
	"github.com/spf13/cobra"
)

type contractTypes struct {
	types map[*cobra.Command][]reflect.Type
}

func recordContract[R any](contracts *JSONContracts, cmd *cobra.Command) {
	if contracts.types == nil {
		contracts.types = make(map[*cobra.Command][]reflect.Type)
	}
	typ := reflect.TypeFor[R]()
	if !slices.Contains(contracts.types[cmd], typ) {
		contracts.types[cmd] = append(contracts.types[cmd], typ)
	}
}

func (c *JSONContracts) ResultTypes() map[string][]reflect.Type {
	results := make(map[string][]reflect.Type, len(c.types)+1)
	for cmd, ts := range c.types {
		results[contractPath(cmd)] = ts
	}
	results["_error"] = []reflect.Type{reflect.TypeFor[Failure]()}
	return results
}

func SchemaUnions() []union.Definition {
	tables := append(install.ResultUnions(), configValues, failureVariants, cache.IntegrityUnion())
	tables = append(tables, upgradeOutcomes, statusSources)
	tables = append(tables, document.JSONUnions()...)
	tables = append(tables, javaruntime.JSONUnions()...)
	return append(tables, operation.ResultUnions()...)
}

func readSchema(string) (jsontext.Value, error) { return nil, fs.ErrNotExist }
