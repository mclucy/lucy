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
var infoRenderHyperlink = regexp.MustCompile(
	"\x1b\\]8;[^\x07\x1b]*(?:\x07|\x1b\\\\)",
)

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
	body := strings.TrimSuffix(seq, "\x07")
	body = strings.TrimSuffix(body, "\x1b\\")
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
		file = style.DisplayPath(root, infoClean(raw, infoTextPath))
	}
	blocks := make([]string, 0, len(entries))
	for index, entry := range entries {
		entryFile := ""
		if index == 0 {
			entryFile = file
		}
		blocks = append(
			blocks,
			renderInfoEntry(
				entry,
				long,
				width,
				terminal.IsTTY,
				share,
				root,
				entryFile,
				theme,
				terminal,
			),
		)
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
	title := infoClean(common.Title, infoTextLine)
	if title == "" {
		title = infoClean(common.Ref, infoTextLine)
	}
	if title == "" {
		title = infoClean(entry.identityName(), infoTextLine)
	}
	if title == "" {
		title = "unnamed"
	}
	titleLines := strings.Split(lipgloss.Wrap(title, width, ""), "\n")
	for i := range titleLines {
		titleLines[i] = theme.Accent(titleLines[i])
	}

	summary := infoClean(common.Summary, infoTextLine)
	var summaryLines []string
	if summary != "" && summary != title {
		summaryLines = strings.Split(lipgloss.Wrap(summary, width, ""), "\n")
	}

	facts := infoRenderEntryFacts(entry, long, tty, root, file, theme)
	factsText := infoRenderFacts(facts, width, tty, theme)
	var factLines []string
	if factsText != "" {
		factLines = strings.Split(factsText, "\n")
	}

	lines := make([]string, 0, len(titleLines)+len(summaryLines)+len(factLines)+8)
	lines = append(lines, titleLines...)
	lines = append(lines, summaryLines...)
	if len(factLines) > 0 {
		lines = append(lines, "")
		lines = append(lines, factLines...)
	}

	description := infoRenderDescription(
		common.Description,
		width,
		long,
		height-len(lines)-2,
		theme,
		terminal,
	)
	if description != "" {
		lines = append(lines, "", theme.Accent("About"))
		lines = append(lines, infoRenderIndentLines(description)...)
	}
	return strings.Join(lines, "\n")
}

// infoFact is one label/value row. The value renders itself once the table
// knows its value column width.
type infoFact struct {
	key   string
	value func(width int) string
}

func infoPlainFact(key, value string) infoFact {
	return infoFact{key: key, value: func(int) string { return value }}
}

func infoFittedFact(key string, value func(int) string) infoFact {
	return infoFact{key: key, value: value}
}

// infoRenderFacts renders rows through style.FactTable so the value column
// width has one owner.
func infoRenderFacts(
	facts []infoFact,
	width int,
	tty bool,
	theme style.Theme,
) string {
	if len(facts) == 0 {
		return ""
	}
	var table style.FactTable
	table.Section()
	for _, fact := range facts {
		table.AddFitted(fact.key, fact.value)
	}
	return table.Render(infoFactTableWidth(facts, width, tty), theme)
}

// infoFactProbeWidth asks a fitted value for its unwrapped form. Piped output
// never breaks a URL or a path, so the probe is wider than any value the
// document renders.
const infoFactProbeWidth = 1 << 20

// infoFactTableWidth returns the width that keeps every piped value on one
// line while the label column stays aligned. A TTY keeps the document width.
func infoFactTableWidth(facts []infoFact, width int, tty bool) int {
	if tty {
		return width
	}
	keyWidth := 0
	valueWidth := 0
	for _, fact := range facts {
		keyWidth = max(keyWidth, ansi.StringWidth(fact.key))
		for _, line := range strings.Split(fact.value(infoFactProbeWidth), "\n") {
			valueWidth = max(valueWidth, ansi.StringWidth(line))
		}
	}
	return max(width, keyWidth+2+valueWidth)
}

func infoRenderEntryFacts(
	entry infoEntry,
	long bool,
	tty bool,
	root string,
	file string,
	theme style.Theme,
) []infoFact {
	common := entry.common()
	facts := make([]infoFact, 0, 14)
	if file != "" {
		facts = append(facts, infoFittedFact("File", func(width int) string {
			return ansi.Wrap(file, width, "/-_.")
		}))
	}
	ref := infoClean(common.Ref, infoTextLine)
	if ref != "" {
		facts = append(facts, infoFittedFact("Ref", func(width int) string {
			return ansi.Wrap(ref, width, ":@-/")
		}))
	}
	switch entry := entry.(type) {
	case infoProjectEntry:
		if entry.Installed != nil {
			facts = append(facts, infoFittedFact("Installed", func(
				width int,
			) string {
				return infoRenderInstalled(
					entry.Installed,
					ref,
					width,
					root,
				)
			}))
		}
		facts = append(facts, infoRenderMetadataFacts(common, long, tty,
			theme)...)
		if builds := infoRenderBuilds(entry.Builds, long, theme); builds != "" {
			facts = append(facts, infoPlainFact("Builds", builds))
		}
		facts = append(facts, infoPlainFact(
			"Needs",
			theme.Muted(infoRenderUnknownDependencies),
		))
	case infoArchiveEntry:
		facts = append(facts, infoRenderMetadataFacts(common, long, tty,
			theme)...)
		facts = append(facts, infoRenderArchiveDetails(entry, long, theme)...)
	}
	if links := infoRenderLinkCandidates(common.Links, long); len(links) > 0 {
		facts = append(facts, infoFittedFact("Links", func(width int) string {
			return infoRenderLinks(links, long, width, tty, theme)
		}))
	}
	return facts
}

func infoRenderMetadataFacts(
	common infoEntryCommon,
	long bool,
	tty bool,
	theme style.Theme,
) []infoFact {
	if !long {
		return nil
	}
	facts := make([]infoFact, 0, 2)
	if license := infoClean(common.License, infoTextLine); license != "" {
		facts = append(facts, infoPlainFact("License", license))
	}
	if authors := infoRenderAuthors(common.Authors, tty, theme); authors != "" {
		facts = append(facts, infoPlainFact("Authors", authors))
	}
	return facts
}

func infoRenderArchiveDetails(
	entry infoArchiveEntry,
	long bool,
	theme style.Theme,
) []infoFact {
	facts := make([]infoFact, 0, 6)
	if long {
		if identity := infoRenderIdentity(entry.Identity); identity != "" {
			facts = append(facts, infoPlainFact("Identity", identity))
		}
		if upstream := infoRenderUpstream(entry.Upstream); upstream != "" {
			facts = append(facts, infoPlainFact("Upstream", upstream))
		}
	}
	needs := "none"
	if len(entry.Needs) > 0 {
		needs = infoRenderDependencyValue(entry.Needs, long, theme)
	}
	facts = append(facts, infoPlainFact("Needs", needs))
	if len(entry.Optional) > 0 {
		facts = append(facts, infoPlainFact("Optional",
			infoRenderDependencyValue(entry.Optional, long, theme)))
	}
	if long {
		if bundled := infoRenderDependenciesAt(
			entry.Dependencies,
			infoDependencyBundledPlacement,
		); len(bundled) > 0 {
			facts = append(facts, infoPlainFact("Bundled",
				infoRenderDependencyValue(bundled, true, theme)))
		}
		if server := infoRenderDependenciesAt(
			entry.Dependencies,
			infoDependencyServerPlacement,
		); len(server) > 0 {
			facts = append(facts, infoPlainFact("Server",
				infoRenderDependencyValue(server, true, theme)))
		}
		if conflicts := infoRenderDependenciesAt(
			entry.Dependencies,
			infoDependencyConflictPlacement,
		); len(conflicts) > 0 {
			facts = append(facts, infoPlainFact("Dependencies",
				infoRenderDependencyValue(conflicts, true, theme)))
		}
	}
	return facts
}

func infoRenderInstalled(
	installed *infoInstalled,
	entryRef string,
	valueWidth int,
	root string,
) string {
	version := infoClean(installed.Version, infoTextLine)
	ref := infoClean(installed.Ref, infoTextLine)
	if ref == entryRef {
		ref = ""
	}
	head := version
	if ref != "" {
		if head == "" {
			head = ref
		} else {
			head += " (" + ref + ")"
		}
	}

	path := style.DisplayPath(
		root,
		infoClean(installed.Path, infoTextPath),
	)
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

func infoRenderIdentity(identity infoIdentity) string {
	name := infoClean(identity.Name, infoTextLine)
	version := infoClean(identity.Version, infoTextLine)
	head := strings.TrimSpace(name + " " + version)
	details := make([]string, 0, 2)
	if provider := infoClean(identity.Provider, infoTextLine); provider != "" {
		details = append(details, provider)
	}
	if ecosystem := infoClean(identity.Ecosystem, infoTextLine); ecosystem != "" {
		details = append(details, ecosystem)
	}
	if len(details) == 0 {
		return head
	}
	if head == "" {
		return strings.Join(details, ", ")
	}
	return head + " (" + strings.Join(details, ", ") + ")"
}

func infoRenderUpstream(upstream *infoUpstream) string {
	if upstream == nil {
		return ""
	}
	ref := infoClean(upstream.Ref, infoTextLine)
	version := infoClean(upstream.Version, infoTextLine)
	switch {
	case ref != "" && version != "":
		return ref + " (" + version + ")"
	default:
		return strings.TrimSpace(ref + " " + version)
	}
}

func infoRenderAuthors(
	authors []infoAuthor,
	tty bool,
	theme style.Theme,
) string {
	lines := make([]string, 0, len(authors))
	for _, author := range authors {
		name := infoClean(author.Name, infoTextLine)
		if name == "" {
			continue
		}
		line := name
		if role := infoClean(author.Role, infoTextLine); role != "" {
			line += " (" + role + ")"
		}
		if raw := infoClean(author.URL, infoTextLine); raw != "" {
			link := raw
			if safe, ok := infoRenderSafeURL(raw); ok && tty {
				link = ansi.SetHyperlink(safe) +
					theme.Link(raw) +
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
	if len(dependencies) == 0 {
		return nil
	}
	matches := make([]infoDependency, 0, len(dependencies))
	for _, dependency := range dependencies {
		if dependency.placement() != placement {
			continue
		}
		matches = append(matches, dependency)
	}
	return matches
}

func infoRenderDependencyValue(
	dependencies []infoDependency,
	long bool,
	theme style.Theme,
) string {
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
func infoRenderBuilds(
	builds []infoBuild,
	long bool,
	theme style.Theme,
) string {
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

	lines := make([]string, 0, len(visible)+2)
	for _, build := range visible {
		lines = append(lines, infoRenderBuildLine(build))
	}
	if hidden > 0 {
		if long {
			lines = append(lines, theme.Muted(fmt.Sprintf(
				"… %d more builds, see --json for the complete list",
				hidden,
			)))
		} else {
			lines = append(lines, style.FoldHint(hidden, theme))
		}
	}
	return strings.Join(lines, "\n")
}

func infoRenderBuildLine(build infoBuild) string {
	version := infoClean(build.Version, infoTextLine)
	if version == "" {
		version = "unknown version"
	}
	notes := make([]string, 0, 4)
	if channel := infoClean(build.Channel, infoTextLine); channel != "" {
		notes = append(notes, channel)
	}
	if len(build.GameVersions) > 0 {
		notes = append(notes, infoClean(strings.Join(
			build.GameVersions,
			", ",
		), infoTextLine))
	} else {
		notes = append(notes, "Minecraft version unknown")
	}
	if len(build.Loaders) > 0 {
		notes = append(notes, infoClean(strings.Join(
			build.Loaders,
			", ",
		), infoTextLine))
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
	ref := infoClean(base.Ref, infoTextLine)
	if ref == "" {
		ref = "unknown"
	}
	if !long {
		return ref
	}
	notes := make([]string, 0, 3)
	if constraint := infoClean(base.Constraint, infoTextLine); constraint != "" {
		notes = append(notes, constraint)
	}
	notes = append(notes, dependency.labels()...)
	if len(notes) == 0 {
		return ref
	}
	return ref + " (" + strings.Join(notes, ", ") + ")"
}

func infoRenderLinkCandidates(links []infoLink, long bool) []infoLink {
	candidates := make([]infoLink, 0, len(links))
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

func infoRenderLinks(
	links []infoLink,
	long bool,
	valueWidth int,
	tty bool,
	theme style.Theme,
) string {
	visible := links
	hidden := 0
	if !long && len(visible) > infoRenderDefaultLinks {
		hidden = len(visible) - infoRenderDefaultLinks
		visible = visible[:infoRenderDefaultLinks]
	}
	lines := make([]string, 0, len(visible)+1)
	for _, link := range visible {
		lines = append(
			lines,
			infoRenderLinkLine(link, valueWidth, tty, theme),
		)
	}
	if hidden > 0 {
		lines = append(lines, style.FoldHint(hidden, theme))
	}
	return strings.Join(lines, "\n")
}

func infoRenderLinkLine(
	link infoLink,
	width int,
	tty bool,
	theme style.Theme,
) string {
	base := link.base()
	label := infoClean(base.Label, infoTextLine)
	raw := infoClean(base.URL, infoTextLine)
	if label == raw {
		label = ""
	}
	if raw == "" {
		return label
	}

	target, safe := infoRenderSafeURL(raw)
	display := raw
	if tty {
		budget := max(1, width)
		if label != "" {
			label = style.TruncateMiddle(
				label,
				max(1, min(ansi.StringWidth(label), max(1, width/3))),
			)
			budget = max(1, width-ansi.StringWidth(label)-2)
		}
		display = style.TruncateMiddle(display, budget)
		if safe {
			display = ansi.SetHyperlink(target) +
				theme.Link(display) +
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
	description = strings.TrimSpace(infoClean(description, infoTextProse))
	if description == "" {
		return ""
	}

	contentWidth := max(1, width-len(infoRenderIndent))
	rendered := theme.Markdown(description, contentWidth, terminal)
	rendered = infoRenderFilterHyperlinks(rendered, terminal.IsTTY)
	if rendered == "" {
		return ""
	}
	if !long {
		budget = min(
			max(budget, infoRenderDescriptionMinLines),
			infoRenderDescriptionMaxLines,
		)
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
