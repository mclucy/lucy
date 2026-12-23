package cli

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/mclucy/lucy/catalog"
	serverpkg "github.com/mclucy/lucy/server"
	"github.com/mclucy/lucy/terminal/style"
	versionpkg "github.com/mclucy/lucy/version"
	"github.com/mclucy/lucy/workspace"
)

// statusViewGridLines bounds the default package grid and world list.
// The dim tail marker reports the rest.
const statusViewGridLines = 6

// statusViewPathMinWidth keeps a path's identifying suffix visible in a row.
const statusViewPathMinWidth = 2

// renderStatus renders the human status view from the same document that
// produces JSON. The caller supplies the terminal width and capability.
func renderStatus(
	document statusDocument,
	long bool,
	logo style.Logo,
	ascii bool,
	term style.Terminal,
	theme style.Theme,
) string {
	width := term.Width
	if width <= 0 {
		width = 80
	}
	// Every line carries a two-space indent, so the body is two columns
	// narrower than the terminal.
	bodyWidth := max(1, width-2)
	var output strings.Builder
	if document.Name != "" {
		output.WriteString(statusViewName(document.Name, bodyWidth, ascii))
		output.WriteString("\n\n")
	}
	if term.IsTTY {
		if art := resolveStatusViewLogo(document, theme).art(logo, theme); art != "" {
			for _, line := range statusViewLogoLines(art) {
				output.WriteString(statusViewClip(line, bodyWidth))
				output.WriteByte('\n')
			}
			output.WriteByte('\n')
		}
	}
	facts := statusViewFacts(document, long, theme)
	output.WriteString(facts.Render(bodyWidth, theme))
	for _, group := range statusViewPackageGroups(document.packages()) {
		output.WriteByte('\n')
		heading := group.title + " " +
			theme.Muted(fmt.Sprintf("(%d)", len(group.packages)))
		fmt.Fprintf(&output, "\n%s\n", lipgloss.Wrap(heading, bodyWidth, ""))
		if long {
			for _, line := range statusViewPackageRows(document.Root, group.packages, bodyWidth) {
				output.WriteString(line)
				output.WriteByte('\n')
			}
			continue
		}
		output.WriteString(statusViewPackageGrid(group.packages, bodyWidth, theme))
		output.WriteByte('\n')
	}
	info := strings.TrimRight(output.String(), "\n")
	return "  " + strings.ReplaceAll(info, "\n", "\n  ")
}

type statusViewPackageGroup struct {
	title    string
	packages []statusPackage
}

type statusViewLogo struct {
	product   serverpkg.Product
	ecosystem catalog.Ecosystem
	version   versionpkg.Version
}

func (l statusViewLogo) art(choice style.Logo, theme style.Theme) string {
	return choice.Art(l.product, l.ecosystem, l.version, theme)
}

func statusViewName(name string, width int, ascii bool) string {
	rule := "─"
	if ascii {
		rule = "-"
	}
	name = statusViewClip(name, width)
	return name + "\n" + strings.Repeat(rule, max(1, min(ansi.StringWidth(name), width)))
}

func resolveStatusViewLogo(document statusDocument, theme style.Theme) statusViewLogo {
	if server := document.server(); server != nil {
		product, ok := serverpkg.ParseProduct(server.Product.Name)
		if !ok {
			return statusViewLogo{}
		}
		logo := statusViewLogo{
			product:   product,
			ecosystem: statusViewLogoEcosystem(server),
			version:   versionpkg.Version(server.Minecraft),
		}
		if logo.art(style.LogoSmall, theme) == "" {
			fallback := logo
			fallback.ecosystem = catalog.Ecosystem(strings.ToLower(server.Product.Ecosystem))
			if fallback.ecosystem.Valid() &&
				fallback.ecosystem != catalog.EcosystemUnspecified &&
				fallback.art(style.LogoSmall, theme) != "" {
				logo.ecosystem = fallback.ecosystem
			}
		}
		return logo
	}
	if document.mcdr() != nil {
		return statusViewLogo{product: serverpkg.ProductMCDReforged, ecosystem: catalog.EcosystemMCDR, version: versionpkg.Unknown}
	}
	return statusViewLogo{}
}

// A full modding ecosystem selects the logo before the product's own ecosystem.
func statusViewLogoEcosystem(server *statusServer) catalog.Ecosystem {
	var fallback catalog.Ecosystem
	for _, offer := range server.CompatibleEcosystems {
		ecosystem := catalog.Ecosystem(strings.ToLower(offer.Ecosystem))
		if !ecosystem.Valid() || ecosystem == catalog.EcosystemUnspecified {
			continue
		}
		if offer.Compatibility == string(workspace.CompatFull) && ecosystem.IsModding() {
			return ecosystem
		}
		if fallback == catalog.EcosystemUnspecified {
			fallback = ecosystem
		}
	}
	productEcosystem := catalog.Ecosystem(strings.ToLower(server.Product.Ecosystem))
	if productEcosystem.Valid() && productEcosystem != catalog.EcosystemUnspecified {
		return productEcosystem
	}
	return fallback
}

// statusViewLogoLines trims blank edges and pads every line to the block width.
func statusViewLogoLines(raw string) []string {
	lines := strings.Split(strings.ReplaceAll(raw, "\r", ""), "\n")
	for len(lines) > 0 && style.BlankLine(lines[0]) {
		lines = lines[1:]
	}
	for len(lines) > 0 && style.BlankLine(lines[len(lines)-1]) {
		lines = lines[:len(lines)-1]
	}
	if len(lines) == 0 {
		return nil
	}
	maxWidth := 0
	for _, line := range lines {
		maxWidth = max(maxWidth, lipgloss.Width(line))
	}
	for i, line := range lines {
		if width := lipgloss.Width(line); width < maxWidth {
			lines[i] = line + strings.Repeat(" ", maxWidth-width)
		}
	}
	return lines
}

func statusViewClip(line string, width int) string {
	if width <= 0 {
		return ""
	}
	if ansi.StringWidth(line) <= width {
		return line
	}
	return ansi.Truncate(line, width, "")
}

func statusViewFacts(document statusDocument, long bool, theme style.Theme) style.FactTable {
	server, _, mcdr, worlds := document.unpack()
	var facts style.FactTable
	facts.Section()
	if server != nil {
		if server.Minecraft != "" {
			facts.Add("Minecraft", server.Minecraft)
		}
		value := statusViewProduct(server.Product)
		if components := statusViewComponents(server); components != "" {
			value += "\n" + theme.Muted(components)
		}
		facts.Add("Server", value)
		facts.Add("Activity", statusViewActivity(document.Source, server.Activity, theme))
	} else {
		facts.Add("Server", theme.Muted("no server found"))
	}
	if mcdr != nil {
		facts.Add("MCDR", statusViewMCDRValue(mcdr))
	}
	if worlds != nil {
		running := server != nil && server.Activity == statusActivityRunning
		facts.AddFitted("Worlds", func(width int) string {
			return statusViewWorlds(
				worlds,
				running,
				long,
				width,
				theme,
			)
		})
	}
	if server != nil && len(server.CompatibleEcosystems) > 0 {
		facts.Section()
		facts.Add("Ecosystems", statusViewCompatibility(server.CompatibleEcosystems, theme))
	}
	return facts
}

func statusViewWorlds(
	worlds []workspace.World,
	running bool,
	long bool,
	width int,
	theme style.Theme,
) string {
	if len(worlds) == 0 {
		return theme.Muted("none found")
	}
	var rows strings.Builder
	for i, world := range worlds {
		if i > 0 {
			rows.WriteByte('\n')
		}
		if !long && i == statusViewGridLines {
			rows.WriteString(statusViewFoldHint(len(worlds)-i, width, theme))
			break
		}
		role := "extra"
		if world.Primary {
			role = "primary"
		}
		if world.Running {
			if world.Primary && running {
				role += ", running"
			} else {
				role += ", in use"
			}
		}
		rows.WriteString(world.Name)
		rows.WriteString(theme.Muted(" (" + role + ")"))
		if long {
			rows.WriteString("  ")
			rows.WriteString(strings.Join(world.Directories, ", "))
		}
	}
	return rows.String()
}

func statusViewProduct(product statusProduct) string {
	name := strings.TrimSpace(product.Name)
	if parsed, ok := serverpkg.ParseProduct(name); ok {
		name = parsed.Title()
	} else if name != "" {
		name = style.Capitalize(name)
	}
	parts := make([]string, 0, 3)
	if name != "" {
		parts = append(parts, name)
	}
	if version := strings.TrimSpace(product.Version); version != "" {
		parts = append(parts, version)
	}
	if len(parts) == 0 {
		return "unknown"
	}
	return strings.Join(parts, " ")
}

func statusViewActivity(source statusSource, activity string, theme style.Theme) string {
	if _, locked := source.(statusLocked); locked {
		return theme.Muted("not observed")
	}
	switch activity = strings.ToLower(strings.TrimSpace(activity)); activity {
	case statusActivityRunning:
		return theme.Success("● running")
	case statusActivityStopped:
		return theme.Muted("○ stopped")
	case "", statusActivityUnknown:
		return theme.Muted("unknown")
	default:
		return "○ " + activity
	}
}

func statusViewProvider(provider string) string {
	provider = strings.TrimSpace(provider)
	if strings.EqualFold(provider, "any") || strings.EqualFold(provider, "unknown") {
		return ""
	}
	return provider
}

func statusViewComponents(server *statusServer) string {
	lines := make([]string, 0, len(server.Components))
	for _, component := range server.Components {
		minecraft := component.Ecosystem == "minecraft" && component.Version == server.Minecraft
		primary := component.Ecosystem == server.Product.Ecosystem && component.Version == server.Product.Version
		if minecraft || primary {
			continue
		}
		lines = append(lines, statusViewProduct(statusProduct{Name: component.Name, Version: component.Version}))
	}
	return strings.Join(lines, ", ")
}

func statusViewCompatibility(ecosystems []statusEcosystem, theme style.Theme) string {
	labels := make([]string, 0, len(ecosystems))
	for _, offer := range ecosystems {
		title := strings.TrimSpace(offer.Ecosystem)
		if title == "" {
			continue
		}
		if parsed := catalog.Ecosystem(strings.ToLower(title)); parsed.Valid() {
			title = parsed.Title()
		}
		if compatibility := strings.TrimSpace(offer.Compatibility); compatibility != "" {
			title += " " + theme.Muted("("+compatibility+")")
		}
		labels = append(labels, title)
	}
	return strings.Join(labels, ", ")
}

func statusViewPackageGroups(packages []statusPackage) []statusViewPackageGroup {
	var mods, plugins, mcdr []statusPackage
	for _, pkg := range packages {
		ecosystem := catalog.Ecosystem(strings.ToLower(pkg.Ecosystem))
		switch {
		case strings.EqualFold(pkg.Environment, string(serverpkg.EnvironmentMCDR)) ||
			ecosystem == catalog.EcosystemMCDR:
			mcdr = append(mcdr, pkg)
		case ecosystem.IsModding():
			mods = append(mods, pkg)
		default:
			plugins = append(plugins, pkg)
		}
	}
	var groups []statusViewPackageGroup
	for _, group := range []statusViewPackageGroup{
		{title: "Mods", packages: mods},
		{title: "Plugins", packages: plugins},
		{title: "MCDR plugins", packages: mcdr},
	} {
		if len(group.packages) == 0 {
			continue
		}
		slices.SortFunc(group.packages, func(a, b statusPackage) int {
			return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.Path, b.Path))
		})
		groups = append(groups, group)
	}
	return groups
}

// statusViewPackageRows renders one package per row for --long. Name, version
// and path get separate budgets so a long label cannot crowd out the path.
func statusViewPackageRows(root string, packages []statusPackage, width int) []string {
	const (
		indent = "  "
		gap    = 2
	)
	content := max(1, width-ansi.StringWidth(indent))
	nameWidth, versionWidth := 1, 1
	for _, pkg := range packages {
		nameWidth = max(nameWidth, ansi.StringWidth(statusViewPackageName(pkg)))
		versionWidth = max(versionWidth, ansi.StringWidth(statusViewPackageVersion(pkg)))
	}
	nameWidth = min(nameWidth, max(1, content*2/5))
	versionWidth = min(versionWidth, max(7, content/6))
	// Narrow widths tighten the gaps and the version column so the path
	// keeps its suffix instead of disappearing in the final clip.
	columnGap := gap
	if content-nameWidth-versionWidth-2*columnGap < statusViewPathMinWidth {
		columnGap = 1
	}
	versionWidth = min(
		versionWidth,
		max(1, content-nameWidth-2*columnGap-statusViewPathMinWidth),
	)
	pathWidth := max(1, content-nameWidth-versionWidth-2*columnGap)
	lines := make([]string, 0, len(packages))
	for _, pkg := range packages {
		name := style.TruncateMiddle(statusViewPackageName(pkg), nameWidth)
		version := style.TruncateMiddle(statusViewPackageVersion(pkg), versionWidth)
		path := style.TruncateMiddle(style.DisplayPath(root, pkg.Path), pathWidth)
		line := indent + name +
			strings.Repeat(" ", max(0, nameWidth-ansi.StringWidth(name)+columnGap)) +
			version +
			strings.Repeat(" ", max(0, versionWidth-ansi.StringWidth(version)+columnGap)) +
			path
		lines = append(lines, statusViewClip(line, width))
	}
	return lines
}

// statusViewPackageGrid prints package labels in columns, bounded to
// statusViewGridLines lines with a folding hint for the rest.
func statusViewPackageGrid(packages []statusPackage, width int, theme style.Theme) string {
	const indent = "  "
	gridWidth := max(1, width-ansi.StringWidth(indent))
	labels := statusViewPackageLabels(packages)
	var lines []string
	var current []string
	currentWidth, shown := 0, 0
	for _, label := range labels {
		label = style.TruncateMiddle(label, max(1, gridWidth))
		labelWidth := ansi.StringWidth(label)
		if len(current) > 0 && currentWidth+labelWidth > gridWidth {
			lines = append(lines, indent+strings.Join(current, "  "))
			current, currentWidth = nil, 0
			if len(lines) == statusViewGridLines {
				break
			}
		}
		current = append(current, label)
		currentWidth += labelWidth + 2
		shown++
	}
	if len(lines) < statusViewGridLines && len(current) > 0 {
		lines = append(lines, indent+strings.Join(current, "  "))
	}
	if shown < len(labels) {
		lines = append(lines, statusViewFoldHint(len(labels)-shown, width, theme))
	}
	return strings.Join(lines, "\n")
}

// statusViewFoldHint fits the folding hint inside width and keeps the --long
// instruction visible at narrow widths.
func statusViewFoldHint(hidden, width int, theme style.Theme) string {
	for _, hint := range []string{
		fmt.Sprintf("… %d more, use --long to expand", hidden),
		fmt.Sprintf("… %d more (--long)", hidden),
		fmt.Sprintf("… %d --long", hidden),
		"… --long",
	} {
		if ansi.StringWidth(hint) <= width {
			return theme.Muted(hint)
		}
	}
	return theme.Muted(statusViewClip("… --long", width))
}

func statusViewPackageLabels(packages []statusPackage) []string {
	counts := make(map[string]int, len(packages))
	for _, pkg := range packages {
		counts[statusViewPackageName(pkg)]++
	}
	labels := make([]string, 0, len(packages))
	for _, pkg := range packages {
		name := statusViewPackageName(pkg)
		label := name
		if counts[name] > 1 {
			if provider := statusViewProvider(pkg.Provider); provider != "" {
				label = provider + ":" + name
			} else if ecosystem := strings.TrimSpace(pkg.Ecosystem); ecosystem != "" {
				label = ecosystem + "/" + name
			}
		}
		labels = append(labels, label)
	}
	return labels
}

func statusViewPackageName(pkg statusPackage) string {
	if name := strings.TrimSpace(pkg.Name); name != "" {
		return name
	}
	if provider := statusViewProvider(pkg.Provider); provider != "" {
		return provider
	}
	if ecosystem := strings.TrimSpace(pkg.Ecosystem); ecosystem != "" {
		return ecosystem
	}
	return "unknown"
}

// statusViewPackageVersion names a missing version instead of leaving the
// column empty, so the path column keeps its alignment and meaning.
func statusViewPackageVersion(pkg statusPackage) string {
	if version := strings.TrimSpace(pkg.Version); version != "" {
		return version
	}
	return "unknown"
}

func statusViewMCDRValue(mcdr *statusMCDR) string {
	if value := strings.TrimSpace(mcdr.Version); value != "" {
		return value
	}
	return "installed"
}
