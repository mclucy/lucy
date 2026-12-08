package version

import (
	"encoding/json/jsontext"
	"fmt"
	"strings"
)

// stringVersion is a version outside the semantic grammar. Fabric Loader
// compares it as a plain string; the opaque dialect uses it for identifiers.
type stringVersion struct {
	dialect  Dialect
	original string
}

func (v *stringVersion) Dialect() Dialect {
	if v == nil {
		return DialectUnknown
	}
	return v.dialect
}

// compareOpaqueVersions treats identifiers as unordered: only identical
// identifiers are comparable.
func compareOpaqueVersions(left, right ResolvableVersion) (int, bool) {
	leftVersion, leftOK := left.(*stringVersion)
	rightVersion, rightOK := right.(*stringVersion)
	if !leftOK || !rightOK || leftVersion == nil || rightVersion == nil {
		return 0, false
	}
	if leftVersion.original != rightVersion.original {
		return 0, false
	}
	return 0, true
}

func (v *stringVersion) Validate() bool {
	return v != nil && v.original != ""
}

func (v *stringVersion) String() string {
	if v == nil {
		return ""
	}
	return v.original
}

// MarshalJSONTo renders the version verbatim for the same reason as
// SemverVersion.
func (v *stringVersion) MarshalJSONTo(enc *jsontext.Encoder) error {
	return enc.WriteToken(jsontext.String(v.String()))
}

// parseOpaqueVersion accepts any non-empty identifier.
func parseOpaqueVersion(raw Version) ResolvableVersion {
	text := string(raw)
	if strings.TrimSpace(text) == "" {
		return nil
	}
	return &stringVersion{dialect: DialectOpaque, original: text}
}

// parseOpaqueConstraint accepts an unconstrained expression or an exact
// identifier. Descriptors with an opaque version grammar define no range
// operators.
func parseOpaqueConstraint(raw string) (Expr, error) {
	text := strings.TrimSpace(raw)
	if text == "" || text == "*" {
		return nil, nil
	}
	if strings.ContainsAny(text, " \t\r\n|") {
		return nil, fmt.Errorf("opaque constraint %q must be an exact version", raw)
	}
	switch text[0] {
	case '<', '>', '=', '!', '^', '~':
		return nil, fmt.Errorf("opaque constraint %q must be an exact version", raw)
	}
	parsed := parseOpaqueVersion(Version(text))
	if parsed == nil {
		return nil, fmt.Errorf("invalid opaque version %q", raw)
	}
	return Expr{{{Value: parsed, Operator: OpEq}}}, nil
}
