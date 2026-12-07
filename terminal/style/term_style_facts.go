package style

import (
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// FactTable builds one document's facts. Sections are separated by a blank
// line and share one label column.
type FactTable struct {
	sections [][]factRow
}

type factRow struct {
	key   string
	value string
	fit   func(width int) string
}

// Section starts a new group of rows.
func (t *FactTable) Section() {
	t.sections = append(t.sections, nil)
}

// Add appends a row with a fixed value.
func (t *FactTable) Add(key, value string) {
	t.add(factRow{key: key, value: value})
}

// AddFitted appends a row whose value is fitted to the value column width.
func (t *FactTable) AddFitted(key string, value func(width int) string) {
	t.add(factRow{key: key, fit: value})
}

func (t *FactTable) add(row factRow) {
	if len(t.sections) == 0 {
		t.Section()
	}
	last := len(t.sections) - 1
	t.sections[last] = append(t.sections[last], row)
}

// UnwrappedWidth returns the width that renders every fitted value without
// wrapping, so piped output keeps a URL or path on one line.
func (t *FactTable) UnwrappedWidth(width int) int {
	keyWidth := t.keyWidth()
	valueWidth := 0
	for _, section := range t.sections {
		for _, row := range section {
			value := row.value
			if row.fit != nil {
				value = row.fit(1 << 20)
			}
			for _, line := range strings.Split(value, "\n") {
				valueWidth = max(valueWidth, ansi.StringWidth(line))
			}
		}
	}
	return max(width, keyWidth+2+valueWidth)
}

func (t *FactTable) keyWidth() int {
	keyWidth := 0
	for _, section := range t.sections {
		for _, row := range section {
			keyWidth = max(keyWidth, ansi.StringWidth(row.key))
		}
	}
	return keyWidth
}

// Render lays the table out with one label column.
func (t *FactTable) Render(width int, theme Theme) string {
	keyWidth := t.keyWidth()
	keyWidth = min(keyWidth, max(1, width/3))
	valueWidth := max(1, width-keyWidth-2)
	indent := strings.Repeat(" ", keyWidth+2)

	var output strings.Builder
	for _, section := range t.sections {
		if len(section) == 0 {
			continue
		}
		if output.Len() > 0 {
			output.WriteByte('\n')
		}
		for _, row := range section {
			value := row.value
			if row.fit != nil {
				value = row.fit(valueWidth)
			}
			key := TruncateMiddle(row.key, keyWidth)
			for i, line := range strings.Split(lipgloss.Wrap(value, valueWidth, ""), "\n") {
				prefix := indent
				if i == 0 {
					prefix = theme.Key(key) +
						strings.Repeat(" ", keyWidth-ansi.StringWidth(key)+2)
				}
				if output.Len() > 0 {
					output.WriteByte('\n')
				}
				output.WriteString(strings.TrimRight(prefix+line, " \t\r"))
			}
		}
	}
	return output.String()
}
