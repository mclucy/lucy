package style

import (
	"net/url"
	"regexp"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/text"
)

// htmlImageSource matches the src attribute of an HTML image. The renderer
// loads HTML images the same way it loads Markdown images.
var htmlImageSource = regexp.MustCompile(`(?i)<img[^>]+src=["']([^"']+)["']`)

var markdownParser = goldmark.New(
	goldmark.WithExtensions(extension.GFM, extension.DefinitionList),
)

// ImageSourcesSafe reports whether every image source is a data URI or an
// HTTP(S) URL. Local paths are rejected because the renderer would read them
// from the filesystem; remote URLs are inert while remote loading stays off.
func ImageSourcesSafe(markdown string) bool {
	for _, match := range htmlImageSource.FindAllStringSubmatch(markdown, -1) {
		if !safeImageSource(match[1]) {
			return false
		}
	}
	document := markdownParser.Parser().Parse(text.NewReader([]byte(markdown)))
	safe := true
	_ = ast.Walk(document, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		image, ok := node.(*ast.Image)
		if !ok {
			return ast.WalkContinue, nil
		}
		if !safeImageSource(string(image.Destination)) {
			safe = false
			return ast.WalkStop, nil
		}
		return ast.WalkContinue, nil
	})
	return safe
}

func safeImageSource(source string) bool {
	parsed, err := url.Parse(strings.TrimSpace(source))
	if err != nil {
		return false
	}
	switch strings.ToLower(parsed.Scheme) {
	case "data", "http", "https":
		return true
	default:
		return false
	}
}
