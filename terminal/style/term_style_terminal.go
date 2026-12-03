package style

import (
	"fmt"
	"io"
	"os"
	"strings"
	"sync"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/term"
)

// Conventional geometry when the stream cannot report its own size.
const (
	DefaultTerminalWidth  = 80
	DefaultTerminalHeight = 24
)

// ImageProtocol selects the graphics protocol for inline Markdown images.
type ImageProtocol int

const (
	// ImagesAuto detects the protocol from the terminal environment.
	ImagesAuto ImageProtocol = iota
	// ImagesOff keeps images as styled text and links.
	ImagesOff
	// ImagesKitty uses the Kitty graphics protocol.
	ImagesKitty
	// ImagesSixel uses the Sixel graphics format.
	ImagesSixel
)

// ParseImageProtocol reads the protocol named by a flag value.
func ParseImageProtocol(raw string) (ImageProtocol, error) {
	switch raw {
	case "auto":
		return ImagesAuto, nil
	case "off":
		return ImagesOff, nil
	case "kitty":
		return ImagesKitty, nil
	case "sixel":
		return ImagesSixel, nil
	default:
		return ImagesAuto, fmt.Errorf("want auto, off, kitty, or sixel, got %q", raw)
	}
}

func (p ImageProtocol) String() string {
	switch p {
	case ImagesOff:
		return "off"
	case ImagesKitty:
		return "kitty"
	case ImagesSixel:
		return "sixel"
	default:
		return "auto"
	}
}

// ResolveImageProtocol selects the protocol when detection is requested.
// Unsupported terminals keep images as links.
func ResolveImageProtocol(requested ImageProtocol, tty bool) ImageProtocol {
	if requested != ImagesAuto {
		return requested
	}
	if !tty {
		return ImagesOff
	}
	term := strings.ToLower(os.Getenv("TERM"))
	program := strings.ToLower(os.Getenv("TERM_PROGRAM"))
	if strings.Contains(term, "kitty") ||
		os.Getenv("KITTY_WINDOW_ID") != "" ||
		program == "kitty" || program == "ghostty" || program == "wezterm" {
		return ImagesKitty
	}
	if strings.Contains(term, "sixel") ||
		program == "contour" || program == "foot" || program == "mlterm" ||
		term == "foot" || term == "foot-extra" {
		return ImagesSixel
	}
	return ImagesOff
}

// Terminal describes the capabilities of one output stream. Presentation that
// renders to a stream derives its geometry and terminal state from that
// stream alone, never from a package-level snapshot.
type Terminal struct {
	Width      int
	Height     int
	IsTTY      bool
	Dark       bool
	Images     ImageProtocol
	background func() bool
}

// DetectTerminals detects geometry immediately and queries the background only
// when colored Markdown needs it. Streams on the same terminal share a query.
func DetectTerminals(input io.Reader, stdout, stderr io.Writer) (Terminal, Terminal) {
	out := detectTerminal(input, stdout)
	errOut := detectTerminal(input, stderr)
	if out.background != nil && errOut.background != nil {
		outFile := stdout.(*os.File)
		errFile := stderr.(*os.File)
		outInfo, outErr := outFile.Stat()
		errInfo, errErr := errFile.Stat()
		if outErr == nil && errErr == nil && os.SameFile(outInfo, errInfo) {
			errOut.background = out.background
		}
	}
	return out, errOut
}

func detectTerminal(input io.Reader, w io.Writer) Terminal {
	detected := Terminal{
		Width:  DefaultTerminalWidth,
		Height: DefaultTerminalHeight,
		Dark:   true,
	}
	file, ok := w.(*os.File)
	if !ok || !term.IsTerminal(file.Fd()) {
		return detected
	}
	detected.IsTTY = true
	if width, height, err := term.GetSize(file.Fd()); err == nil {
		if width > 0 {
			detected.Width = width
		}
		if height > 0 {
			detected.Height = height
		}
	}
	if terminalInput, ok := input.(*os.File); ok && term.IsTerminal(terminalInput.Fd()) {
		detected.background = sync.OnceValue(func() bool {
			return lipgloss.HasDarkBackground(terminalInput, file)
		})
	}
	return detected
}
