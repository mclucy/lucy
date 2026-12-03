package style

import (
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

// InlineImagesOnly reports whether every image the Markdown references is
// embedded as a data URI. The renderer reads local paths and fetches remote
// URLs without a destination guard, so it may draw only embedded bytes.
func InlineImagesOnly(markdown string) bool {
	for _, match := range htmlImageSource.FindAllStringSubmatch(markdown, -1) {
		if !inlineImageSource(match[1]) {
			return false
		}
	}
	document := markdownParser.Parser().Parse(text.NewReader([]byte(markdown)))
	inline := true
	_ = ast.Walk(document, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		image, ok := node.(*ast.Image)
		if !ok {
			return ast.WalkContinue, nil
		}
		if !inlineImageSource(string(image.Destination)) {
			inline = false
			return ast.WalkStop, nil
		}
		return ast.WalkContinue, nil
	})
	return inline
}

func inlineImageSource(source string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(source)), "data:")
}
