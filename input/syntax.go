// Package input parses package request syntax.
//
// A request has the form "provider:name@version". Provider and version are
// optional. Its target ecosystem is selected separately by the caller.
package input

import (
	"errors"
	"fmt"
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
