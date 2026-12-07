// Package fileglob selects filesystem paths with shell-style patterns.
package fileglob

import (
	"errors"
	"fmt"
	"io/fs"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
)

// Entry is a path that a pattern selects.
type Entry struct {
	// Path is relative to the filesystem root and uses forward slashes.
	Path string
	// Dir reports whether Path is a directory.
	Dir bool
}

// ErrInvalidPattern marks a malformed pattern.
var ErrInvalidPattern = errors.New("invalid pattern")

// Match returns the entries below fsys that pattern selects, in walk order.
// A pattern that selects nothing returns an empty result and no error.
//
// The supported syntax is *, ?, character classes, and **. A directory is
// returned when the pattern selects it. A hidden path component needs an
// explicit dot in the matching pattern segment. The .lucy and .git
// directories are never returned.
func Match(fsys fs.FS, pattern string) ([]Entry, error) {
	matcher, err := newMatcher(pattern)
	if err != nil {
		return nil, err
	}
	entries := make([]Entry, 0)
	err = doublestar.GlobWalk(
		&prunedFS{FS: fsys, matcher: matcher},
		matcher.pattern,
		func(name string, entry fs.DirEntry) error {
			if !matcher.matches(name) {
				return nil
			}
			switch {
			case entry.IsDir():
				entries = append(entries, Entry{Path: name, Dir: true})
			case entry.Type().IsRegular():
				entries = append(entries, Entry{Path: name})
			}
			return nil
		},
		doublestar.WithFailOnIOErrors(),
		doublestar.WithNoFollow(),
	)
	if err != nil {
		return nil, err
	}
	return entries, nil
}

// MatchPaths returns the paths that pattern selects, in input order. MatchPaths
// does not read a filesystem, so a declared path that no longer exists still
// matches. The hidden and syntax rules are the same as Match.
func MatchPaths(pattern string, paths []string) ([]string, error) {
	matcher, err := newMatcher(pattern)
	if err != nil {
		return nil, err
	}
	matched := make([]string, 0, len(paths))
	for _, path := range paths {
		if matcher.matches(path) {
			matched = append(matched, path)
		}
	}
	return matched, nil
}

// matcher answers both filesystem walks and path lists with one parse of the
// pattern grammar. Its hidden rule mirrors the walk pruning, so the two entry
// points select the same paths.
type matcher struct {
	pattern string
}

func newMatcher(pattern string) (matcher, error) {
	matcher := matcher{pattern: globPattern(pattern)}
	if !doublestar.ValidatePattern(matcher.pattern) {
		return matcher, fmt.Errorf("%w %q", ErrInvalidPattern, pattern)
	}
	return matcher, nil
}

// couldMatchPrefix reports whether path can be a prefix of a path the pattern
// selects. A hidden component needs an explicit dot in the segment that
// matches it.
func (m matcher) couldMatchPrefix(path string) bool {
	if reservedPath(path) {
		return false
	}
	type position struct{ segment, component int }
	segments := strings.Split(m.pattern, "/")
	components := strings.Split(path, "/")
	memo := make(map[position]bool, len(segments)*len(components))
	var search func(segment, component int) bool
	search = func(segment, component int) bool {
		if component == len(components) {
			return true
		}
		at := position{segment: segment, component: component}
		if known, ok := memo[at]; ok {
			return known
		}
		selects := false
		if segment < len(segments) {
			switch {
			case segments[segment] == "**":
				selects = search(segment+1, component) ||
					!hiddenComponent(components[component]) &&
						search(segment, component+1)
			default:
				matched, err := doublestar.Match(segments[segment], components[component])
				selects = err == nil && matched &&
					(!hiddenComponent(components[component]) ||
						explicitDotSegment(segments[segment])) &&
					search(segment+1, component+1)
			}
		}
		memo[at] = selects
		return selects
	}
	return search(0, 0)
}

// matches reports whether the pattern selects name. Reserved paths never
// match, and every hidden component must be selected by an explicit dot.
func (m matcher) matches(name string) bool {
	if reservedPath(name) {
		return false
	}
	type position struct{ segment, component int }
	type outcome struct{ selects, known bool }
	segments := strings.Split(m.pattern, "/")
	components := strings.Split(name, "/")
	memo := make(map[position]outcome, len(segments)*len(components))
	var search func(segment, component int) bool
	search = func(segment, component int) bool {
		at := position{segment: segment, component: component}
		if result := memo[at]; result.known {
			return result.selects
		}
		selects := false
		switch {
		case segment == len(segments):
			selects = component == len(components)
		case segments[segment] == "**":
			selects = search(segment+1, component) ||
				component < len(components) &&
					!hiddenComponent(components[component]) &&
					search(segment, component+1)
		case component < len(components):
			matched, err := doublestar.Match(segments[segment], components[component])
			selects = err == nil && matched &&
				(!hiddenComponent(components[component]) ||
					explicitDotSegment(segments[segment])) &&
				search(segment+1, component+1)
		}
		memo[at] = outcome{selects: selects, known: true}
		return selects
	}
	return search(0, 0)
}

func hiddenComponent(component string) bool {
	return strings.HasPrefix(component, ".")
}

// explicitDotSegment reports whether a pattern segment selects a leading dot
// through a literal dot, an escaped dot, or a non-negated character class that
// includes one.
func explicitDotSegment(segment string) bool {
	if strings.HasPrefix(segment, ".") {
		return true
	}
	if strings.HasPrefix(segment, `\`) {
		return len(segment) > 1 && segment[1] == '.'
	}
	class := leadingCharacterClass(segment)
	if class == "" {
		return false
	}
	content := class[1 : len(class)-1]
	if strings.HasPrefix(content, "!") || strings.HasPrefix(content, "^") {
		return false
	}
	matched, err := doublestar.Match(class, ".")
	return err == nil && matched
}

// leadingCharacterClass returns the first character class of a pattern
// segment, including its brackets. It returns an empty string when the
// segment does not start with a character class.
func leadingCharacterClass(segment string) string {
	if !strings.HasPrefix(segment, "[") {
		return ""
	}
	index := 1
	if index < len(segment) && (segment[index] == '!' || segment[index] == '^') {
		index++
	}
	if index < len(segment) && segment[index] == ']' {
		index++
	}
	for ; index < len(segment); index++ {
		switch segment[index] {
		case '\\':
			index++
		case ']':
			return segment[:index+1]
		}
	}
	return ""
}
