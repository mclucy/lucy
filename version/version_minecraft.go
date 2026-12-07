package version

import (
	"cmp"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

const (
	maxSnapshotWeek      = 54
	maxSnapshotIndex     = uint8('h')
	minSnapshotIndex     = uint8('a')
	minPost26ReleaseYear = 26
)

// docs:
// https://zh.minecraft.wiki/w/%E7%89%88%E6%9C%AC%E6%A0%BC%E5%BC%8F
// https://www.minecraft.net/en-us/article/minecraft-new-version-numbering-system

// MinecraftVersion is a release of either numbering scheme. Post26 marks the
// year-based scheme that started at year 26; releases from different schemes
// never compare.
type MinecraftVersion struct {
	Year             uint8
	Update           uint8
	Hotfix           uint8
	Prerelease       PrereleaseType
	PrereleaseNumber uint8
	Post26           bool
}

type PrereleaseType string

const (
	Post26Prerelease       PrereleaseType = "pre"
	Post26ReleaseCandidate PrereleaseType = "rc"
)

func (v *MinecraftVersion) Validate() bool {
	if v == nil || v.Year == 0 || v.Update == 0 {
		return false
	}
	if v.Post26 && v.Year < minPost26ReleaseYear {
		return false
	}
	switch v.Prerelease {
	case "":
		return true
	case Post26Prerelease, Post26ReleaseCandidate:
		return v.PrereleaseNumber != 0 && (!v.Post26 || v.Hotfix == 0)
	default:
		return false
	}
}

func (v *MinecraftVersion) Dialect() Dialect {
	return DialectMinecraft
}

// minecraftSnapshot is a weekly snapshot before year 26 or a numbered snapshot
// after it. The two families never compare.
type minecraftSnapshot struct {
	year   uint8
	update uint8 // snapshot week before 26, update number after
	index  uint8 // snapshot letter before 26, sequence number after
	post26 bool
}

func (v *minecraftSnapshot) Validate() bool {
	switch {
	case v == nil:
		return false
	case v.post26:
		return v.year >= minPost26ReleaseYear && v.update > 0 && v.index > 0
	default:
		return v.year != 0 &&
			v.update > 0 && v.update <= maxSnapshotWeek &&
			v.index >= minSnapshotIndex && v.index <= maxSnapshotIndex
	}
}

func (v *minecraftSnapshot) Dialect() Dialect {
	return DialectMinecraft
}

// compareMinecraftVersions orders versions of the same Minecraft family.
// Releases and snapshots from different numbering schemes are incomparable.
func compareMinecraftVersions(left, right ResolvableVersion) (int, bool) {
	switch leftVersion := left.(type) {
	case *MinecraftVersion:
		rightVersion, ok := right.(*MinecraftVersion)
		if !ok || leftVersion == nil || rightVersion == nil {
			return 0, false
		}
		return compareMinecraftReleases(leftVersion, rightVersion)
	case *minecraftSnapshot:
		rightVersion, ok := right.(*minecraftSnapshot)
		if !ok || leftVersion == nil || rightVersion == nil {
			return 0, false
		}
		if leftVersion.post26 != rightVersion.post26 {
			return 0, false
		}
		return cmp.Or(
			cmp.Compare(leftVersion.year, rightVersion.year),
			cmp.Compare(leftVersion.update, rightVersion.update),
			cmp.Compare(leftVersion.index, rightVersion.index),
		), true
	default:
		return 0, false
	}
}

func compareMinecraftReleases(left, right *MinecraftVersion) (int, bool) {
	if left.Post26 != right.Post26 {
		return 0, false
	}
	return cmp.Or(
		cmp.Compare(left.Year, right.Year),
		cmp.Compare(left.Update, right.Update),
		cmp.Compare(left.Hotfix, right.Hotfix),
		cmp.Compare(
			prereleaseRank(left.Prerelease),
			prereleaseRank(right.Prerelease),
		),
		cmp.Compare(left.PrereleaseNumber, right.PrereleaseNumber),
	), true
}

func prereleaseRank(prerelease PrereleaseType) uint8 {
	switch prerelease {
	case Post26Prerelease:
		return 0
	case Post26ReleaseCandidate:
		return 1
	default:
		return 2
	}
}

func parseMinecraftVersion(raw Version) ResolvableVersion {
	text := string(raw)
	if release := parseMinecraftRelease(text); release != nil {
		return release
	}
	if snapshot := parsePre26MinecraftSnapshot(text); snapshot != nil {
		return snapshot
	}
	if snapshot := parsePost26MinecraftSnapshot(text); snapshot != nil {
		return snapshot
	}
	return nil
}

func parseMinecraftRelease(text string) *MinecraftVersion {
	core, suffix := text, ""
	if before, after, ok := strings.Cut(text, "-"); ok {
		core, suffix = before, after
	}
	parts := strings.Split(core, ".")
	if len(parts) < 2 || len(parts) > 3 {
		return nil
	}
	year, ok := parseUint8(parts[0])
	if !ok {
		return nil
	}
	update, ok := parseUint8(parts[1])
	if !ok {
		return nil
	}
	version := &MinecraftVersion{
		Year:   year,
		Update: update,
		Post26: year >= minPost26ReleaseYear,
	}
	if len(parts) == 3 {
		hotfix, ok := parseUint8(parts[2])
		if !ok {
			return nil
		}
		version.Hotfix = hotfix
	}
	if suffix != "" {
		prerelease, number, ok := parseMinecraftPrereleaseSuffix(suffix)
		if !ok {
			return nil
		}
		version.Prerelease = prerelease
		version.PrereleaseNumber = number
	}
	if !version.Validate() {
		return nil
	}
	return version
}

func parsePre26MinecraftSnapshot(text string) *minecraftSnapshot {
	if len(text) < 4 {
		return nil
	}
	index := text[len(text)-1]
	tokens := strings.Split(text[:len(text)-1], "w")
	if len(tokens) != 2 {
		return nil
	}
	year, ok := parseUint8(tokens[0])
	if !ok {
		return nil
	}
	workCycle, ok := parseUint8(tokens[1])
	if !ok {
		return nil
	}
	snapshot := &minecraftSnapshot{year: year, update: workCycle, index: index}
	if !snapshot.Validate() {
		return nil
	}
	return snapshot
}

func parsePost26MinecraftSnapshot(text string) *minecraftSnapshot {
	if !strings.Contains(text, "-snapshot-") {
		return nil
	}
	tokens := strings.Split(text, "-snapshot-")
	if len(tokens) != 2 {
		return nil
	}
	core := strings.Split(tokens[0], ".")
	if len(core) != 2 {
		return nil
	}
	year, ok := parseUint8(core[0])
	if !ok {
		return nil
	}
	update, ok := parseUint8(core[1])
	if !ok {
		return nil
	}
	snapshotNumber, ok := parseUint8(tokens[1])
	if !ok {
		return nil
	}
	snapshot := &minecraftSnapshot{
		year:   year,
		update: update,
		index:  snapshotNumber,
		post26: true,
	}
	if !snapshot.Validate() {
		return nil
	}
	return snapshot
}

func parseMinecraftPrereleaseSuffix(suffix string) (PrereleaseType, uint8, bool) {
	if after, ok := strings.CutPrefix(suffix, "pre"); ok {
		number, ok := parsePrereleaseNumber(after)
		if !ok {
			return "", 0, false
		}
		return Post26Prerelease, number, true
	}
	if after, ok := strings.CutPrefix(suffix, "rc"); ok {
		number, ok := parsePrereleaseNumber(after)
		if !ok {
			return "", 0, false
		}
		return Post26ReleaseCandidate, number, true
	}
	return "", 0, false
}

func parsePrereleaseNumber(s string) (uint8, bool) {
	s = strings.TrimPrefix(s, "-")
	if s == "" {
		return 0, false
	}
	number, ok := parseUint8(s)
	if !ok || number == 0 {
		return 0, false
	}
	return number, true
}

func parseUint8(s string) (uint8, bool) {
	if s == "" {
		return 0, false
	}
	value, err := strconv.Atoi(s)
	if err != nil || value < 0 || value > 255 {
		return 0, false
	}
	return uint8(value), true
}

// parseMinecraftConstraint accepts exact release or snapshot versions as OR
// alternatives. Minecraft metadata defines no range operators.
func parseMinecraftConstraint(raw string) (Expr, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "*" {
		return nil, nil
	}

	parts := strings.Split(raw, "||")
	result := make(Expr, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			return nil, fmt.Errorf("empty alternative in Minecraft range %q", raw)
		}
		if isWildcardExpression(part) {
			return nil, nil
		}
		parsed := parseMinecraftVersion(Version(part))
		if parsed == nil {
			return nil, fmt.Errorf("invalid Minecraft version %q", part)
		}
		result = append(result, []SubExpr{{Value: parsed, Operator: OpEq}})
	}
	return result, nil
}

// NewestMinecraft reports the highest version in the list under the Minecraft
// grammar. Entries the grammar cannot parse are skipped.
func NewestMinecraft(versions []Version) (Version, error) {
	var newest Version
	var parsed ResolvableVersion
	for _, candidate := range versions {
		if candidate == "" {
			continue
		}
		resolved, err := ParseVersion(candidate, DialectMinecraft)
		if err != nil || resolved == nil {
			continue
		}
		if parsed == nil {
			newest, parsed = candidate, resolved
			continue
		}
		if newerMinecraft(candidate, resolved, newest, parsed) {
			newest, parsed = candidate, resolved
		}
	}
	if parsed == nil {
		return "", errors.New("no Minecraft version in the candidate list")
	}
	return newest, nil
}

// newerMinecraft reports whether candidate is newer than current. The release
// scheme changed at year 26, and versions from different schemes do not
// compare, so a year-based version outranks every 1.x version.
func newerMinecraft(
	candidate Version,
	candidateParsed ResolvableVersion,
	current Version,
	currentParsed ResolvableVersion,
) bool {
	candidateScheme := minecraftSchemeRank(candidate)
	currentScheme := minecraftSchemeRank(current)
	if candidateScheme != currentScheme {
		return candidateScheme > currentScheme
	}
	comparison, canCompare := Compare(currentParsed, candidateParsed)
	return canCompare && comparison < 0
}

// minecraftSchemeRank orders the release schemes: 1.x releases rank 0 and
// year-based releases rank 1.
func minecraftSchemeRank(version Version) int {
	head, _, _ := strings.Cut(string(version), ".")
	year, err := strconv.Atoi(head)
	if err != nil || year < minPost26ReleaseYear {
		return 0
	}
	return 1
}
