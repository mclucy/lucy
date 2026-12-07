//go:build schemagen

package cmd

import "reflect"

func (r *Runner) SchemaResultTypes() map[string][]reflect.Type {
	return r.contracts.ResultTypes()
}
