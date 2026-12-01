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
// an omitted version becomes VersionAny. Whitespace around the request and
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

func ToProjectName(s string) catalog.Name {
	var name strings.Builder
	separator := false
	for _, r := range strings.TrimSpace(s) {
		if r == '_' || unicode.IsSpace(r) {
			separator = name.Len() > 0
			continue
		}
		if separator {
			name.WriteByte('-')
			separator = false
		}
		name.WriteRune(unicode.ToLower(r))
	}
	return catalog.Name(name.String())
}

// Slug joins the ASCII letter and digit runs of s with hyphens, producing one
// lowercase path segment.
func Slug(s string) string {
	var slug strings.Builder
	separator := false
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			if separator && slug.Len() > 0 {
				slug.WriteByte('-')
			}
			slug.WriteRune(r)
			separator = false
			continue
		}
		separator = true
	}
	return slug.String()
}

func parseProvider(s string) (catalog.Provider, string, error) {
	colon := strings.IndexByte(s, ':')
	if colon < 0 {
		return catalog.ProviderUnspecified, s, nil
	}
	key := strings.TrimSpace(s[:colon])
	provider, ok := catalog.ParseProvider(strings.ToLower(key))
	if !ok || provider == catalog.ProviderUnspecified {
		return catalog.ProviderUnknown, "", fmt.Errorf("%w: unknown provider %q", ESyntax, key)
	}
	return provider, s[colon+1:], nil
}
