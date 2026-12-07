// Package docs supplies the documentation pages embedded in lucy.
package docs

import (
	"cmp"
	"embed"
	"io/fs"
	"slices"
	"strings"
)

// sources are the tracked page files embedded in every build.
//
//go:embed *.mdx agents/*.mdx commands/*.mdx file-tracking/*.mdx
var sources embed.FS

// Page is one documentation page. Slug is the page path without the .mdx suffix.
type Page struct {
	Slug    string
	Content []byte
}

// Load returns the embedded pages sorted by slug.
func Load() ([]Page, error) {
	var pages []Page
	err := fs.WalkDir(sources, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		// Drafts are not pages.
		if !strings.HasSuffix(name, ".mdx") || strings.HasSuffix(name, ".draft.mdx") {
			return nil
		}
		content, err := sources.ReadFile(name)
		if err != nil {
			return err
		}
		pages = append(pages, Page{Slug: strings.TrimSuffix(name, ".mdx"), Content: content})
		return nil
	})
	if err != nil {
		return nil, err
	}
	slices.SortFunc(pages, func(a, b Page) int { return cmp.Compare(a.Slug, b.Slug) })
	return pages, nil
}
