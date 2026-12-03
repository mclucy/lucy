package style

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"html"
	"image"
	"net/url"
	"regexp"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	extensionast "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/text"
)

// markdownImagePixels bounds the memory that decoding one Markdown image
// takes. It is above the size of a full-screen image on a 4K display.
const markdownImagePixels = 16_000_000

// htmlImageSource matches the src attribute of an HTML image. The renderer
// loads HTML images the same way it loads Markdown images.
var htmlImageSource = regexp.MustCompile(`(?i)<img[^>]+src=["']([^"']+)["']`)

var markdownParser = goldmark.New(
	goldmark.WithExtensions(extension.GFM, extension.DefinitionList),
)

// ImageSourcesSafe reports whether every image source is a data URI or an
// HTTP(S) URL. The renderer reads any other source from the filesystem. It
// does not fetch remote URLs, so they render as links.
func ImageSourcesSafe(markdown string) bool {
	for _, match := range htmlImageSource.FindAllStringSubmatch(markdown, -1) {
		if !safeImageSource(match[1]) {
			return false
		}
	}
	document := markdownParser.Parser().Parse(text.NewReader([]byte(markdown)))
	safe := true
	_ = ast.Walk(document, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		image, ok := node.(*ast.Image)
		if !entering || !ok {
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

// RemoteImageURLs lists the distinct HTTPS image URLs that EmbedImages can
// replace, in document order. It lists none when ImageSourcesSafe rejects the
// Markdown, because the renderer then draws no images.
func RemoteImageURLs(markdown string) []string {
	if !ImageSourcesSafe(markdown) {
		return nil
	}
	var urls []string
	seen := make(map[string]bool)
	for _, span := range remoteImageSpans([]byte(markdown)) {
		if !seen[span.url] {
			seen[span.url] = true
			urls = append(urls, span.url)
		}
	}
	return urls
}

// EmbedImages replaces each remote image source that has a data URI in
// dataURIs. Code is left unchanged.
func EmbedImages(markdown string, dataURIs map[string]string) string {
	if len(dataURIs) == 0 {
		return markdown
	}
	var embedded strings.Builder
	last := 0
	for _, span := range remoteImageSpans([]byte(markdown)) {
		data, ok := dataURIs[span.url]
		if !ok || span.start < last {
			continue
		}
		embedded.WriteString(markdown[last:span.start])
		embedded.WriteString(data)
		last = span.end
	}
	embedded.WriteString(markdown[last:])
	return embedded.String()
}

// ImageDataURI encodes an image as a data URI if the renderer can draw it. The
// renderer prints the source of an image that it cannot draw, and the source
// of an embedded image is its whole payload.
func ImageDataURI(data []byte) (string, error) {
	config, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return "", err
	}
	if config.Width*config.Height > markdownImagePixels {
		return "", fmt.Errorf("image has %dx%d pixels", config.Width, config.Height)
	}
	if _, _, err := image.Decode(bytes.NewReader(data)); err != nil {
		return "", err
	}
	return "data:image/" + format + ";base64," + base64.StdEncoding.EncodeToString(data), nil
}

// imageSpan locates the source of one remote image in the Markdown.
type imageSpan struct {
	url        string
	start, end int
}

// remoteImageSpans finds HTTPS image sources through the parsed document, so
// image syntax inside code is not matched. Sources that the Markdown escapes,
// or that a reference definition holds, are skipped and render as links. So
// are images in tables, which the renderer lists as links.
func remoteImageSpans(source []byte) []imageSpan {
	var spans []imageSpan
	add := func(raw string, start, end int) {
		parsed, err := url.Parse(raw)
		if err == nil && parsed.Scheme == "https" && parsed.Host != "" {
			spans = append(spans, imageSpan{url: raw, start: start, end: end})
		}
	}
	addHTML := func(segment text.Segment) {
		value := segment.Value(source)
		for _, match := range htmlImageSource.FindAllSubmatchIndex(value, -1) {
			raw := html.UnescapeString(string(value[match[2]:match[3]]))
			add(raw, segment.Start+match[2], segment.Start+match[3])
		}
	}
	document := markdownParser.Parser().Parse(text.NewReader(source))
	_ = ast.Walk(document, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch node := node.(type) {
		case *ast.Image:
			if start, ok := imageDestinationStart(source, node); ok && !insideTable(node) {
				add(string(node.Destination), start, start+len(node.Destination))
			}
			return ast.WalkSkipChildren, nil
		case *ast.HTMLBlock:
			for i := range node.Lines().Len() {
				addHTML(node.Lines().At(i))
			}
		case *ast.RawHTML:
			for i := range node.Segments.Len() {
				addHTML(node.Segments.At(i))
			}
		}
		return ast.WalkContinue, nil
	})
	return spans
}

func insideTable(node ast.Node) bool {
	for parent := node.Parent(); parent != nil; parent = parent.Parent() {
		if parent.Kind() == extensionast.KindTable {
			return true
		}
	}
	return false
}

// imageDestinationStart finds the destination of an inline image. It is the
// first "](" after the alt text, after optional whitespace and an opening
// angle bracket.
func imageDestinationStart(source []byte, image *ast.Image) (int, bool) {
	if image.Reference != nil || image.Pos() < 0 {
		return 0, false
	}
	altEnd := image.Pos() + len("![")
	_ = ast.Walk(image, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		if alt, ok := node.(*ast.Text); ok && entering {
			altEnd = max(altEnd, alt.Segment.Stop)
		}
		return ast.WalkContinue, nil
	})
	open := bytes.Index(source[altEnd:], []byte("]("))
	if open < 0 {
		return 0, false
	}
	start := altEnd + open + len("](")
	for start < len(source) && strings.IndexByte(" \t\r\n<", source[start]) >= 0 {
		start++
	}
	return start, bytes.HasPrefix(source[start:], image.Destination)
}
