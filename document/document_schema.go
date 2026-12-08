//go:build schemagen

package document

import "github.com/mclucy/lucy/internal/union"

func JSONUnions() []union.Definition {
	return []union.Definition{javaPolicies, packageBindings, filePolicies}
}
