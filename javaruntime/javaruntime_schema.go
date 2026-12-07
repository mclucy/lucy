//go:build schemagen

package javaruntime

import "github.com/mclucy/lucy/internal/union"

func JSONUnions() []union.Definition {
	return []union.Definition{
		union.New([]union.Variant[Check]{
			{Kind: "configured", Zero: Configured{}},
			{Kind: "installed", Zero: Installed{}},
			{Kind: "unavailable", Zero: Unavailable{}},
		}...),
		union.New([]union.Variant[Constraint]{
			{Kind: "advisory", Zero: Advisory{}},
			{Kind: "pin", Zero: Pin{}},
			{Kind: "incompatible", Zero: Incompatible{}},
			{Kind: "package", Zero: Package{}},
		}...),
	}
}
