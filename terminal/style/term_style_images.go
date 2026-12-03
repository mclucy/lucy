package style

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"html"
	"image"
	"net/url"
	"regexp"
	"slices"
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
	return imageSourcesSafe(imageSources([]byte(markdown)))
}

func imageSourcesSafe(sources []imageSource) bool {
	for _, source := range sources {
		if !safeImageSource(source.raw) {
			return false
		}
	}
	return true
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
	sources := imageSources([]byte(markdown))
	if !imageSourcesSafe(sources) {
		return nil
	}
	var urls []string
	seen := make(map[string]bool)
	for _, source := range sources {
		if source.embeddable() && !seen[source.url] {
			seen[source.url] = true
			urls = append(urls, source.url)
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
	sources := imageSources([]byte(markdown))
	slices.SortFunc(sources, func(a, b imageSource) int { return a.start - b.start })
	var embedded strings.Builder
	last := 0
	for _, source := range sources {
		data, ok := dataURIs[source.url]
		if !ok || !source.embeddable() || source.start < last {
			continue
		}
		embedded.WriteString(markdown[last:source.start])
		embedded.WriteString(data)
		last = source.end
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

// imageSource is one image that the renderer loads. The renderer loads raw;
// url is raw with HTML entities decoded. The span from start to end locates
// raw in the Markdown, and is empty when raw cannot be replaced.
type imageSource struct {
	raw, url   string
	start, end int
}

func (s imageSource) embeddable() bool {
	parsed, err := url.Parse(s.url)
	return s.end > s.start && err == nil && parsed.Scheme == "https" && parsed.Host != ""
}

// imageSources lists the images in the nodes that the renderer loads images
// from, so image syntax inside code is not matched. Sources that the Markdown
// escapes, or that a reference definition holds, cannot be replaced. Neither
// can images in tables, which the renderer lists as links.
func imageSources(source []byte) []imageSource {
	var sources []imageSource
	document := markdownParser.Parser().Parse(text.NewReader(source))
	_ = ast.Walk(document, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch node := node.(type) {
		case *ast.Image:
			destination := string(node.Destination)
			found := imageSource{raw: destination, url: destination}
			if start, ok := imageDestinationStart(source, node); ok && !insideTable(node) {
				found.start, found.end = start, start+len(destination)
			}
			sources = append(sources, found)
		case *ast.HTMLBlock:
			segments := node.Lines().Sliced(0, node.Lines().Len())
			if node.HasClosure() {
				segments = append(segments, node.ClosureLine)
			}
			sources = append(sources, htmlImageSources(source, segments)...)
		case *ast.RawHTML:
			segments := node.Segments.Sliced(0, node.Segments.Len())
			sources = append(sources, htmlImageSources(source, segments)...)
		}
		return ast.WalkContinue, nil
	})
	return sources
}

// htmlImageSources matches the joined text of an HTML node, as the renderer
// does, so a tag can span lines. A source maps back to the Markdown only when
// it lies in one segment.
func htmlImageSources(source []byte, segments []text.Segment) []imageSource {
	var joined []byte
	offsets := make([]int, len(segments))
	for i, segment := range segments {
		offsets[i] = len(joined)
		joined = append(joined, segment.Value(source)...)
	}
	var sources []imageSource
	for _, match := range htmlImageSource.FindAllSubmatchIndex(joined, -1) {
		raw := string(joined[match[2]:match[3]])
		found := imageSource{raw: raw, url: html.UnescapeString(raw)}
		for i, segment := range segments {
			at := match[2] - offsets[i] - segment.Padding
			if at >= 0 && match[3] <= offsets[i]+segment.Len() {
				found.start = segment.Start + at
				found.end = found.start + len(raw)
				break
			}
		}
		sources = append(sources, found)
	}
	return sources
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
