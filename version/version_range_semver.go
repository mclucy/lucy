package version

import (
	"fmt"
	"strconv"
	"strings"
)

// rangeStyle selects the differences between the Fabric and Quilt range
// grammars. Both share predicate parsing; Quilt treats a bare version as a
// caret range and separates predicates with commas.
type rangeStyle struct {
	name      string
	bareCaret bool
	separator func(rune) bool
}

var (
	fabricStyle = rangeStyle{name: "Fabric"}
	quiltStyle  = rangeStyle{
		name:      "Quilt",
		bareCaret: true,
		separator: func(r rune) bool {
			return r == ' ' || r == '\t' || r == ','
		},
	}
)

func fabricRange(raw string) (Expr, error) {
	return parseFabricRange(raw, fabricStyle)
}

func quiltRange(raw string) (Expr, error) {
	return parseFabricRange(raw, quiltStyle)
}

// parseFabricRange parses dependency predicates. Each entry of a VersionRange
// array is an alternative, which ParseConstraints merges into OR clauses.
//
// Reference: https://wiki.fabricmc.net/documentation:fabric_mod_json_spec
func parseFabricRange(raw string, style rangeStyle) (Expr, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || isWildcardExpression(raw) {
		return nil, nil
	}

	parts := strings.Split(raw, "||")
	result := make(Expr, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			return nil, fmt.Errorf(
				"empty alternative in %s range %q",
				style.name,
				raw,
			)
		}
		terms, err := parseFabricClause(part, style)
		if err != nil {
			return nil, err
		}
		if len(terms) == 0 {
			return nil, nil
		}
		result = append(result, terms)
	}
	if len(result) == 0 {
		return nil, nil
	}
	return result, nil
}

func parseFabricClause(raw string, style rangeStyle) ([]SubExpr, error) {
	if strings.Contains(raw, " - ") {
		return parseFabricHyphenRange(raw)
	}

	tokens := strings.Fields(raw)
	if style.separator != nil {
		tokens = strings.FieldsFunc(raw, style.separator)
	}
	terms := make([]SubExpr, 0, len(tokens))
	for _, token := range tokens {
		parsed, err := parseFabricToken(token, style)
		if err != nil {
			return nil, err
		}
		terms = append(terms, parsed...)
	}
	return terms, nil
}

func parseFabricHyphenRange(raw string) ([]SubExpr, error) {
	tokens := strings.SplitN(raw, " - ", 2)
	if len(tokens) != 2 {
		return nil, fmt.Errorf("invalid Fabric range %q", raw)
	}
	lower := parseFabricVersion(Version(strings.TrimSpace(tokens[0])))
	upper := parseFabricVersion(Version(strings.TrimSpace(tokens[1])))
	if lower == nil || upper == nil {
		return nil, fmt.Errorf("invalid Fabric range %q", raw)
	}
	return []SubExpr{
		{Value: lower, Operator: OpGte},
		{Value: upper, Operator: OpLte},
	}, nil
}

func parseFabricToken(raw string, style rangeStyle) ([]SubExpr, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || isWildcardExpression(raw) {
		return nil, nil
	}

	// Comma-separated comparators are an AND group.
	if strings.Contains(raw, ",") {
		parts := strings.Split(raw, ",")
		terms := make([]SubExpr, 0, len(parts))
		for _, part := range parts {
			parsed, err := parseFabricToken(part, style)
			if err != nil {
				return nil, err
			}
			terms = append(terms, parsed...)
		}
		return terms, nil
	}

	operator := ""
	versionToken := raw
	for _, candidate := range []string{
		">=", "<=", "!=", "==", ">", "<", "=", "^", "~",
	} {
		if after, ok := strings.CutPrefix(raw, candidate); ok {
			operator = candidate
			versionToken = strings.TrimSpace(after)
			break
		}
	}
	if versionToken == "" {
		return nil, fmt.Errorf("invalid %s predicate %q", style.name, raw)
	}

	if hasWildcardComponent(versionToken) {
		switch operator {
		case "", "=", "==":
			return parseFabricWildcardRange(versionToken)
		default:
			return nil, fmt.Errorf(
				"%s wildcard predicate %q requires equality",
				style.name,
				raw,
			)
		}
	}

	lower := parseFabricVersion(Version(versionToken))
	if lower == nil {
		return nil, fmt.Errorf(
			"invalid %s version %q",
			style.name,
			versionToken,
		)
	}

	if style.bareCaret && operator == "" {
		semantic, ok := lower.(*SemverVersion)
		if !ok {
			return nil, fmt.Errorf("invalid %s version %q", style.name, raw)
		}
		return parseCaretRange(semantic, raw, style.name)
	}

	if _, semantic := lower.(*SemverVersion); !semantic {
		switch operator {
		case ">", "<", "!=":
			return nil, fmt.Errorf(
				"%s predicate %q needs a semantic version",
				style.name,
				raw,
			)
		default:
			// Fabric reduces inclusive predicates on plain strings to equality.
			return []SubExpr{
				{Value: lower, Operator: OpEq},
			}, nil
		}
	}

	switch operator {
	case "", "=", "==":
		return []SubExpr{{Value: lower, Operator: OpEq}}, nil
	case "!=":
		return []SubExpr{{Value: lower, Operator: OpNeq}}, nil
	case ">":
		return []SubExpr{{Value: lower, Operator: OpGt}}, nil
	case ">=":
		return []SubExpr{{Value: lower, Operator: OpGte}}, nil
	case "<":
		return []SubExpr{{Value: lower, Operator: OpLt}}, nil
	case "<=":
		return []SubExpr{{Value: lower, Operator: OpLte}}, nil
	case "^", "~":
		upper := semverUpperBound(lower.(*SemverVersion), operator)
		if upper == nil {
			return nil, fmt.Errorf("invalid %s predicate %q", style.name, raw)
		}
		return []SubExpr{
			{Value: lower, Operator: OpGte},
			{Value: upper, Operator: OpLt},
		}, nil
	default:
		return nil, fmt.Errorf("invalid %s predicate %q", style.name, raw)
	}
}

// parseCaretRange expands Quilt's bare version: from the version up to the next
// major release.
func parseCaretRange(
	lower *SemverVersion,
	raw string,
	name string,
) ([]SubExpr, error) {
	upper := parseFabricVersion(
		Version(fmt.Sprintf("%d.0.0-", lower.Major()+1)),
	)
	if upper == nil {
		return nil, fmt.Errorf("invalid %s version %q", name, raw)
	}
	return []SubExpr{
		{Value: lower, Operator: OpGte},
		{Value: upper, Operator: OpLt},
	}, nil
}

// parseFabricWildcardRange expands a Fabric X-range. Fabric includes
// prereleases at the lower boundary and excludes them at the next component.
func parseFabricWildcardRange(raw string) ([]SubExpr, error) {
	core := raw
	if index := strings.IndexByte(core, '+'); index >= 0 {
		core = core[:index]
	}
	if strings.Contains(core, "-") {
		return nil, fmt.Errorf(
			"Fabric wildcard %q cannot carry a prerelease",
			raw,
		)
	}

	parts := strings.Split(core, ".")
	if len(parts) < 2 {
		return nil, fmt.Errorf("invalid Fabric wildcard %q", raw)
	}
	wildcardIndex := -1
	for index, part := range parts {
		if isWildcardComponent(part) {
			wildcardIndex = index
			break
		}
	}
	if wildcardIndex <= 0 {
		return nil, fmt.Errorf("invalid Fabric wildcard %q", raw)
	}
	for _, part := range parts[wildcardIndex:] {
		if !isWildcardComponent(part) {
			return nil, fmt.Errorf("invalid Fabric wildcard %q", raw)
		}
	}
	parts = parts[:wildcardIndex+1]

	numbers := make([]uint64, 0, wildcardIndex)
	for _, part := range parts[:wildcardIndex] {
		number, err := strconv.ParseUint(part, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("invalid Fabric wildcard %q", raw)
		}
		numbers = append(numbers, number)
	}

	switch wildcardIndex {
	case 1: // a.x behaves as ^a-
		lower := newSemverBoundary(DialectFabric, numbers[0])
		upper := newSemverBoundary(DialectFabric, numbers[0]+1)
		return []SubExpr{
			{Value: lower, Operator: OpGte},
			{Value: upper, Operator: OpLt},
		}, nil
	case 2: // a.b.x behaves as ~a.b-
		lower := newSemverBoundary(
			DialectFabric,
			numbers[0],
			numbers[1],
		)
		upper := newSemverBoundary(
			DialectFabric,
			numbers[0],
			numbers[1]+1,
		)
		return []SubExpr{
			{Value: lower, Operator: OpGte},
			{Value: upper, Operator: OpLt},
		}, nil
	default: // a.b.c.x increments the last numeric component.
		lower := newSemverBoundary(DialectFabric, numbers...)
		incremented := append([]uint64(nil), numbers...)
		incremented[len(incremented)-1]++
		upper := newSemverBoundary(DialectFabric, incremented...)
		return []SubExpr{
			{Value: lower, Operator: OpGte},
			{Value: upper, Operator: OpLt},
		}, nil
	}
}

func semverUpperBound(
	lower *SemverVersion,
	operator string,
) ResolvableVersion {
	switch operator {
	case "^":
		return newSemverBoundary(
			lower.Dialect(),
			lower.Major()+1,
		)
	case "~":
		return newSemverBoundary(
			lower.Dialect(),
			lower.Major(),
			lower.Minor()+1,
		)
	default:
		return nil
	}
}

// parseMCDRConstraint parses metadata dependency requirements. Criterions are
// space-separated and combined with AND.
//
// References:
//   - https://docs.mcdreforged.com/en/latest/plugin_dev/metadata.html
//   - https://github.com/MCDReforged/MCDReforged/blob/master/mcdreforged/plugin/meta/version.py
func parseMCDRConstraint(raw string) (Expr, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || isWildcardExpression(raw) {
		return nil, nil
	}

	tokens := strings.Fields(raw)
	terms := make([]SubExpr, 0, len(tokens))
	for _, token := range tokens {
		parsed, err := parseMCDRCriterion(token)
		if err != nil {
			return nil, err
		}
		terms = append(terms, parsed...)
	}
	if len(terms) == 0 {
		return nil, nil
	}
	return Expr{terms}, nil
}

func parseMCDRCriterion(raw string) ([]SubExpr, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || isWildcardExpression(raw) {
		return nil, nil
	}

	operator := ""
	versionToken := raw
	for _, candidate := range []string{
		">=", "<=", "==", ">", "<", "=", "^", "~",
	} {
		if after, ok := strings.CutPrefix(raw, candidate); ok {
			operator = candidate
			versionToken = strings.TrimSpace(after)
			break
		}
	}
	if versionToken == "" {
		return nil, fmt.Errorf("invalid MCDR criterion %q", raw)
	}

	lower := parseMCDRVersion(versionToken, true)
	if lower == nil {
		return nil, fmt.Errorf("invalid MCDR version %q", versionToken)
	}
	semantic, ok := lower.(*SemverVersion)
	if !ok {
		return nil, fmt.Errorf("invalid MCDR version %q", versionToken)
	}

	switch operator {
	case "", "=", "==":
		return []SubExpr{{Value: lower, Operator: OpEq}}, nil
	case ">":
		return []SubExpr{{Value: lower, Operator: OpGt}}, nil
	case ">=":
		return []SubExpr{{Value: lower, Operator: OpGte}}, nil
	case "<":
		return []SubExpr{{Value: lower, Operator: OpLt}}, nil
	case "<=":
		return []SubExpr{{Value: lower, Operator: OpLte}}, nil
	case "^":
		if semantic.wildcardAt(0) {
			return []SubExpr{{Operator: OpNever}}, nil
		}
		upper := newSemverBoundary(
			DialectMCDR,
			semantic.Major()+1,
		)
		return []SubExpr{
			{Value: lower, Operator: OpGte},
			{Value: upper, Operator: OpLt},
		}, nil
	case "~":
		if semantic.wildcardAt(0) || semantic.wildcardAt(1) {
			return []SubExpr{{Operator: OpNever}}, nil
		}
		upper := newSemverBoundary(
			DialectMCDR,
			semantic.Major(),
			semantic.Minor()+1,
		)
		return []SubExpr{
			{Value: lower, Operator: OpGte},
			{Value: upper, Operator: OpLt},
		}, nil
	default:
		return nil, fmt.Errorf("invalid MCDR criterion %q", raw)
	}
}

func hasWildcardComponent(raw string) bool {
	core := raw
	if index := strings.IndexByte(core, '+'); index >= 0 {
		core = core[:index]
	}
	if index := strings.IndexByte(core, '-'); index >= 0 {
		core = core[:index]
	}
	for _, part := range strings.Split(core, ".") {
		if isWildcardComponent(part) {
			return true
		}
	}
	return false
}

func isWildcardExpression(token string) bool {
	token = strings.TrimSpace(token)
	if token == "" {
		return true
	}
	return isWildcardComponent(token)
}

func isWildcardComponent(token string) bool {
	return token == "*" || token == "x" || token == "X"
}
