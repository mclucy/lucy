package version

import "encoding/json/jsontext"

// StringVersion is a version outside the semantic grammar. Fabric Loader
// compares it as a plain string; the opaque dialect uses it for identifiers.
type StringVersion struct {
	dialect  Dialect
	original string
}

func (v *StringVersion) Dialect() Dialect {
	if v == nil {
		return DialectUnknown
	}
	return v.dialect
}

// compareOpaqueVersions treats identifiers as unordered: only identical
// identifiers are comparable.
func compareOpaqueVersions(left, right ResolvableVersion) (int, bool) {
	leftVersion, leftOK := left.(*StringVersion)
	rightVersion, rightOK := right.(*StringVersion)
	if !leftOK || !rightOK || leftVersion == nil || rightVersion == nil {
		return 0, false
	}
	if leftVersion.original != rightVersion.original {
		return 0, false
	}
	return 0, true
}

func (v *StringVersion) Validate() bool {
	return v != nil && v.original != ""
}

func (v *StringVersion) String() string {
	if v == nil {
		return ""
	}
	return v.original
}

// MarshalJSONTo renders the version verbatim for the same reason as
// SemverVersion.
func (v *StringVersion) MarshalJSONTo(enc *jsontext.Encoder) error {
	return enc.WriteToken(jsontext.String(v.String()))
}
