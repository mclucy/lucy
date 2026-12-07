package version

import (
	"cmp"
	"encoding/json/jsontext"
	"fmt"
	"strings"
)

// mavenVersion implements Maven-style version ordering for Forge/NeoForge
// mod metadata and Maven version ranges.
type mavenVersion struct {
	original string
	tokens   []mavenToken
}

type mavenToken struct {
	separator       byte
	value           string
	numeric         bool
	followedByDigit bool
}

func parseMavenVersion(raw string) *mavenVersion {
	if raw == "" || len(raw) > 256 {
		return nil
	}
	return &mavenVersion{original: raw, tokens: tokenizeMavenVersion(raw)}
}

func parseConcreteMavenVersion(raw Version) ResolvableVersion {
	if parsed := parseMavenVersion(string(raw)); parsed != nil {
		return parsed
	}
	return nil
}

func compareMavenVersions(left, right ResolvableVersion) (int, bool) {
	leftVersion, leftOK := left.(*mavenVersion)
	rightVersion, rightOK := right.(*mavenVersion)
	if !leftOK || !rightOK || leftVersion == nil || rightVersion == nil {
		return 0, false
	}

	for index := range max(len(leftVersion.tokens), len(rightVersion.tokens)) {
		leftToken := mavenTokenAt(
			leftVersion.tokens,
			index,
			mavenTokenSeparatorAt(rightVersion.tokens, index),
		)
		rightToken := mavenTokenAt(
			rightVersion.tokens,
			index,
			mavenTokenSeparatorAt(leftVersion.tokens, index),
		)
		if comparison := compareMavenToken(leftToken, rightToken); comparison != 0 {
			return comparison, true
		}
	}
	return 0, true
}

func (v *mavenVersion) Validate() bool {
	return v != nil && v.original != ""
}

func (v *mavenVersion) Dialect() Dialect {
	return DialectMaven
}

func (v *mavenVersion) String() string {
	if v == nil {
		return ""
	}
	return v.original
}

// MarshalJSONTo renders the version in its original string form. All fields
// are unexported, which encoding/json/v2 refuses to marshal.
func (v *mavenVersion) MarshalJSONTo(enc *jsontext.Encoder) error {
	return enc.WriteToken(jsontext.String(v.String()))
}

func tokenizeMavenVersion(raw string) []mavenToken {
	tokens := make([]mavenToken, 0)
	separator := byte('.')
	var buf strings.Builder
	previousClass := byte(0)

	flush := func(followedByDigit bool) {
		if buf.Len() == 0 {
			return
		}
		value := buf.String()
		tokens = append(tokens, mavenToken{
			separator:       separator,
			value:           value,
			numeric:         isMavenNumeric(value),
			followedByDigit: followedByDigit,
		})
		buf.Reset()
	}

	for index := range len(raw) {
		ch := raw[index]
		if isMavenSeparator(ch) {
			flush(false)
			separator = ch
			previousClass = 0
			continue
		}
		class := mavenCharClass(ch)
		if buf.Len() > 0 && previousClass != 0 && class != previousClass {
			flush(class == '0')
			separator = '-'
		}
		buf.WriteByte(ch)
		previousClass = class
	}
	flush(false)

	return trimMavenNullTokens(tokens)
}

func isMavenSeparator(ch byte) bool {
	return ch == '.' || ch == '-'
}

func mavenCharClass(ch byte) byte {
	if ch >= '0' && ch <= '9' {
		return '0'
	}
	return 'a'
}

func isMavenNumeric(value string) bool {
	return value != "" && strings.IndexFunc(value, func(r rune) bool {
		return r < '0' || r > '9'
	}) < 0
}

func trimMavenNullTokens(tokens []mavenToken) []mavenToken {
	tokens = trimTrailingMavenNullTokens(tokens)
	for index := len(tokens) - 1; index >= 0; index-- {
		if tokens[index].separator != '-' {
			continue
		}
		start := index
		for start > 0 && isMavenNullToken(tokens[start-1]) {
			start--
		}
		if start == index {
			continue
		}
		tokens = append(tokens[:start], tokens[index:]...)
		index = start
	}
	return trimTrailingMavenNullTokens(tokens)
}

func trimTrailingMavenNullTokens(tokens []mavenToken) []mavenToken {
	for len(tokens) > 0 && isMavenNullToken(tokens[len(tokens)-1]) {
		tokens = tokens[:len(tokens)-1]
	}
	return tokens
}

func isMavenNullToken(token mavenToken) bool {
	if token.numeric {
		return compareMavenInteger(token.value, "0") == 0
	}
	switch normalizeMavenQualifier(token.value) {
	case "", "final", "ga", "release":
		return true
	default:
		return false
	}
}

func mavenTokenAt(tokens []mavenToken, index int, otherSeparator byte) mavenToken {
	if index < len(tokens) {
		return tokens[index]
	}
	if otherSeparator == 0 {
		otherSeparator = '.'
	}
	if otherSeparator == '.' {
		return mavenToken{separator: otherSeparator, value: "0", numeric: true}
	}
	return mavenToken{separator: otherSeparator, value: "", numeric: false}
}

func mavenTokenSeparatorAt(tokens []mavenToken, index int) byte {
	if index < len(tokens) {
		return tokens[index].separator
	}
	return 0
}

func compareMavenToken(left, right mavenToken) int {
	if left.separator != right.separator {
		if comparison := cmp.Compare(tokenKind(left), tokenKind(right)); comparison != 0 {
			return comparison
		}
	}
	switch {
	case left.numeric && right.numeric:
		return compareMavenInteger(left.value, right.value)
	case right.numeric:
		return -1
	case left.numeric:
		return 1
	default:
		return compareMavenQualifier(left, right)
	}
}

func tokenKind(token mavenToken) int {
	if !token.numeric {
		return 0
	}
	if token.separator == '.' {
		return 2
	}
	return 1
}

func compareMavenInteger(left, right string) int {
	left = strings.TrimLeft(left, "0")
	right = strings.TrimLeft(right, "0")
	if left == "" {
		left = "0"
	}
	if right == "" {
		right = "0"
	}
	if comparison := cmp.Compare(len(left), len(right)); comparison != 0 {
		return comparison
	}
	return strings.Compare(left, right)
}

func compareMavenQualifier(left, right mavenToken) int {
	leftValue := mavenQualifierValue(left)
	rightValue := mavenQualifierValue(right)
	leftRank, leftKnown := mavenQualifierRank(leftValue)
	rightRank, rightKnown := mavenQualifierRank(rightValue)
	if leftKnown || rightKnown {
		if comparison := cmp.Compare(leftRank, rightRank); comparison != 0 {
			return comparison
		}
		if leftKnown && rightKnown {
			return 0
		}
	}
	return strings.Compare(leftValue, rightValue)
}

func mavenQualifierValue(token mavenToken) string {
	value := normalizeMavenQualifier(token.value)
	if !token.followedByDigit || len(value) != 1 {
		return value
	}
	switch value {
	case "a":
		return "alpha"
	case "b":
		return "beta"
	case "m":
		return "milestone"
	default:
		return value
	}
}

func normalizeMavenQualifier(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}

var mavenQualifierRanks = map[string]int{
	"alpha": 0, "beta": 1, "milestone": 2,
	"rc": 3, "cr": 3, "snapshot": 4,
	"": 5, "final": 5, "ga": 5, "release": 5, "sp": 6,
}

func mavenQualifierRank(value string) (int, bool) {
	rank, ok := mavenQualifierRanks[value]
	if !ok {
		return 7, false
	}
	return rank, true
}

// parseMavenRange parses Maven version ranges used by Forge and NeoForge.
// A bare version is a recommended version, not a restriction.
//
// References:
//   - https://docs.minecraftforge.net/en/latest/gettingstarted/modfiles/
//   - https://maven.apache.org/enforcer/enforcer-rules/versionRanges.html
func parseMavenRange(raw string) (Expr, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "*" || strings.EqualFold(raw, "none") {
		return nil, nil
	}

	parts, err := splitMavenUnions(raw)
	if err != nil {
		return nil, err
	}
	result := make(Expr, 0, len(parts))
	for _, part := range parts {
		constraints, err := parseMavenSingleRange(strings.TrimSpace(part))
		if err != nil {
			return nil, err
		}
		if len(constraints) > 0 {
			result = append(result, constraints)
		}
	}
	if len(result) == 0 {
		return nil, nil
	}
	return result, nil
}

func splitMavenUnions(raw string) ([]string, error) {
	var unions []string
	depth := 0
	start := 0
	for index := range len(raw) {
		switch raw[index] {
		case '[', '(':
			depth++
		case ']', ')':
			if depth == 0 {
				return nil, fmt.Errorf("invalid Maven range %q", raw)
			}
			depth--
		case ',':
			if depth != 0 {
				continue
			}
			part := strings.TrimSpace(raw[start:index])
			if part == "" {
				return nil, fmt.Errorf("invalid Maven range %q", raw)
			}
			unions = append(unions, part)
			start = index + 1
		}
	}
	if depth != 0 {
		return nil, fmt.Errorf("invalid Maven range %q", raw)
	}
	if part := strings.TrimSpace(raw[start:]); part != "" {
		unions = append(unions, part)
	} else {
		return nil, fmt.Errorf("invalid Maven range %q", raw)
	}
	return unions, nil
}

func parseMavenSingleRange(raw string) ([]SubExpr, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, fmt.Errorf("empty Maven range")
	}
	if !strings.HasPrefix(raw, "[") && !strings.HasPrefix(raw, "(") {
		if parseMavenVersion(raw) == nil {
			return nil, fmt.Errorf("invalid Maven version %q", raw)
		}
		return nil, nil
	}
	if !strings.HasSuffix(raw, "]") && !strings.HasSuffix(raw, ")") {
		return nil, fmt.Errorf("invalid Maven range %q", raw)
	}

	left := raw[0]
	right := raw[len(raw)-1]
	body := strings.TrimSpace(raw[1 : len(raw)-1])
	if !strings.Contains(body, ",") {
		if left == '[' && right == ']' && body != "" {
			version := parseMavenVersion(body)
			if version == nil {
				return nil, fmt.Errorf("invalid Maven version %q", body)
			}
			return []SubExpr{{Value: version, Operator: OpEq}}, nil
		}
		return nil, fmt.Errorf("invalid Maven range %q", raw)
	}

	bounds := strings.SplitN(body, ",", 2)
	lowerToken := strings.TrimSpace(bounds[0])
	upperToken := strings.TrimSpace(bounds[1])
	var lower, upper *mavenVersion
	out := make([]SubExpr, 0, 2)
	if lowerToken != "" {
		lower = parseMavenVersion(lowerToken)
		if lower == nil {
			return nil, fmt.Errorf("invalid Maven version %q", lowerToken)
		}
		operator := OpGt
		if left == '[' {
			operator = OpGte
		}
		out = append(out, SubExpr{Value: lower, Operator: operator})
	}
	if upperToken != "" {
		upper = parseMavenVersion(upperToken)
		if upper == nil {
			return nil, fmt.Errorf("invalid Maven version %q", upperToken)
		}
		operator := OpLt
		if right == ']' {
			operator = OpLte
		}
		out = append(out, SubExpr{Value: upper, Operator: operator})
	}
	if lower != nil && upper != nil {
		comparison, canCompare := compareMavenVersions(lower, upper)
		if !canCompare {
			return nil, fmt.Errorf("incomparable Maven bounds in %q", raw)
		}
		switch {
		case comparison > 0:
			return nil, fmt.Errorf("descending Maven range %q", raw)
		case comparison == 0 && (left == '(' || right == ')'):
			return nil, fmt.Errorf("empty Maven range %q", raw)
		}
	}
	return out, nil
}
