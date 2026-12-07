package catalog

import (
	"strings"

	"github.com/mclucy/lucy/version"
)

type DependencyRole string

const (
	DependencyUnknown        DependencyRole = ""
	DependencyRequired       DependencyRole = "required"
	DependencyOptional       DependencyRole = "optional"
	DependencyRecommended    DependencyRole = "recommended"
	DependencySuggested      DependencyRole = "suggested"
	DependencyConflict       DependencyRole = "conflict"
	DependencyIncompatible   DependencyRole = "incompatible"
	DependencyEmbedded       DependencyRole = "embedded"
	DependencyServerProvided DependencyRole = "server-provided"
	DependencyPython         DependencyRole = "python"
)

func ParseDependencyRole(s string) DependencyRole {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "required", "mandatory":
		return DependencyRequired
	case "optional":
		return DependencyOptional
	case "recommended", "recommends":
		return DependencyRecommended
	case "suggested", "suggests":
		return DependencySuggested
	case "conflict", "conflicts", "discouraged":
		return DependencyConflict
	case "incompatible", "breaks":
		return DependencyIncompatible
	case "embedded":
		return DependencyEmbedded
	case "server-provided":
		return DependencyServerProvided
	case "python":
		return DependencyPython
	default:
		return DependencyUnknown
	}
}

// Constraint carries the selector, so Ref.Version is empty.
//
// Role records the relation a descriptor declares and may also record where a
// dependency is satisfied. Delivery records where a dependency is satisfied
// when the role only names the relation, such as an incompatible dependency
// the server provides, so neither fact replaces the other. Mandatory keeps the
// requirement strength the descriptor declared, so a recommended dependency
// that the server provides stays optional.
type Dependency struct {
	Ref        VersionedRef   `json:"ref" yaml:"ref"`
	Constraint version.Expr   `json:"constraint,omitempty" yaml:"constraint,omitempty"`
	Role       DependencyRole `json:"role" yaml:"role"`
	Delivery   DependencyRole `json:"delivery,omitempty" yaml:"delivery,omitempty"`
	Mandatory  bool           `json:"mandatory,omitempty" yaml:"mandatory,omitempty"`
}
