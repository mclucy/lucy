package terminal

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/mclucy/lucy/terminal/style"
)

func FoldHint(hidden int, theme style.Theme) string {
	return theme.Muted(fmt.Sprintf("… %d more, use --long to expand", hidden))
}

func FoldLinesHint(hidden int, theme style.Theme) string {
	return theme.Muted(fmt.Sprintf("… %d more lines, use --long to expand", hidden))
}

// BlankLine reports whether a rendered line holds only styling and padding.
// Inline images draw nothing printable but still occupy the line.
func BlankLine(line string) bool {
	return strings.TrimSpace(ansi.Strip(line)) == "" &&
		!style.DrawsInlineImage(line)
}

// CenterElide keeps both ends of prose and prefers complete paragraphs.
// The budget includes the omission marker; long output bypasses this function.
func CenterElide(text string, budget int, theme style.Theme) string {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	if budget < 3 || len(lines) <= budget {
		return text
	}
	head := (budget - 1 + 1) / 2
	tail := len(lines) - (budget - 1 - head)
	// Move cuts outward from the omitted range to the nearest paragraph edge.
	// Keeping an image and the rows reserved beneath it can exceed the budget.
	for head > 1 && !BlankLine(lines[head]) {
		head--
	}
	for tail < len(lines)-1 && !BlankLine(lines[tail-1]) {
		tail++
	}
	if head == 1 && tail == len(lines)-1 {
		// A single paragraph has no internal boundary; retain readable ends.
		head = budget / 2
		tail = len(lines) - (budget - 1 - head)
	}
	for head > 0 && BlankLine(lines[head-1]) {
		head--
	}
	for tail < len(lines) && BlankLine(lines[tail]) {
		tail++
	}
	// Keep every image the head keeps together with the rows reserved beneath
	// it, and pull in an image sitting right after the cut, so the fold hint
	// cannot overprint it.
	for {
		lastImage := -1
		for i := head - 1; i >= 0; i-- {
			if style.DrawsInlineImage(lines[i]) {
				lastImage = i
				break
			}
		}
		if lastImage >= 0 {
			grown := false
			for head < len(lines) && BlankLine(lines[head]) {
				head++
				grown = true
			}
			if grown {
				continue
			}
		}
		next := head
		for next < len(lines) && BlankLine(lines[next]) {
			next++
		}
		if next >= len(lines) || !style.DrawsInlineImage(lines[next]) {
			break
		}
		head = next + 1
	}
	tail = min(max(tail, head), len(lines))
	if head >= len(lines) || head == tail {
		return text
	}
	visible := append([]string{}, lines[:head]...)
	visible = append(visible, FoldLinesHint(tail-head, theme))
	visible = append(visible, lines[tail:]...)
	return strings.Join(visible, "\n")
}

// TruncateMiddle preserves a path or reference's identifying suffix.
func TruncateMiddle(text string, width int) string {
	length := ansi.StringWidth(text)
	if width <= 0 {
		return ""
	}
	if length <= width {
		return text
	}
	if width == 1 {
		return "…"
	}
	left := (width - 1) / 2
	right := width - 1 - left
	prefix := ansi.Cut(text, 0, left)
	suffix := ansi.Cut(text, length-right, length)
	prefixWidth, suffixWidth := ansi.StringWidth(prefix), ansi.StringWidth(suffix)
	for prefixWidth+1+suffixWidth > width {
		if left > 0 {
			left--
			prefix = ansi.Cut(text, 0, left)
			prefixWidth = ansi.StringWidth(prefix)
		} else {
			right--
			suffix = ansi.Cut(text, length-right, length)
			suffixWidth = ansi.StringWidth(suffix)
		}
	}
	return prefix + "…" + suffix
}

// DisplayPath uses workspace-relative paths, then the user's home shorthand.
func DisplayPath(root, path string) string {
	if path == "" {
		return ""
	}
	if !filepath.IsAbs(path) {
		return filepath.ToSlash(filepath.Clean(path))
	}
	if relative, err := filepath.Rel(root, path); err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return filepath.ToSlash(relative)
	}
	if home, err := os.UserHomeDir(); err == nil {
		if relative, err := filepath.Rel(home, path); err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
			if relative == "." {
				return "~"
			}
			return "~/" + filepath.ToSlash(relative)
		}
	}
	return filepath.ToSlash(path)
}
