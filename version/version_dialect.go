package version

import (
	"fmt"
	"strings"
)

// ErrAmbiguousVersion is returned for a selector that is not a concrete
// version.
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
		parse:      parseConcreteMavenVersion,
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
		return nil, fmt.Errorf("invalid %s version %q", d.kind, raw)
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

// Compare orders two versions of this dialect. Different dialects are never
// comparable.
func (d Engine) Compare(left, right ResolvableVersion) (int, bool) {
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
func (d Engine) Match(expr Expr, actual ResolvableVersion) bool {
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

func (d Engine) matchTerm(term SubExpr, actual ResolvableVersion) bool {
	op := term.Operator
	if op == OpNever || term.Value == nil {
		return false
	}
	if !op.valid() || term.Value.Dialect() != d.spec.values {
		return false
	}
	if d.spec.values == DialectFabric {
		_, actualSemantic := actual.(*SemverVersion)
		_, boundSemantic := term.Value.(*SemverVersion)
		if !actualSemantic || !boundSemantic {
			return matchUnordered(op, actual, term.Value)
		}
	}
	comparison, comparable := d.spec.compare(actual, term.Value)
	if !comparable {
		// An incomparable operand makes the parsed predicate false, so its
		// complement is true.
		return op.negated()
	}
	return op.holds(comparison) != op.negated()
}

// matchUnordered applies Fabric Loader's rule for versions outside its semantic
// grammar: an inclusive predicate requires exact string equality, while an
// exclusive predicate never matches.
func matchUnordered(op Operator, left, right ResolvableVersion) bool {
	leftString, leftOK := left.(fmt.Stringer)
	rightString, rightOK := right.(fmt.Stringer)
	if !leftOK || !rightOK {
		return false
	}
	return op.unordered(leftString.String() == rightString.String()) != op.negated()
}

// ParseVersion parses a concrete version under dialect.
func ParseVersion(raw Version, dialect Dialect) (ResolvableVersion, error) {
	bound, err := NewEngine(dialect)
	if err != nil {
		return nil, err
	}
	return bound.ParseVersion(raw)
}

// ParseConstraint parses a constraint under dialect.
func ParseConstraint(raw string, dialect Dialect) (Expr, error) {
	bound, err := NewEngine(dialect)
	if err != nil {
		return nil, err
	}
	return bound.ParseConstraint(raw)
}

// Compare orders two versions. Versions from different dialects are
// incomparable.
func Compare(left, right ResolvableVersion) (int, bool) {
	if left == nil || right == nil || left.Dialect() != right.Dialect() {
		return 0, false
	}
	bound, err := NewEngine(left.Dialect())
	if err != nil {
		return 0, false
	}
	return bound.Compare(left, right)
}

// Match reports whether actual satisfies raw under dialect.
func Match(raw string, actual Version, dialect Dialect) (bool, error) {
	bound, err := NewEngine(dialect)
	if err != nil {
		return false, err
	}
	expr, err := bound.ParseConstraint(raw)
	if err != nil {
		return false, err
	}
	if len(expr) == 0 {
		return true, nil
	}
	parsed, err := bound.ParseVersion(actual)
	if err != nil {
		return false, err
	}
	return bound.Match(expr, parsed), nil
}
