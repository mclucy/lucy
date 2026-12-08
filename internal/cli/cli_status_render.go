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

const (
	// statusViewPackageGridLines bounds the default package grid. The total
	// package count stays visible, and the dim tail marker reports the rest.
	statusViewPackageGridLines = 6
	statusViewColumnGap        = 2
	// statusViewLogoGap separates the logo from the facts beside it.
	statusViewLogoGap = 3
	// statusViewMinInfoWidth is the narrowest useful facts column.
	statusViewMinInfoWidth = 40
)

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

	logoView := resolveStatusViewLogo(document, theme)
	logoLines := statusViewLogoLines(logoView.art(logo, theme))
	if !term.IsTTY {
		logoLines = nil
	}
	logoWidth := statusViewBlockWidth(logoLines)
	sideBySide := len(logoLines) > 0 &&
		width >= logoWidth+statusViewLogoGap+statusViewMinInfoWidth
	infoWidth := width
	if sideBySide {
		infoWidth = width - logoWidth - statusViewLogoGap
	}
	infoWidth = max(1, infoWidth-2)

	packages := statusViewPackageGroups(document.Packages)
	facts := statusViewFacts(document, packages, long, theme)
	info := facts.Render(infoWidth, theme)
	if long {
		hasContents := document.Server != nil &&
			len(document.Server.CompatibleEcosystems) > 0
		for index, group := range packages {
			separator := "\n\n"
			if index == 0 && hasContents {
				separator = "\n"
			}
			info += separator + group.title + " " +
				theme.Muted(fmt.Sprintf("(%d)", len(group.packages)))
			info += "\n" + statusViewPackageTable(
				document.Root,
				group.packages,
				infoWidth,
				theme,
			)
		}
	}
	if document.Name != "" {
		info = statusViewName(document.Name, infoWidth, ascii) + "\n\n" + info
	}
	info = "  " + strings.ReplaceAll(info, "\n", "\n  ")
	return statusViewCompose(info, logoLines, sideBySide, width, logoWidth)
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

func statusViewBlockWidth(lines []string) int {
	if len(lines) == 0 {
		return 0
	}
	return lipgloss.Width(lines[0])
}

func statusViewName(name string, width int, ascii bool) string {
	rule := "─"
	if ascii {
		rule = "-"
	}
	name = statusViewClip(name, width)
	return name + "\n" + strings.Repeat(rule, max(1, min(ansi.StringWidth(name), width)))
}

func resolveStatusViewLogo(
	document statusDocument,
	theme style.Theme,
) statusViewLogo {
	if document.Server != nil {
		product, ok := serverpkg.ParseProduct(document.Server.Product.Name)
		if ok {
			logo := statusViewLogo{
				product:   product,
				ecosystem: statusViewLogoEcosystem(document.Server),
				version:   versionpkg.Version(document.Server.Minecraft),
			}
			if logo.art(style.LogoSmall, theme) == "" {
				fallback := logo
				fallback.ecosystem = catalog.Ecosystem(
					strings.ToLower(document.Server.Product.Ecosystem),
				)
				if fallback.ecosystem.Valid() &&
					fallback.ecosystem != catalog.EcosystemUnspecified &&
					fallback.art(style.LogoSmall, theme) != "" {
					logo.ecosystem = fallback.ecosystem
				}
			}
			return logo
		}
	}
	if document.MCDR != nil {
		return statusViewLogo{
			product:   serverpkg.ProductMCDReforged,
			ecosystem: catalog.EcosystemMCDR,
			version:   versionpkg.Unknown,
		}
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
		if offer.Compatibility == string(workspace.CompatFull) &&
			ecosystem.IsModding() {
			return ecosystem
		}
		if fallback == catalog.EcosystemUnspecified {
			fallback = ecosystem
		}
	}
	productEcosystem := catalog.Ecosystem(
		strings.ToLower(server.Product.Ecosystem),
	)
	if productEcosystem.Valid() &&
		productEcosystem != catalog.EcosystemUnspecified {
		return productEcosystem
	}
	return fallback
}

func statusViewLogoLines(raw string) []string {
	raw = strings.ReplaceAll(raw, "\r", "")
	lines := strings.Split(raw, "\n")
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

func statusViewCompose(
	info string,
	logoLines []string,
	sideBySide bool,
	width int,
	logoWidth int,
) string {
	infoLines := statusViewLines(info)
	if len(logoLines) == 0 {
		return statusViewJoin(infoLines)
	}
	if sideBySide {
		return statusViewJoin(statusViewSideBySide(infoLines, logoLines, logoWidth))
	}
	if width < statusViewMinInfoWidth {
		return statusViewJoin(statusViewClipLines(infoLines, width))
	}
	lines := make([]string, 0, len(logoLines)+len(infoLines)+1)
	for _, line := range logoLines {
		lines = append(lines, statusViewClip(line, width))
	}
	lines = append(lines, "")
	lines = append(lines, infoLines...)
	return statusViewJoin(lines)
}

func statusViewSideBySide(
	infoLines []string,
	logoLines []string,
	logoWidth int,
) []string {
	gap := strings.Repeat(" ", statusViewLogoGap)
	rows := max(len(infoLines), len(logoLines))
	lines := make([]string, 0, rows)

	for i := range rows {
		left := ""
		if i < len(logoLines) {
			left = statusViewClip(logoLines[i], logoWidth)
		}
		right := ""
		if i < len(infoLines) {
			right = infoLines[i]
		}

		var line string
		switch {
		case right == "":
			line = left
		case left == "":
			line = strings.Repeat(" ", logoWidth+statusViewLogoGap) + right
		default:
			padding := max(logoWidth-ansi.StringWidth(left), 0)
			line = left +
				strings.Repeat(" ", padding) +
				gap +
				right
		}
		lines = append(lines, statusViewTrim(line))
	}
	return lines
}

func statusViewLines(value string) []string {
	value = strings.TrimRight(value, "\n")
	if value == "" {
		return nil
	}
	lines := strings.Split(value, "\n")
	for i, line := range lines {
		lines[i] = statusViewTrim(line)
	}
	return lines
}

func statusViewJoin(lines []string) string {
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	for i, line := range lines {
		lines[i] = statusViewTrim(line)
	}
	return strings.Join(lines, "\n")
}

func statusViewTrim(line string) string {
	return strings.TrimRight(line, " \t\r")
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

func statusViewClipLines(lines []string, width int) []string {
	clipped := make([]string, len(lines))
	for i, line := range lines {
		clipped[i] = statusViewClip(line, width)
	}
	return clipped
}

func statusViewFacts(
	document statusDocument,
	packages []statusViewPackageGroup,
	long bool,
	theme style.Theme,
) style.FactTable {
	var facts style.FactTable
	facts.Section()
	if server := document.Server; server != nil {
		if server.Minecraft != "" {
			facts.Add("Minecraft", server.Minecraft)
		}
		facts.AddFitted("Server", func(width int) string {
			return statusViewServer(server, width, theme)
		})
		facts.Add(
			"Activity",
			statusViewActivity(document.Source, server.Activity, theme),
		)
	} else {
		facts.Add("Server", theme.Muted("no server found"))
	}
	if document.MCDR != nil {
		facts.Add("MCDR", statusViewMCDRValue(document.MCDR))
	}

	facts.Section()
	if document.Server != nil && len(document.Server.CompatibleEcosystems) > 0 {
		facts.Add(
			"Ecosystems",
			statusViewCompatibility(document.Server.CompatibleEcosystems, theme),
		)
	}
	if !long {
		for _, group := range packages {
			facts.AddFitted(statusViewPackageGroupKey(group), func(width int) string {
				return statusViewPackageGrid(group.packages, width, theme)
			})
		}
	}
	return facts
}

func statusViewServer(
	server *statusServer,
	width int,
	theme style.Theme,
) string {
	value := style.TruncateMiddle(statusViewProduct(server.Product), width)
	if components := statusViewComponents(server); components != "" {
		value += "\n" + theme.Muted(components)
	}
	return value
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

func statusViewActivity(
	source string,
	activity string,
	theme style.Theme,
) string {
	activity = strings.ToLower(strings.TrimSpace(activity))
	if strings.EqualFold(strings.TrimSpace(source), statusSourceLock) {
		return theme.Muted("not observed")
	}
	switch activity {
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
		lines = append(lines, statusViewProduct(statusProduct{
			Name:    component.Name,
			Version: component.Version,
		}))
	}
	return strings.Join(lines, ", ")
}

func statusViewCompatibility(
	ecosystems []statusEcosystem,
	theme style.Theme,
) string {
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
	mods := make([]statusPackage, 0, len(packages))
	plugins := make([]statusPackage, 0, len(packages))
	mcdr := make([]statusPackage, 0, len(packages))
	for _, pkg := range packages {
		ecosystem := catalog.Ecosystem(strings.ToLower(pkg.Ecosystem))
		switch {
		case strings.EqualFold(
			pkg.Environment,
			string(serverpkg.EnvironmentMCDR),
		) || ecosystem == catalog.EcosystemMCDR:
			mcdr = append(mcdr, pkg)
		case ecosystem.IsModding():
			mods = append(mods, pkg)
		default:
			plugins = append(plugins, pkg)
		}
	}

	groups := make([]statusViewPackageGroup, 0, 3)
	for _, group := range []statusViewPackageGroup{
		{title: "Mods", packages: mods},
		{title: "Plugins", packages: plugins},
		{title: "MCDR plugins", packages: mcdr},
	} {
		if len(group.packages) > 0 {
			slices.SortFunc(group.packages, func(a, b statusPackage) int {
				return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.Path, b.Path))
			})
			groups = append(groups, group)
		}
	}
	return groups
}

func statusViewPackageGroupKey(group statusViewPackageGroup) string {
	return fmt.Sprintf("%s (%d)", group.title, len(group.packages))
}

func statusViewPackageTable(
	root string,
	packages []statusPackage,
	width int,
	theme style.Theme,
) string {
	width = max(1, width-2)
	nameWidth, versionWidth := 1, 1
	for _, pkg := range packages {
		nameWidth = max(nameWidth, ansi.StringWidth(statusViewPackageName(pkg)))
		versionWidth = max(versionWidth, ansi.StringWidth(statusViewPackageVersion(pkg)))
	}
	nameWidth = min(nameWidth, max(1, width*2/5))
	versionWidth = min(versionWidth, max(7, width/6))
	gap := statusViewColumnGap
	if width < 12 {
		gap = 1
	}
	pathWidth := max(1, width-nameWidth-versionWidth-2*gap)
	var table strings.Builder
	for i, pkg := range packages {
		if i > 0 {
			table.WriteByte('\n')
		}
		table.WriteString("  ")
		name := style.TruncateMiddle(statusViewPackageName(pkg), nameWidth)
		if width < 5 {
			table.WriteString(style.TruncateMiddle(name, width))
			continue
		}
		version := style.TruncateMiddle(statusViewPackageVersion(pkg), versionWidth)
		path := style.DisplayPath(root, pkg.Path)
		table.WriteString(name)
		table.WriteString(strings.Repeat(" ", nameWidth-ansi.StringWidth(name)+gap))
		table.WriteString(version)
		table.WriteString(strings.Repeat(" ", versionWidth-ansi.StringWidth(version)+gap))
		table.WriteString(theme.Muted(style.TruncateMiddle(path, pathWidth)))
	}
	return table.String()
}

// statusViewPackageVersion names a missing version instead of leaving the
// column empty, so the path column keeps its alignment and meaning.
func statusViewPackageVersion(pkg statusPackage) string {
	if version := strings.TrimSpace(pkg.Version); version != "" {
		return version
	}
	return "unknown"
}

func statusViewPackageGrid(
	packages []statusPackage,
	width int,
	theme style.Theme,
) string {
	labels := statusViewPackageLabels(packages)
	if len(labels) == 0 {
		return ""
	}

	cellBudget := max(18, (width-2*statusViewColumnGap)/3)
	longest := 0
	for i, label := range labels {
		labels[i] = style.TruncateMiddle(label, max(1, min(width, cellBudget)))
		longest = max(longest, ansi.StringWidth(labels[i]))
	}
	columnWidth := longest + statusViewColumnGap
	columns := (width + statusViewColumnGap) / max(columnWidth, 1)
	columns = max(1, min(columns, len(labels)))

	visible := min(len(labels), columns*statusViewPackageGridLines)
	lines := make([]string, 0, statusViewPackageGridLines+1)
	for start := 0; start < visible; start += columns {
		end := min(start+columns, visible)
		var row strings.Builder
		for i := start; i < end; i++ {
			row.WriteString(labels[i])
			if i < end-1 {
				padding := columnWidth - ansi.StringWidth(labels[i])
				row.WriteString(strings.Repeat(" ", max(padding, 1)))
			}
		}
		lines = append(lines, row.String())
	}
	if hidden := len(labels) - visible; hidden > 0 {
		lines = append(lines, style.FoldHint(hidden, theme))
	}
	return strings.Join(lines, "\n")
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

func statusViewMCDRValue(mcdr *statusMCDR) string {
	value := strings.TrimSpace(mcdr.Version)
	if value == "" {
		return "installed"
	}
	return value
}
