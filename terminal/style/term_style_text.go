package style

import (
	"fmt"
	"strings"
	"time"

	"charm.land/glamour/v2"
	"charm.land/glamour/v2/ansi"
	"charm.land/glamour/v2/styles"
	"charm.land/lipgloss/v2"
)

// markdownImagePixels bounds the memory that decoding one Markdown image
// takes. It is above the size of a full-screen image on a 4K display.
const markdownImagePixels = 16_000_000

// DrawsInlineImage reports whether a rendered line carries an inline image
// sequence. Such a line has no printable width, so line-oriented cleanup must
// keep it rather than treat it as blank.
func DrawsInlineImage(line string) bool {
	return strings.Contains(line, "\x1b_G") || strings.Contains(line, "\x1bPq")
}

// Markdown renders Markdown with the theme's color choice and the output
// stream's capabilities. A width of zero falls back to the terminal width.
func (t Theme) Markdown(md string, maxWidth int, terminal Terminal) string {
	trimmed := strings.TrimSpace(md)
	if trimmed == "" {
		return ""
	}
	if maxWidth <= 0 {
		maxWidth = terminal.Width
	}
	if maxWidth <= 0 {
		maxWidth = DefaultTerminalWidth
	}

	options := []glamour.TermRendererOption{
		glamour.WithWordWrap(maxWidth),
	}
	if terminal.IsTTY {
		options = append(options, glamour.WithHyperlinkMode(ansi.HyperlinkModeInline))
		protocol := ResolveImageProtocol(terminal.Images, true)
		if protocol != ImagesOff {
			graphics := ansi.ImageProtocolKitty
			if protocol == ImagesSixel {
				graphics = ansi.ImageProtocolSixel
			}
			// An image taller than the screen cannot be seen whole, and an
			// extreme aspect ratio would otherwise reserve millions of rows.
			rows := terminal.Height
			if rows <= 0 {
				rows = DefaultTerminalHeight
			}
			// Remote image loading lets a hostile description request a local
			// address. The risk is low: descriptions come from public package
			// registries, requests carry no credentials, and the response is
			// only decoded as an image for the user's terminal, never executed
			// or sent back to the author. A blind request to a local service
			// remains possible, which this project accepts.
			options = append(
				options,
				glamour.WithImageProtocol(graphics),
				glamour.WithRemoteImages(),
				glamour.WithMaxImagePixels(markdownImagePixels),
				glamour.WithMaxImageSize(0, rows),
			)
		}
	}
	if t.colors {
		dark := terminal.Dark
		if terminal.background != nil {
			dark = terminal.background()
		}
		if dark {
			options = append(options, glamour.WithStandardStyle(styles.DarkStyle))
		} else {
			options = append(options, glamour.WithStandardStyle(styles.LightStyle))
		}
	} else {
		options = append(options, glamour.WithStyles(noColorMarkdownStyle()))
	}

	renderer, err := glamour.NewTermRenderer(options...)
	if err != nil {
		return trimmed
	}
	rendered, err := renderer.Render(trimmed)
	if err != nil {
		return trimmed
	}
	rendered = strings.TrimRight(rendered, "\n")
	lines := strings.Split(rendered, "\n")
	for i, line := range lines {
		if lipgloss.Width(line) > maxWidth {
			lines[i] = lipgloss.Wrap(line, maxWidth, "")
		}
	}
	return strings.Join(lines, "\n")
}

// noColorMarkdownStyle renders Markdown without color while keeping emphasis
// as terminal attributes. The stock notty style falls back to literal
// `**bold**` and `*italic*` markers, which contradicts --no-color keeping
// text attributes.
func noColorMarkdownStyle() ansi.StyleConfig {
	bold, italic, crossedOut := true, true, true
	cfg := styles.NoTTYStyleConfig
	cfg.Strong = ansi.StylePrimitive{Bold: &bold}
	cfg.Emph = ansi.StylePrimitive{Italic: &italic}
	cfg.Strikethrough = ansi.StylePrimitive{CrossedOut: &crossedOut}
	return cfg
}

func Capitalize(v any) string {
	s, ok := v.(string)
	if !ok {
		s = fmt.Sprintf("%v", v)
	}
	if len(s) == 0 {
		return ""
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func FormatBytesBinary(bytes int64) string {
	const (
		kib = 1024
		mib = kib * 1024
		gib = mib * 1024
	)
	switch {
	case bytes >= gib:
		return fmt.Sprintf("%.1f GiB", float64(bytes)/float64(gib))
	case bytes >= mib:
		return fmt.Sprintf("%.1f MiB", float64(bytes)/float64(mib))
	case bytes >= kib:
		return fmt.Sprintf("%.1f KiB", float64(bytes)/float64(kib))
	default:
		return fmt.Sprintf("%d B", bytes)
	}
}

func FormatBytesDecimal(bytes int64) string {
	const (
		kb = 1000
		mb = kb * 1000
		gb = mb * 1000
	)
	switch {
	case bytes >= gb:
		return fmt.Sprintf("%.1f GB", float64(bytes)/float64(gb))
	case bytes >= mb:
		return fmt.Sprintf("%.1f MB", float64(bytes)/float64(mb))
	case bytes >= kb:
		return fmt.Sprintf("%.1f KB", float64(bytes)/float64(kb))
	default:
		return fmt.Sprintf("%d B", bytes)
	}
}

func FormatTTL(t time.Time) string {
	remaining := time.Until(t)
	if remaining <= 0 {
		return "expired"
	}
	switch {
	case remaining >= 24*time.Hour:
		days := int(remaining.Hours() / 24)
		return fmt.Sprintf("expires in %dd", days)
	case remaining >= time.Hour:
		return fmt.Sprintf("expires in %dh", int(remaining.Hours()))
	default:
		return fmt.Sprintf("expires in %dm", int(remaining.Minutes()))
	}
}
