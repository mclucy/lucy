package version

import (
	"fmt"
	"strings"
)

// ErrAmbiguousVersion is returned when attempting to parse a non-exact
// version constant.
var ErrAmbiguousVersion = fmt.Errorf("attempting to parse an ambiguous version")

// dialectSpec is one row of the dialect table. Every dialect parses concrete
// values, parses ranges, and orders values through these functions.
type dialectSpec struct {
	// values is the dialect of the concrete versions parse returns. Quilt
	// constraints constrain Fabric versions.
	values     Dialect
	parse      func(Version) ResolvableVersion
	rangeParse func(string) (Expr, error)
	compare    func(ResolvableVersion, ResolvableVersion) (int, bool)
}

var dialectTable = map[Dialect]*dialectSpec{
	DialectFabric: {
		values:     DialectFabric,
		parse:      parseFabricVersion,
		rangeParse: fabricRange,
		compare:    compareFabricVersions,
	},
	DialectQuilt: {
		values:     DialectFabric,
		parse:      parseFabricVersion,
		rangeParse: quiltRange,
		compare:    compareFabricVersions,
	},
	DialectMCDR: {
		values:     DialectMCDR,
		parse:      parseConcreteMCDRVersion,
		rangeParse: parseMCDRConstraint,
		compare:    compareMCDRVersions,
	},
	DialectMaven: {
		values:     DialectMaven,
		parse:      parseMavenVersion,
		rangeParse: parseMavenRange,
		compare:    compareMavenVersions,
	},
	DialectMinecraft: {
		values:     DialectMinecraft,
		parse:      parseMinecraftVersion,
		rangeParse: parseMinecraftConstraint,
		compare:    compareMinecraftVersions,
	},
	DialectOpaque: {
		values:     DialectOpaque,
		parse:      parseOpaqueVersion,
		rangeParse: parseOpaqueConstraint,
		compare:    compareOpaqueVersions,
	},
}

// Engine parses, orders, and matches versions under one grammar.
type Engine struct {
	kind Dialect
	spec *dialectSpec
}

// NewEngine binds operations to a dialect identifier.
func NewEngine(kind Dialect) (Engine, error) {
	spec, ok := dialectTable[kind]
	if !ok {
		return Engine{}, fmt.Errorf("unsupported version dialect %q", kind)
	}
	return Engine{kind: kind, spec: spec}, nil
}

// ParseVersion parses a concrete version. It rejects selectors, versions
// containing wildcards, and input outside the dialect grammar.
func (d Engine) ParseVersion(raw Version) (ResolvableVersion, error) {
	switch raw {
	case Beta, Stable, None, Any, Unknown:
		return nil, fmt.Errorf("%w: %s", ErrAmbiguousVersion, raw)
	}

	if d.spec == nil {
		return nil, fmt.Errorf("unsupported version dialect %q", d.kind)
	}
	parsed := d.spec.parse(raw)
	if parsed == nil || !parsed.Validate() {
		return nil, fmt.Errorf(
			"invalid %s version %q",
			d.kind,
			raw,
		)
	}
	return parsed, nil
}

// ParseConstraint parses a version constraint. A nil expression with a nil
// error means the constraint accepts every version. Invalid input returns an
// error, never an unconstrained expression.
func (d Engine) ParseConstraint(raw string) (Expr, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "*" {
		return nil, nil
	}
	if d.spec == nil {
		return nil, fmt.Errorf("unsupported version dialect %q", d.kind)
	}
	return d.spec.rangeParse(raw)
}

// ParseConstraints parses each string as an alternative. One unconstrained
// alternative makes the whole expression unconstrained.
func (d Engine) ParseConstraints(raws []string) (Expr, error) {
	if len(raws) == 0 {
		return nil, nil
	}

	merged := make(Expr, 0, len(raws))
	for _, raw := range raws {
		expr, err := d.ParseConstraint(raw)
		if err != nil {
			return nil, err
		}
		if len(expr) == 0 {
			return nil, nil
		}
		merged = append(merged, expr...)
	}
	if len(merged) == 0 {
		return nil, nil
	}
	return merged, nil
}

// Compare orders two versions of this dialect. Different dialects are never
// comparable.
func (d Engine) Compare(
	left, right ResolvableVersion,
) (int, bool) {
	if d.spec == nil || left == nil || right == nil {
		return 0, false
	}
	if left.Dialect() != d.spec.values || right.Dialect() != d.spec.values {
		return 0, false
	}
	return d.spec.compare(left, right)
}

// Match reports whether a parsed version satisfies an expression of this
// dialect. A nil or empty expression accepts every version.
func (d Engine) Match(
	expr Expr,
	actual ResolvableVersion,
) bool {
	if len(expr) == 0 {
		return true
	}
	if d.spec == nil || actual == nil || actual.Dialect() != d.spec.values {
		return false
	}

	for _, conjunction := range expr {
		matched := true
		for _, term := range conjunction {
			if !d.matchTerm(term, actual) {
				matched = false
				break
			}
		}
		if matched {
			return true
		}
	}
	return false
}

// MatchText parses both sides and reports whether the version satisfies the
// constraint.
func (d Engine) MatchText(
	raw string,
	actual Version,
) (bool, error) {
	expr, err := d.ParseConstraint(raw)
	if err != nil {
		return false, err
	}
	if len(expr) == 0 {
		return true, nil
	}
	parsed, err := d.ParseVersion(actual)
	if err != nil {
		return false, err
	}
	return d.Match(expr, parsed), nil
}

func (d Engine) matchTerm(
	term SubExpr,
	actual ResolvableVersion,
) bool {
	if term.Operator == OpNever || term.Value == nil {
		return false
	}
	spec, ok := term.Operator.spec()
	if !ok {
		return false
	}
	if term.Value.Dialect() != d.spec.values {
		return false
	}

	if d.spec.values == DialectFabric {
		_, actualSemantic := actual.(*SemverVersion)
		_, boundSemantic := term.Value.(*SemverVersion)
		if !actualSemantic || !boundSemantic {
			return spec.matchUnordered(
				actual,
				term.Value,
				term.Operator.negated(),
			)
		}
	}

	comparison, comparable := d.spec.compare(actual, term.Value)
	if !comparable {
		// An incomparable operand makes the parsed predicate false, so its
		// complement is true.
		return term.Operator.negated()
	}
	matched := spec.holds(comparison)
	if term.Operator.negated() {
		return !matched
	}
	return matched
}

// matchUnordered applies Fabric Loader's rule for versions outside its semantic
// grammar: an inclusive predicate requires exact string equality, while an
// exclusive predicate never matches.
func (spec operatorSpec) matchUnordered(
	left, right ResolvableVersion,
	negated bool,
) bool {
	leftString, leftOK := left.(fmt.Stringer)
	rightString, rightOK := right.(fmt.Stringer)
	if !leftOK || !rightOK {
		return false
	}
	matched := spec.unordered(leftString.String() == rightString.String())
	if negated {
		return !matched
	}
	return matched
}

// ParseVersion parses a concrete version under dialect.
func ParseVersion(
	raw Version,
	dialect Dialect,
) (ResolvableVersion, error) {
	bound, err := NewEngine(dialect)
	if err != nil {
		return nil, err
	}
	return bound.ParseVersion(raw)
}

// ParseConstraint parses a constraint under dialect.
func ParseConstraint(
	raw string,
	dialect Dialect,
) (Expr, error) {
	bound, err := NewEngine(dialect)
	if err != nil {
		return nil, err
	}
	return bound.ParseConstraint(raw)
}

// ParseConstraints parses alternative constraints under dialect.
func ParseConstraints(
	raws []string,
	dialect Dialect,
) (Expr, error) {
	bound, err := NewEngine(dialect)
	if err != nil {
		return nil, err
	}
	return bound.ParseConstraints(raws)
}

// Compare orders two versions. Versions from different dialects are
// incomparable.
func Compare(left, right ResolvableVersion) (int, bool) {
	if left == nil || right == nil {
		return 0, false
	}
	bound, err := NewEngine(left.Dialect())
	if err != nil || left.Dialect() != right.Dialect() {
		return 0, false
	}
	return bound.Compare(left, right)
}

// Match reports whether actual satisfies raw under dialect.
func Match(
	raw string,
	actual Version,
	dialect Dialect,
) (bool, error) {
	bound, err := NewEngine(dialect)
	if err != nil {
		return false, err
	}
	return bound.MatchText(raw, actual)
}
