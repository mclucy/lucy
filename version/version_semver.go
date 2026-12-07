package version

import (
	"cmp"
	"encoding/json/jsontext"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// SemverVersion implements the semantic grammar shared by Fabric Loader and
// MCDR: one or more numeric components, an optional prerelease, and build
// metadata. Build metadata never participates in comparison.
type SemverVersion struct {
	dialect       Dialect
	numbers       []uint64
	wildcards     []bool
	prerelease    string
	hasPrerelease bool
	original      string
}

func parseSemverVersion(
	raw string,
	dialect Dialect,
	allowWildcard bool,
	validateBuild bool,
) *SemverVersion {
	core := raw
	if index := strings.IndexByte(core, '+'); index >= 0 {
		if validateBuild && !validSemverExtra(core[index+1:], true) {
			return nil
		}
		core = core[:index]
	}
	version := &SemverVersion{dialect: dialect, original: raw}
	if index := strings.IndexByte(core, '-'); index >= 0 {
		version.prerelease, version.hasPrerelease = core[index+1:], true
		core = core[:index]
		if !validSemverExtra(version.prerelease, false) {
			return nil
		}
	}
	if core == "" || strings.HasPrefix(core, ".") || strings.HasSuffix(core, ".") {
		return nil
	}
	parts := strings.Split(core, ".")
	version.numbers = make([]uint64, 0, len(parts))
	for _, part := range parts {
		if isWildcardComponent(part) {
			if !allowWildcard {
				return nil
			}
			if version.wildcards == nil {
				version.wildcards = make([]bool, len(parts))
			}
			version.wildcards[len(version.numbers)] = true
			version.numbers = append(version.numbers, 0)
			continue
		}
		number, err := strconv.ParseUint(part, 10, 64)
		if err != nil {
			return nil
		}
		version.numbers = append(version.numbers, number)
	}
	return version
}

func parseFabricVersion(raw Version) ResolvableVersion {
	text := string(raw)
	if text == "" {
		return nil
	}
	if parsed := parseSemverVersion(text, DialectFabric, false, false); parsed != nil {
		return parsed
	}
	return &stringVersion{dialect: DialectFabric, original: text}
}

func parseMCDRVersion(raw string, allowWildcard bool) *SemverVersion {
	return parseSemverVersion(raw, DialectMCDR, allowWildcard, true)
}

func parseConcreteMCDRVersion(raw Version) ResolvableVersion {
	if parsed := parseMCDRVersion(string(raw), false); parsed != nil {
		return parsed
	}
	return nil
}

// compareFabricVersions orders Fabric values: semantic versions by their
// numeric components and Fabric prerelease rules, and values outside the
// semantic grammar as plain strings.
func compareFabricVersions(left, right ResolvableVersion) (int, bool) {
	return compareSemverValues(left, right, compareFabricPrerelease)
}

func compareMCDRVersions(left, right ResolvableVersion) (int, bool) {
	return compareSemverValues(left, right, compareMCDRPrerelease)
}

func compareSemverValues(
	left, right ResolvableVersion,
	prerelease func(*SemverVersion, *SemverVersion) int,
) (int, bool) {
	leftSemver, leftSemantic := left.(*SemverVersion)
	rightSemver, rightSemantic := right.(*SemverVersion)
	if leftSemantic && rightSemantic {
		if leftSemver == nil || rightSemver == nil {
			return 0, false
		}
		if comparison := compareSemverNumbers(leftSemver, rightSemver); comparison != 0 {
			return comparison, true
		}
		return prerelease(leftSemver, rightSemver), true
	}
	leftString, leftOK := left.(*stringVersion)
	rightString, rightOK := right.(*stringVersion)
	switch {
	case leftSemantic:
		if !rightOK || leftSemver == nil || rightString == nil {
			return 0, false
		}
		return strings.Compare(leftSemver.String(), rightString.String()), true
	case rightSemantic:
		if !leftOK || rightSemver == nil || leftString == nil {
			return 0, false
		}
		return strings.Compare(leftString.String(), rightSemver.String()), true
	case !leftOK || !rightOK || leftString == nil || rightString == nil:
		return 0, false
	default:
		return strings.Compare(leftString.String(), rightString.String()), true
	}
}

func compareSemverNumbers(left, right *SemverVersion) int {
	for index := range max(len(left.numbers), len(right.numbers)) {
		leftNumber, leftWildcard := left.component(index)
		rightNumber, rightWildcard := right.component(index)
		if leftWildcard || rightWildcard {
			continue
		}
		if comparison := cmp.Compare(leftNumber, rightNumber); comparison != 0 {
			return comparison
		}
	}
	return 0
}

// validSemverExtra accepts prerelease or build identifiers allowed by the
// semantic grammars. An empty value is valid and denotes an empty prerelease.
func validSemverExtra(value string, allowPlus bool) bool {
	if value == "" {
		return true
	}
	for identifier := range strings.SplitSeq(value, ".") {
		if identifier == "" || strings.IndexFunc(identifier, func(r rune) bool {
			return r != '-' && !(allowPlus && r == '+') && !isASCIIAlphanumeric(r)
		}) >= 0 {
			return false
		}
	}
	return true
}

func isASCIIAlphanumeric(r rune) bool {
	return '0' <= r && r <= '9' || 'A' <= r && r <= 'Z' || 'a' <= r && r <= 'z'
}

// newSemverBoundary creates a version directly below every prerelease and
// above every lower core version, matching Fabric's trailing '-' predicate
// boundary.
func newSemverBoundary(dialect Dialect, numbers ...uint64) *SemverVersion {
	return &SemverVersion{
		dialect:       dialect,
		numbers:       numbers,
		hasPrerelease: true,
		original:      joinSemverNumbers(numbers) + "-",
	}
}

func joinSemverNumbers(numbers []uint64) string {
	parts := make([]string, len(numbers))
	for index, number := range numbers {
		parts[index] = strconv.FormatUint(number, 10)
	}
	return strings.Join(parts, ".")
}

func (s *SemverVersion) component(index int) (uint64, bool) {
	if s == nil || index < 0 {
		return 0, false
	}
	if index < len(s.numbers) {
		return s.numbers[index], s.wildcards != nil && s.wildcards[index]
	}
	if len(s.numbers) > 0 && s.wildcards != nil && s.wildcards[len(s.numbers)-1] {
		return 0, true
	}
	return 0, false
}

func (s *SemverVersion) Major() uint64 {
	value, _ := s.component(0)
	return value
}

func (s *SemverVersion) Minor() uint64 {
	value, _ := s.component(1)
	return value
}

func (s *SemverVersion) wildcardAt(index int) bool {
	_, wildcard := s.component(index)
	return wildcard
}

func (s *SemverVersion) Dialect() Dialect {
	if s == nil {
		return DialectUnknown
	}
	return s.dialect
}

// compareFabricPrerelease follows Fabric Loader: a release outranks its
// prereleases, numeric identifiers rank below alphanumeric ones, numeric
// identifiers compare by length, and a longer identifier list outranks a
// shorter list sharing its prefix.
func compareFabricPrerelease(left, right *SemverVersion) int {
	switch {
	case !left.hasPrerelease && !right.hasPrerelease:
		return 0
	case !left.hasPrerelease:
		return 1
	case !right.hasPrerelease:
		return -1
	}
	leftParts := prereleaseIdentifiers(left.prerelease)
	rightParts := prereleaseIdentifiers(right.prerelease)
	for index := range min(len(leftParts), len(rightParts)) {
		if comparison := comparePrereleaseIdentifier(
			leftParts[index],
			rightParts[index],
		); comparison != 0 {
			return comparison
		}
	}
	return cmp.Compare(len(leftParts), len(rightParts))
}

// compareMCDRPrerelease follows MCDReforged's _ExtraElement ordering. The whole
// prerelease is one element split at its final dot into a body and an optional
// numeric suffix.
func compareMCDRPrerelease(left, right *SemverVersion) int {
	switch {
	case left.hasPrerelease && right.hasPrerelease:
		return compareMCDRExtra(left.prerelease, right.prerelease)
	case left.hasPrerelease:
		if slices.Contains(right.wildcards, true) {
			return 0
		}
		return -1
	case right.hasPrerelease:
		if slices.Contains(left.wildcards, true) {
			return 0
		}
		return 1
	default:
		return 0
	}
}

type mcdrExtra struct {
	text   string
	body   string
	number int64
	hasNum bool
}

func parseMCDRExtra(value string) mcdrExtra {
	extra := mcdrExtra{text: value, body: value}
	if index := strings.LastIndexByte(value, '.'); index >= 0 {
		if number, err := strconv.ParseInt(value[index+1:], 10, 64); err == nil {
			extra.body = value[:index]
			extra.number = number
			extra.hasNum = true
		}
	}
	return extra
}

func (e mcdrExtra) String() string {
	if e.hasNum {
		return e.body + "." + strconv.FormatInt(e.number, 10)
	}
	return e.text
}

func (e mcdrExtra) less(other mcdrExtra) bool {
	if !e.hasNum || !other.hasNum {
		return e.String() < other.String()
	}
	if e.body != other.body {
		return e.body < other.body
	}
	return e.number < other.number
}

func compareMCDRExtra(left, right string) int {
	leftExtra := parseMCDRExtra(left)
	rightExtra := parseMCDRExtra(right)
	switch {
	case leftExtra.less(rightExtra):
		return -1
	case rightExtra.less(leftExtra):
		return 1
	default:
		return 0
	}
}

func prereleaseIdentifiers(prerelease string) []string {
	if prerelease == "" {
		return nil
	}
	return strings.Split(prerelease, ".")
}

func comparePrereleaseIdentifier(left, right string) int {
	leftNumeric := isUnsignedInteger(left)
	rightNumeric := isUnsignedInteger(right)
	switch {
	case leftNumeric && rightNumeric:
		if comparison := cmp.Compare(len(left), len(right)); comparison != 0 {
			return comparison
		}
		return strings.Compare(left, right)
	case leftNumeric:
		return -1
	case rightNumeric:
		return 1
	default:
		return strings.Compare(left, right)
	}
}

func isUnsignedInteger(value string) bool {
	if value == "0" {
		return true
	}
	if value == "" || value[0] == '0' {
		return false
	}
	return strings.IndexFunc(value, func(r rune) bool {
		return r < '0' || r > '9'
	}) < 0
}

func (s *SemverVersion) Validate() bool {
	return s != nil && len(s.numbers) > 0
}

func (s *SemverVersion) String() string {
	if s == nil {
		return ""
	}
	return s.original
}

// MarshalJSONTo renders the version in its original string form. The parsed
// components are unexported, which encoding/json/v2 refuses to marshal.
func (s *SemverVersion) MarshalJSONTo(enc *jsontext.Encoder) error {
	return enc.WriteToken(jsontext.String(s.String()))
}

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
	fabricOperators = []string{">=", "<=", "!=", "==", ">", "<", "=", "^", "~"}
	mcdrOperators   = []string{">=", "<=", "==", ">", "<", "=", "^", "~"}
	termOperators   = map[string]Operator{
		"":   OpEq,
		"=":  OpEq,
		"==": OpEq,
		"!=": OpNeq,
		">":  OpGt,
		">=": OpGte,
		"<":  OpLt,
		"<=": OpLte,
	}
)

func fabricRange(raw string) (Expr, error) {
	return parseFabricRange(raw, fabricStyle)
}

func quiltRange(raw string) (Expr, error) {
	return parseFabricRange(raw, quiltStyle)
}

// parseFabricRange parses dependency predicates. Each entry of a VersionRange
// array is an alternative, merged by the caller into OR clauses.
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
			return nil, fmt.Errorf("empty alternative in %s range %q", style.name, raw)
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
	return result, nil
}

func parseFabricClause(raw string, style rangeStyle) ([]SubExpr, error) {
	if strings.Contains(raw, " - ") {
		return parseFabricHyphenRange(raw)
	}
	if style.separator != nil {
		return parseFabricTokens(strings.FieldsFunc(raw, style.separator), style)
	}
	return parseFabricTokens(strings.Fields(raw), style)
}

func parseFabricTokens(tokens []string, style rangeStyle) ([]SubExpr, error) {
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
	lowerText, upperText, ok := strings.Cut(raw, " - ")
	if !ok {
		return nil, fmt.Errorf("invalid Fabric range %q", raw)
	}
	lower := parseFabricVersion(Version(strings.TrimSpace(lowerText)))
	upper := parseFabricVersion(Version(strings.TrimSpace(upperText)))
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
	if strings.Contains(raw, ",") {
		return parseFabricTokens(strings.Split(raw, ","), style)
	}
	operator, token := cutPredicate(raw, fabricOperators)
	if token == "" {
		return nil, fmt.Errorf("invalid %s predicate %q", style.name, raw)
	}
	if hasWildcardComponent(token) {
		switch operator {
		case "", "=", "==":
			return parseFabricWildcardRange(token)
		default:
			return nil, fmt.Errorf(
				"%s wildcard predicate %q requires equality",
				style.name,
				raw,
			)
		}
	}
	lower := parseFabricVersion(Version(token))
	if lower == nil {
		return nil, fmt.Errorf("invalid %s version %q", style.name, token)
	}
	semantic, isSemantic := lower.(*SemverVersion)
	if style.bareCaret && operator == "" {
		if !isSemantic {
			return nil, fmt.Errorf("invalid %s version %q", style.name, raw)
		}
		return parseCaretRange(semantic, raw, style.name)
	}
	if !isSemantic {
		switch operator {
		case ">", "<", "!=":
			return nil, fmt.Errorf(
				"%s predicate %q needs a semantic version",
				style.name,
				raw,
			)
		default:
			// Fabric reduces inclusive predicates on plain strings to equality.
			return []SubExpr{{Value: lower, Operator: OpEq}}, nil
		}
	}
	if relation, single := termOperators[operator]; single {
		return []SubExpr{{Value: lower, Operator: relation}}, nil
	}
	if operator != "^" && operator != "~" {
		return nil, fmt.Errorf("invalid %s predicate %q", style.name, raw)
	}
	return boundedTerms(lower, semverUpperBound(semantic, operator)), nil
}

// parseCaretRange expands Quilt's bare version: from the version up to the next
// major release.
func parseCaretRange(lower *SemverVersion, raw, name string) ([]SubExpr, error) {
	upper := parseFabricVersion(Version(fmt.Sprintf("%d.0.0-", lower.Major()+1)))
	if upper == nil {
		return nil, fmt.Errorf("invalid %s version %q", name, raw)
	}
	return boundedTerms(lower, upper), nil
}

// parseFabricWildcardRange expands a Fabric X-range. Fabric includes
// prereleases at the lower boundary and excludes them at the next component.
func parseFabricWildcardRange(raw string) ([]SubExpr, error) {
	core := raw
	if index := strings.IndexByte(core, '+'); index >= 0 {
		core = core[:index]
	}
	if strings.Contains(core, "-") {
		return nil, fmt.Errorf("Fabric wildcard %q cannot carry a prerelease", raw)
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
	var lower, upper []uint64
	switch wildcardIndex {
	case 1: // a.x behaves as ^a-
		lower = []uint64{numbers[0]}
		upper = []uint64{numbers[0] + 1}
	case 2: // a.b.x behaves as ~a.b-
		lower = []uint64{numbers[0], numbers[1]}
		upper = []uint64{numbers[0], numbers[1] + 1}
	default: // a.b.c.x increments the last numeric component.
		lower = numbers
		incremented := append([]uint64(nil), numbers...)
		incremented[len(incremented)-1]++
		upper = incremented
	}
	return []SubExpr{
		{Value: newSemverBoundary(DialectFabric, lower...), Operator: OpGte},
		{Value: newSemverBoundary(DialectFabric, upper...), Operator: OpLt},
	}, nil
}

func semverUpperBound(lower *SemverVersion, operator string) ResolvableVersion {
	if operator == "^" {
		return newSemverBoundary(lower.Dialect(), lower.Major()+1)
	}
	return newSemverBoundary(lower.Dialect(), lower.Major(), lower.Minor()+1)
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
	operator, token := cutPredicate(raw, mcdrOperators)
	if token == "" {
		return nil, fmt.Errorf("invalid MCDR criterion %q", raw)
	}
	lower := parseMCDRVersion(token, true)
	if lower == nil {
		return nil, fmt.Errorf("invalid MCDR version %q", token)
	}
	if relation, single := termOperators[operator]; single {
		return []SubExpr{{Value: lower, Operator: relation}}, nil
	}
	switch operator {
	case "^":
		if lower.wildcardAt(0) {
			return []SubExpr{{Operator: OpNever}}, nil
		}
		return boundedTerms(lower, newSemverBoundary(DialectMCDR, lower.Major()+1)), nil
	case "~":
		if lower.wildcardAt(0) || lower.wildcardAt(1) {
			return []SubExpr{{Operator: OpNever}}, nil
		}
		return boundedTerms(
			lower,
			newSemverBoundary(DialectMCDR, lower.Major(), lower.Minor()+1),
		), nil
	}
	return nil, fmt.Errorf("invalid MCDR criterion %q", raw)
}

// boundedTerms expresses the half-open window [lower, upper).
func boundedTerms(lower, upper ResolvableVersion) []SubExpr {
	return []SubExpr{
		{Value: lower, Operator: OpGte},
		{Value: upper, Operator: OpLt},
	}
}

func cutPredicate(raw string, operators []string) (operator, version string) {
	for _, candidate := range operators {
		if after, ok := strings.CutPrefix(raw, candidate); ok {
			return candidate, strings.TrimSpace(after)
		}
	}
	return "", raw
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
