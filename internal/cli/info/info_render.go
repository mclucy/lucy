package info

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/mclucy/lucy/terminal/style"
)

// Markdown renderers emit OSC 8 links for every parsed link. Keep only HTTP(S)
// targets clickable and expose rejected targets as text. Images that render as
// links to data URIs are dropped, because the target carries the payload.
var infoRenderHyperlink = regexp.MustCompile("\x1b\\]8;[^\x07\x1b]*(?:\x07|\x1b\\\\)")

func infoRenderFilterHyperlinks(rendered string, tty bool) string {
	if !tty {
		return infoRenderHyperlink.ReplaceAllString(rendered, "")
	}
	var pending string
	var kept bool
	return infoRenderHyperlink.ReplaceAllStringFunc(rendered, func(seq string) string {
		target := infoRenderHyperlinkTarget(seq)
		if target == "" {
			if pending != "" {
				url := pending
				pending = ""
				return " " + url
			}
			if kept {
				kept = false
				return seq
			}
			return ""
		}
		if strings.HasPrefix(target, "data:") {
			return ""
		}
		if _, safe := infoRenderSafeURL(target); safe {
			kept = true
			return seq
		}
		pending = target
		return ""
	})
}

func infoRenderHyperlinkTarget(seq string) string {
	body := strings.TrimSuffix(strings.TrimSuffix(seq, "\x07"), "\x1b\\")
	_, target, ok := strings.Cut(strings.TrimPrefix(body, "\x1b]8;"), ";")
	if !ok {
		return ""
	}
	return target
}

const (
	infoRenderDefaultWidth        = 80
	infoRenderFallbackHeight      = 24
	infoRenderDefaultLinks        = 4
	infoRenderDefaultDependencies = 5
	infoRenderDefaultBuilds       = 5
	infoRenderLongBuilds          = 10
	infoRenderDescriptionMinLines = 3
	infoRenderDescriptionMaxLines = 24
	infoRenderEntryMinHeight      = 8
	infoRenderIndent              = "  "

	infoRenderUnknownDependencies = "unknown (not reported by this source)"
)

// renderInfoDocument renders the human info view from the same document that
// produces JSON. Warnings stay in the document and reach the user through the
// command's warning stream, matching the status view.
func renderInfoDocument(
	document infoDocument,
	long bool,
	root string,
	theme style.Theme,
	terminal style.Terminal,
) string {
	width := terminal.Width
	if width <= 0 {
		width = infoRenderDefaultWidth
	}
	entries := document.entries()
	if len(entries) == 0 {
		return ""
	}
	height := terminal.Height
	if !terminal.IsTTY || height <= 0 {
		height = infoRenderFallbackHeight
	}
	share := max(infoRenderEntryMinHeight, height/len(entries))

	file := ""
	if raw := document.file(); raw != "" {
		file = style.DisplayPath(root, raw)
	}
	blocks := make([]string, 0, len(entries))
	for index, entry := range entries {
		entryFile := ""
		if index == 0 {
			entryFile = file
		}
		blocks = append(blocks, renderInfoEntry(entry, long, width,
			terminal.IsTTY, share, root, entryFile, theme, terminal))
	}
	return infoRenderTrim(strings.Join(blocks, "\n\n"))
}

func renderInfoEntry(
	entry infoEntry,
	long bool,
	width int,
	tty bool,
	height int,
	root string,
	file string,
	theme style.Theme,
	terminal style.Terminal,
) string {
	common := entry.common()
	title := common.Title
	if title == "" {
		title = common.Ref
	}
	if title == "" {
		title = entry.identityName()
	}
	if title == "" {
		title = "unnamed"
	}
	titleLines := strings.Split(lipgloss.Wrap(title, width, ""), "\n")
	for i := range titleLines {
		titleLines[i] = theme.Accent(titleLines[i])
	}
	var summaryLines []string
	if common.Summary != "" && common.Summary != title {
		wrapped := lipgloss.Wrap(common.Summary, width, "")
		summaryLines = strings.Split(wrapped, "\n")
	}

	var table style.FactTable
	table.Section()
	infoRenderEntryFacts(&table, entry, long, tty, root, file, theme)
	facts := infoRenderFacts(&table, width, tty, theme)
	var factLines []string
	if facts != "" {
		factLines = strings.Split(facts, "\n")
	}

	lines := make([]string, 0, len(titleLines)+len(summaryLines)+len(factLines)+8)
	lines = append(lines, titleLines...)
	lines = append(lines, summaryLines...)
	if len(factLines) > 0 {
		lines = append(lines, "")
		lines = append(lines, factLines...)
	}
	description := infoRenderDescription(common.Description, width, long, height-len(lines)-2, theme, terminal)
	if description != "" {
		lines = append(lines, "", theme.Accent("About"))
		lines = append(lines, infoRenderIndentLines(description)...)
	}
	return strings.Join(lines, "\n")
}

// infoAddFact appends a row with a fixed value, skipping an empty value.
func infoAddFact(table *style.FactTable, key, value string) {
	if value != "" {
		table.Add(key, value)
	}
}

// infoRenderFacts renders the table at a width that keeps every piped value on
// one line, so a URL or path is never broken by terminal-width wrapping.
func infoRenderFacts(
	table *style.FactTable,
	width int,
	tty bool,
	theme style.Theme,
) string {
	if !tty {
		width = table.UnwrappedWidth(width)
	}
	return table.Render(width, theme)
}

func infoRenderEntryFacts(
	table *style.FactTable,
	entry infoEntry,
	long bool,
	tty bool,
	root string,
	file string,
	theme style.Theme,
) {
	common := entry.common()
	if file != "" {
		table.AddFitted("File", func(width int) string {
			return ansi.Wrap(file, width, "/-_.")
		})
	}
	ref := infoClean(common.Ref, infoTextLine)
	if ref != "" {
		table.AddFitted("Ref", func(width int) string {
			return ansi.Wrap(ref, width, ":@-/")
		})
	}
	project, isProject := entry.(infoProjectEntry)
	if isProject && project.Installed != nil {
		installed := project.Installed
		table.AddFitted("Installed", func(width int) string {
			return infoRenderInstalled(installed, ref, width, root)
		})
	}
	if long {
		infoAddFact(table, "License", common.License)
		infoAddFact(table, "Authors", infoRenderAuthors(common.Authors, tty, theme))
	}
	if isProject {
		infoAddFact(table, "Builds", infoRenderBuilds(project.Builds, long, theme))
		infoAddFact(table, "Needs", theme.Muted(infoRenderUnknownDependencies))
	} else {
		infoRenderArchiveFacts(table, entry.(infoArchiveEntry), long, theme)
	}
	if links := infoRenderLinkCandidates(common.Links, long); len(links) > 0 {
		table.AddFitted("Links", func(width int) string {
			return infoRenderLinks(links, long, width, tty, theme)
		})
	}
}

func infoRenderArchiveFacts(table *style.FactTable, entry infoArchiveEntry, long bool, theme style.Theme) {
	if long {
		identity := strings.TrimSpace(entry.Identity.Name + " " + entry.Identity.Version)
		infoAddFact(table, "Identity", infoRenderQualified(identity, []string{
			entry.Identity.Provider,
			entry.Identity.Ecosystem,
		}))
		if upstream := entry.Upstream; upstream != nil {
			details := []string{upstream.Version}
			infoAddFact(table, "Upstream", infoRenderQualified(upstream.Ref, details))
		}
	}
	needs := "none"
	if len(entry.Needs) > 0 {
		needs = infoRenderDependencyValue(entry.Needs, long, theme)
	}
	infoAddFact(table, "Needs", needs)
	if len(entry.Optional) > 0 {
		infoAddFact(table, "Optional", infoRenderDependencyValue(entry.Optional, long, theme))
	}
	if !long {
		return
	}
	groups := []struct {
		key       string
		placement infoDependencyPlacement
	}{
		{"Bundled", infoDependencyBundledPlacement},
		{"Server", infoDependencyServerPlacement},
		{"Dependencies", infoDependencyConflictPlacement},
	}
	for _, group := range groups {
		deps := infoRenderDependenciesAt(entry.Dependencies, group.placement)
		if len(deps) > 0 {
			value := infoRenderDependencyValue(deps, true, theme)
			infoAddFact(table, group.key, value)
		}
	}
}

func infoRenderInstalled(installed *infoInstalled, entryRef string, valueWidth int, root string) string {
	ref := infoClean(installed.Ref, infoTextLine)
	if ref == entryRef {
		ref = ""
	}
	head := installed.Version
	if ref != "" {
		if head == "" {
			head = ref
		} else {
			head += " (" + ref + ")"
		}
	}
	path := style.DisplayPath(root, installed.Path)
	if path != "" {
		path = ansi.Wrap(path, valueWidth, "/-_.")
	}
	switch {
	case head != "" && path != "":
		return head + "\n" + path
	case head != "":
		return head
	case path != "":
		return path
	default:
		return "yes"
	}
}

// infoRenderQualified appends " (details)" to a head, skipping empty parts.
func infoRenderQualified(head string, details []string) string {
	kept := make([]string, 0, len(details))
	for _, detail := range details {
		if detail != "" {
			kept = append(kept, detail)
		}
	}
	switch {
	case len(kept) == 0:
		return head
	case head == "":
		return strings.Join(kept, ", ")
	default:
		return head + " (" + strings.Join(kept, ", ") + ")"
	}
}

func infoRenderAuthors(authors []infoAuthor, tty bool, theme style.Theme) string {
	lines := make([]string, 0, len(authors))
	for _, author := range authors {
		if author.Name == "" {
			continue
		}
		line := author.Name
		if author.Role != "" {
			line += " (" + author.Role + ")"
		}
		if author.URL != "" {
			link := author.URL
			if safe, ok := infoRenderSafeURL(author.URL); ok && tty {
				link = ansi.SetHyperlink(safe) + theme.Link(author.URL) +
					ansi.ResetHyperlink()
			}
			line += "  " + link
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

// infoRenderDependenciesAt selects the dependencies in one placement group.
func infoRenderDependenciesAt(
	dependencies []infoDependency,
	placement infoDependencyPlacement,
) []infoDependency {
	var matches []infoDependency
	for _, dependency := range dependencies {
		if dependency.placement() == placement {
			matches = append(matches, dependency)
		}
	}
	return matches
}

func infoRenderDependencyValue(dependencies []infoDependency, long bool, theme style.Theme) string {
	lines := make([]string, 0, len(dependencies)+1)
	for _, dependency := range dependencies {
		lines = append(lines, infoRenderDependency(dependency, long))
	}
	hidden := 0
	if !long && len(lines) > infoRenderDefaultDependencies {
		hidden = len(lines) - infoRenderDefaultDependencies
		lines = lines[:infoRenderDefaultDependencies]
	}
	if hidden > 0 {
		lines = append(lines, style.FoldHint(hidden, theme))
	}
	return strings.Join(lines, "\n")
}

// infoRenderBuilds bounds the human view, even with --long.
func infoRenderBuilds(builds []infoBuild, long bool, theme style.Theme) string {
	if len(builds) == 0 {
		return ""
	}
	visible := infoBuildsNewestFirst(builds)
	limit := infoRenderDefaultBuilds
	if long {
		limit = infoRenderLongBuilds
	}
	hidden := 0
	if len(visible) > limit {
		hidden = len(visible) - limit
		visible = visible[:limit]
	}
	lines := make([]string, 0, len(visible)+1)
	for _, build := range visible {
		lines = append(lines, infoRenderBuildLine(build))
	}
	if hidden > 0 {
		if long {
			lines = append(lines, theme.Muted(fmt.Sprintf(
				"… %d more builds, see --json for the complete list", hidden,
			)))
		} else {
			lines = append(lines, style.FoldHint(hidden, theme))
		}
	}
	return strings.Join(lines, "\n")
}

func infoRenderBuildLine(build infoBuild) string {
	version := build.Version
	if version == "" {
		version = "unknown version"
	}
	notes := make([]string, 0, 4)
	if build.Channel != "" {
		notes = append(notes, build.Channel)
	}
	if len(build.GameVersions) > 0 {
		notes = append(notes, strings.Join(build.GameVersions, ", "))
	} else {
		notes = append(notes, "Minecraft version unknown")
	}
	if len(build.Loaders) > 0 {
		notes = append(notes, strings.Join(build.Loaders, ", "))
	} else {
		notes = append(notes, "loaders unknown")
	}
	if build.Published.IsZero() {
		notes = append(notes, "published unknown")
	} else {
		notes = append(notes, build.Published.Format("2006-01-02"))
	}
	return version + " (" + strings.Join(notes, ", ") + ")"
}

func infoRenderDependency(dependency infoDependency, long bool) string {
	base := dependency.base()
	ref := base.Ref
	if ref == "" {
		ref = "unknown"
	}
	if !long {
		return ref
	}
	notes := make([]string, 0, 3)
	if base.Constraint != "" {
		notes = append(notes, base.Constraint)
	}
	notes = append(notes, dependency.labels()...)
	if len(notes) == 0 {
		return ref
	}
	return ref + " (" + strings.Join(notes, ", ") + ")"
}

func infoRenderLinkCandidates(links []infoLink, long bool) []infoLink {
	var candidates []infoLink
	for _, link := range links {
		if infoClean(link.base().URL, infoTextLine) == "" {
			continue
		}
		if !long {
			if _, funding := link.(infoLinkFunding); funding {
				continue
			}
		}
		candidates = append(candidates, link)
	}
	return candidates
}

func infoRenderLinks(links []infoLink, long bool, valueWidth int, tty bool, theme style.Theme) string {
	visible := links
	hidden := 0
	if !long && len(visible) > infoRenderDefaultLinks {
		hidden = len(visible) - infoRenderDefaultLinks
		visible = visible[:infoRenderDefaultLinks]
	}
	lines := make([]string, 0, len(visible)+1)
	for _, link := range visible {
		lines = append(lines, infoRenderLinkLine(link, valueWidth, tty, theme))
	}
	if hidden > 0 {
		lines = append(lines, style.FoldHint(hidden, theme))
	}
	return strings.Join(lines, "\n")
}

func infoRenderLinkLine(link infoLink, width int, tty bool, theme style.Theme) string {
	base := link.base()
	label := infoClean(base.Label, infoTextLine)
	raw := infoClean(base.URL, infoTextLine)
	if label == raw {
		label = ""
	}
	target, safe := infoRenderSafeURL(raw)
	display := raw
	if tty {
		budget := max(1, width)
		if label != "" {
			label = style.TruncateMiddle(label, max(1, min(ansi.StringWidth(label), max(1, width/3))))
			budget = max(1, width-ansi.StringWidth(label)-2)
		}
		display = style.TruncateMiddle(display, budget)
		if safe {
			display = ansi.SetHyperlink(target) + theme.Link(display) +
				ansi.ResetHyperlink()
		}
	}
	if label == "" {
		return display
	}
	return label + "  " + display
}

// infoRenderSafeURL accepts only printable HTTP(S) URLs for OSC 8 output.
func infoRenderSafeURL(raw string) (string, bool) {
	if raw == "" || strings.ContainsAny(raw, " \t\r\n") {
		return "", false
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return "", false
	}
	switch strings.ToLower(parsed.Scheme) {
	case "http", "https":
	default:
		return "", false
	}
	if parsed.Host == "" {
		return "", false
	}
	return raw, true
}

func infoRenderDescription(
	description string,
	width int,
	long bool,
	budget int,
	theme style.Theme,
	terminal style.Terminal,
) string {
	if description = strings.TrimSpace(description); description == "" {
		return ""
	}
	contentWidth := max(1, width-len(infoRenderIndent))
	rendered := theme.Markdown(description, contentWidth, terminal)
	rendered = infoRenderFilterHyperlinks(rendered, terminal.IsTTY)
	if rendered == "" {
		return ""
	}
	if !long {
		budget = min(max(budget, infoRenderDescriptionMinLines), infoRenderDescriptionMaxLines)
		rendered = style.CenterElide(rendered, budget, theme)
	}
	return infoRenderTrim(rendered)
}

func infoRenderIndentLines(text string) []string {
	lines := strings.Split(text, "\n")
	for i := range lines {
		if style.BlankLine(lines[i]) {
			lines[i] = ""
			continue
		}
		lines[i] = infoRenderIndent + lines[i]
	}
	return lines
}

func infoRenderTrim(value string) string {
	lines := strings.Split(value, "\n")
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], " \t\r")
	}
	for len(lines) > 0 && style.BlankLine(lines[len(lines)-1]) {
		lines = lines[:len(lines)-1]
	}
	for len(lines) > 0 && style.BlankLine(lines[0]) {
		lines = lines[1:]
	}
	return strings.Join(lines, "\n")
}
