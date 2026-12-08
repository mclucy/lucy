// Package input parses package request syntax.
//
// A request has the form "provider:name@version". Provider and version are
// optional. Its target ecosystem is selected separately by the caller.
package input

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"

	"github.com/mclucy/lucy/catalog"
	versionpkg "github.com/mclucy/lucy/version"
)

var ESyntax = errors.New("invalid syntax")

// Parse parses provider:name@version. An omitted provider lets routing choose;
// an omitted version becomes version.Any. Whitespace around the request and
// around each part is ignored. The ecosystem remains unspecified until install
// planning.
func Parse(s string) (catalog.VersionedRef, error) {
	identifier, rawVersion, hasVersion := strings.Cut(strings.TrimSpace(s), "@")
	provider, rawName, err := parseProvider(identifier)
	if err != nil {
		return catalog.VersionedRef{}, err
	}
	name := strings.TrimSpace(rawName)
	if name == "" {
		return catalog.VersionedRef{}, ESyntax
	}
	version := versionpkg.Any
	if hasVersion {
		version = versionpkg.Version(strings.TrimSpace(rawVersion))
		if version == "" || version == versionpkg.None ||
			strings.Contains(string(version), "@") {
			return catalog.VersionedRef{}, ESyntax
		}
	}
	return catalog.VersionedRef{
		Name: catalog.Name(name), Provider: provider,
		Version: version,
	}, nil
}

// ProjectNameCandidates lists the spellings a provider may try for a written
// project name, most literal first: the trimmed name, its slug form, and the
// slug form with underscores instead of hyphens. A provider tries them in
// order and stops at the first hit, so an exact upstream identifier always
// wins and a separator variant is used only after the written spelling misses.
// A name of ASCII letters and digits is an opaque project ID and is returned
// verbatim: changing its case could address a different project.
func ProjectNameCandidates(s string) []catalog.Name {
	written := catalog.Name(strings.TrimSpace(s))
	if isProjectID(written.String()) {
		return []catalog.Name{written}
	}
	candidates := []catalog.Name{written}
	slug := ToProjectName(written.String())
	for _, candidate := range []catalog.Name{
		slug,
		catalog.Name(strings.ReplaceAll(slug.String(), "-", "_")),
	} {
		if candidate == "" || slices.Contains(candidates, candidate) {
			continue
		}
		candidates = append(candidates, candidate)
	}
	return candidates
}

// isProjectID reports whether name consists only of ASCII letters and digits.
// A lowercase slug can share that shape, but lowercasing it changes nothing,
// so the rule only prevents case changes on input that may be an ID.
func isProjectID(name string) bool {
	if name == "" {
		return false
	}
	for _, r := range name {
		if !asciiAlphanumeric(r) {
			return false
		}
	}
	return true
}

// ToProjectName lowercases a project name and replaces each run of spaces and
// underscores with one hyphen, so spelling variants compare equal. Other
// punctuation is preserved: names may also be Maven coordinates or provider
// paths such as "owner/name".
func ToProjectName(s string) catalog.Name {
	return catalog.Name(normalizeName(s, '-', func(r rune) bool {
		return r == '_' || unicode.IsSpace(r)
	}))
}

// Slug joins the ASCII letter and digit runs of s with hyphens, producing one
// lowercase path segment.
func Slug(s string) string {
	return normalizeName(s, '-', func(r rune) bool {
		return !asciiAlphanumeric(r)
	})
}

// UnicodeSlug preserves non-ASCII letters and digits in a project slug.
func UnicodeSlug(s string) string {
	return normalizeName(s, '-', func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
}

// PythonName gives the lookup alias for a Python package. Try its literal ID first.
func PythonName(s string) string {
	return normalizeName(s, '_', func(r rune) bool {
		return r == '-' || r == '_' || r == '.' || unicode.IsSpace(r)
	})
}

func normalizeName(s string, separator byte, separates func(rune) bool) string {
	var name strings.Builder
	var pending bool
	for _, r := range s {
		r = unicode.ToLower(r)
		if separates(r) {
			pending = name.Len() != 0
			continue
		}
		if pending {
			name.WriteByte(separator)
			pending = false
		}
		name.WriteRune(r)
	}
	return name.String()
}

func asciiAlphanumeric(r rune) bool {
	return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9'
}

func parseProvider(s string) (catalog.Provider, string, error) {
	colon := strings.IndexByte(s, ':')
	if colon < 0 {
		return catalog.ProviderUnspecified, s, nil
	}
	key := strings.TrimSpace(s[:colon])
	provider, ok := catalog.ParseProvider(key)
	if !ok || provider == catalog.ProviderUnspecified {
		return catalog.ProviderUnknown, "", fmt.Errorf("%w: unknown provider %q", ESyntax, key)
	}
	return provider, s[colon+1:], nil
}
