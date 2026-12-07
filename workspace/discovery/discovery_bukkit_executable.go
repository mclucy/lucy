package discovery

import (
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/mclucy/lucy/server"
	"github.com/mclucy/lucy/version"
)

const (
	bukkitManifestMainClass         = "org.bukkit.craftbukkit.Main"
	bukkitImplementationCraftBukkit = "CraftBukkit"
	paperLibrariesListPath          = "META-INF/libraries.list"
	paperVersionsListPath           = "META-INF/versions.list"
	paperMetaMainClassPath          = "META-INF/main-class"
	paperBuildInfoPath              = "META-INF/build-info"
	paperBuildInfoLeavesPrefix      = "Leaves\t"
	paperPatchPropertiesPath        = "patch.properties"
	paperPatchReaperToken           = "paperMC.patch"
	paperLeavesclipVersionPath      = "META-INF/leavesclip-version"
	paperLeaperNamespace            = "cn/dreeam/leaper/"
	paperLeavesclipNamespace        = "org/leavesmc/leavesclip/"
	paperYouerNamespace             = "com/mohistmc/launcher/youer/"
	bukkitFork                      = "bukkit"
)

// paperPluginAPI is the plugin contract a confirmed Bukkit-family runtime
// implements.
type paperPluginAPI uint8

const (
	paperAPIBukkit paperPluginAPI = iota
	paperAPIPaper
	paperAPIFolia
)

// paperEvidence names the legacy marker that alone proves a Bukkit-family
// runtime. The other markers of a row are hints that need a Bukkit signal.
type paperEvidence uint8

const (
	paperEvidenceHint paperEvidence = iota
	// paperEvidencePatch means the patch marker confirms.
	paperEvidencePatch
	// paperEvidenceIdentity means a manifest title or main class confirms.
	paperEvidenceIdentity
)

// paperBrandRow is one supported Paper-family fork. Coordinates are the API
// artifacts listed in META-INF/libraries.list; titles, main classes, and patch
// markers are the legacy fallback for jars without that list. The most-derived
// confirmed row wins.
type paperBrandRow struct {
	product     server.Product
	parent      server.Product
	pluginAPI   paperPluginAPI
	coordinates []string
	titles      []string
	mainClasses []string
	patches     []string
	// evidence names the legacy marker that alone proves a Bukkit-family
	// runtime without a CraftBukkit manifest signal.
	evidence paperEvidence
}

var paperBrandRows = [...]paperBrandRow{
	{
		product:   server.ProductPaper,
		pluginAPI: paperAPIPaper,
		coordinates: []string{
			"io.papermc.paper:paper-api",
			"com.destroystokyo.paper:paper-mojangapi",
		},
		titles: []string{"Paper"},
	},
	{
		product:     server.ProductFolia,
		parent:      server.ProductPaper,
		pluginAPI:   paperAPIFolia,
		coordinates: []string{"dev.folia:folia-api"},
		titles:      []string{"Folia"},
	},
	{
		product:     server.ProductPurpur,
		parent:      server.ProductPaper,
		pluginAPI:   paperAPIPaper,
		coordinates: []string{"org.purpurmc.purpur:purpur-api"},
		titles:      []string{"Purpur"},
	},
	{
		product:     server.ProductLeaf,
		parent:      server.ProductPaper,
		pluginAPI:   paperAPIPaper,
		coordinates: []string{"cn.dreeam.leaf:leaf-api"},
		titles:      []string{"Leaf"},
	},
	{
		product:     server.ProductLeaves,
		parent:      server.ProductPaper,
		pluginAPI:   paperAPIPaper,
		coordinates: []string{"org.leavesmc.leaves:leaves-api"},
		titles:      []string{"Leaves"},
	},
	{
		product:     server.ProductDivine,
		parent:      server.ProductPaper,
		pluginAPI:   paperAPIPaper,
		coordinates: []string{"org.bxteam.divinemc:divinemc-api"},
		titles:      []string{"Divine", "DivineMC"},
	},
	{
		product:   server.ProductReaper,
		parent:    server.ProductPaper,
		pluginAPI: paperAPIPaper,
		titles:    []string{"Reaper"},
		patches:   []string{paperPatchReaperToken},
		evidence:  paperEvidencePatch,
	},
	{
		product:     server.ProductYouer,
		parent:      server.ProductPaper,
		pluginAPI:   paperAPIPaper,
		titles:      []string{"Youer"},
		mainClasses: []string{"youer"},
		evidence:    paperEvidenceIdentity,
	},
}

// paperCompatibility is the observed plugin contract and, when the table
// names it, the server brand.
type paperCompatibility struct {
	product server.Product
	plugin  paperPluginAPI
}

// fork falls back to the plugin contract when no brand row matched.
func (c paperCompatibility) fork() string {
	switch {
	case c.product != server.ProductUnknown:
		return c.product.String()
	case c.plugin == paperAPIFolia:
		return server.ProductFolia.String()
	case c.plugin == paperAPIPaper:
		return server.ProductPaper.String()
	default:
		return bukkitFork
	}
}

// discoverBukkit recognizes CraftBukkit-derived server layouts. A single
// confirmed artifact is one installation; contradictory brand claims are
// returned as separate installations so the engine can report typed
// ambiguity instead of inventing a runtime.
func discoverBukkit(s *scan) ([]Installation, []Finding) {
	return discoverProductCandidates(s, inspectBukkitInstallation)
}

func inspectBukkitInstallation(p *probe) []Installation {
	manifest := p.manifest()
	if !p.has(jarManifestPath) {
		return nil
	}
	metaMainClass := p.text(paperMetaMainClassPath)
	properties := p.properties(paperPatchPropertiesPath)
	libraries := p.lines(paperLibrariesListPath)

	legacyProducts, legacyConfirmed := paperLegacyProducts(
		manifest,
		metaMainClass,
		properties,
	)
	if !paperBukkitConfirmed(manifest, metaMainClass) && !legacyConfirmed {
		return nil
	}
	products := paperProbedProducts(p)
	products = append(products, paperCoordinateProducts(libraries)...)
	products = append(products, legacyProducts...)
	products = mostDerivedPaperProducts(products)
	compatibilities := make([]paperCompatibility, 0, len(products))
	for _, product := range products {
		compatibilities = append(compatibilities, paperCompatibility{
			product: product,
			plugin:  paperPluginAPIProduct(product),
		})
	}
	if len(compatibilities) == 0 {
		compatibilities = []paperCompatibility{{plugin: paperAPIBukkit}}
	}

	gameVersion := paperGameVersion(p, manifest, properties)
	installations := make([]Installation, 0, len(compatibilities))
	for _, compatibility := range compatibilities {
		fork := compatibility.fork()
		identity := NewPaperIdentity(
			fork,
			gameVersion,
			paperBuildFromFilename(p.primary.Path(), fork, gameVersion),
		)
		installation := NewInstallation(identity, p.primary.Path())
		installation.SetCore(p.primary.Path())
		installations = append(installations, installation)
	}
	return installations
}

// paperProbedProducts returns the forks a jar proves by markers that predate
// the API library list. Legacy Paperclip jars carry these sidecars and
// launcher classes.
func paperProbedProducts(p *probe) []server.Product {
	var products []server.Product
	for _, probe := range paperForkProbes {
		var (
			found bool
			err   error
		)
		if probe.prefix {
			found, err = productEntryPrefixExists(p.s, p.primary, probe.entry)
		} else {
			found, err = productEntryExists(p.s, p.primary, probe.entry)
		}
		p.fail(err)
		if found {
			products = append(products, probe.product)
		}
	}
	// The sidecars carry the Leaves build identity rather than a launchable
	// class, so only their content is evidence.
	if strings.HasPrefix(p.text(paperBuildInfoPath), paperBuildInfoLeavesPrefix) {
		products = append(products, server.ProductLeaves)
	}
	if p.text(paperLeavesclipVersionPath) != "" {
		products = append(products, server.ProductLeaves)
	}
	return products
}

var paperForkProbes = [...]struct {
	product server.Product
	entry   string
	// prefix matches any entry below entry instead of the exact entry.
	prefix bool
}{
	{product: server.ProductLeaf, entry: paperLeaperNamespace, prefix: true},
	{
		product: server.ProductLeaves,
		entry:   paperLeavesclipNamespace,
		prefix:  true,
	},
	{
		product: server.ProductYouer,
		entry:   paperYouerNamespace,
		prefix:  true,
	},
}

func paperCoordinateProducts(libraries []string) []server.Product {
	products := make([]server.Product, 0, len(paperBrandRows))
	for _, row := range paperBrandRows {
		listed := slices.ContainsFunc(row.coordinates, func(coordinate string) bool {
			return linesContain(libraries, coordinate+":")
		})
		if listed {
			products = append(products, row.product)
		}
	}
	return mostDerivedPaperProducts(products)
}

func paperLegacyProducts(
	manifest []map[string]string,
	metaMainClass string,
	properties map[string]string,
) ([]server.Product, bool) {
	titles := []string{
		manifestMainValue(manifest, "implementation-title"),
		manifestMainValue(manifest, "specification-title"),
	}
	mainClasses := []string{
		manifestMainValue(manifest, "main-class"),
		metaMainClass,
	}
	products := make([]server.Product, 0, len(paperBrandRows))
	confirmed := false
	for _, row := range paperBrandRows {
		titleMatch := matchesAnyTitle(titles, row.titles)
		mainClassMatch := matchesAnyMainClass(mainClasses, row.mainClasses)
		patchMatch := matchesAnyPatch(properties, row.patches)
		if !titleMatch && !mainClassMatch && !patchMatch {
			continue
		}
		products = append(products, row.product)
		switch row.evidence {
		case paperEvidencePatch:
			confirmed = confirmed || patchMatch
		case paperEvidenceIdentity:
			confirmed = confirmed || titleMatch || mainClassMatch
		case paperEvidenceHint:
		}
	}
	return mostDerivedPaperProducts(products), confirmed
}

// mostDerivedPaperProducts drops every confirmed product that another
// confirmed product derives from. Siblings stay separate claims.
func mostDerivedPaperProducts(products []server.Product) []server.Product {
	unique := make([]server.Product, 0, len(products))
	for _, product := range products {
		if product != server.ProductUnknown && !slices.Contains(unique, product) {
			unique = append(unique, product)
		}
	}
	ancestors := make(map[server.Product]bool, len(unique))
	for _, product := range unique {
		for parent := paperProductParent(product); parent !=
			server.ProductUnknown; parent = paperProductParent(parent) {
			ancestors[parent] = true
		}
	}
	derived := make([]server.Product, 0, len(unique))
	for _, product := range unique {
		if !ancestors[product] {
			derived = append(derived, product)
		}
	}
	slices.SortFunc(derived, func(left, right server.Product) int {
		return strings.Compare(left.String(), right.String())
	})
	return derived
}

func paperRow(product server.Product) (paperBrandRow, bool) {
	for _, row := range paperBrandRows {
		if row.product == product {
			return row, true
		}
	}
	return paperBrandRow{}, false
}

func paperProductParent(product server.Product) server.Product {
	row, ok := paperRow(product)
	if !ok {
		return server.ProductUnknown
	}
	return row.parent
}

func paperPluginAPIProduct(product server.Product) paperPluginAPI {
	row, ok := paperRow(product)
	if !ok {
		return paperAPIPaper
	}
	return row.pluginAPI
}

func paperBukkitConfirmed(
	manifest []map[string]string,
	metaMainClass string,
) bool {
	return manifestMainValue(manifest, "main-class") == bukkitManifestMainClass ||
		strings.EqualFold(
			manifestMainValue(manifest, "implementation-title"),
			bukkitImplementationCraftBukkit,
		) ||
		metaMainClass == bukkitManifestMainClass
}

// paperGameVersion reads the Minecraft release from version.json, the main
// manifest, the embedded versions list, or the legacy patch properties.
func paperGameVersion(
	p *probe,
	manifest []map[string]string,
	properties map[string]string,
) version.Version {
	if data, ok := p.entry(mojangVersionJSONEntry); ok {
		if spec, err := readVersionJSON(data); err == nil {
			if gameVersion := spec.gameVersion(); concreteVersion(gameVersion) {
				return gameVersion
			}
		}
	}
	implementation := manifestMainValue(manifest, "implementation-version")
	if gameVersion := minecraftVersionPrefix(implementation); concreteVersion(gameVersion) {
		return gameVersion
	}
	if gameVersion := paperVersionsListVersion(p); concreteVersion(gameVersion) {
		return gameVersion
	}
	patchVersion := strings.TrimSpace(properties["version"])
	if isMinecraftReleaseVersion(patchVersion) {
		return version.Version(patchVersion)
	}
	return version.Unknown
}

// paperVersionsListVersion returns the Minecraft release named by one
// META-INF/versions.list line, or Unknown.
func paperVersionsListVersion(p *probe) version.Version {
	for _, line := range p.lines(paperVersionsListPath) {
		_, rest, ok := strings.Cut(line, "\t")
		if !ok {
			continue
		}
		field, _, _ := strings.Cut(rest, "\t")
		if candidate := strings.TrimSpace(field); isMinecraftReleaseVersion(candidate) {
			return version.Version(candidate)
		}
	}
	return version.Unknown
}

// paperBuildFromFilename recovers the build number that the paperclip jar
// itself does not carry. The convention is <fork>-<minecraft>-<build>.jar;
// a renamed jar falls back to the published-build digest in init.
func paperBuildFromFilename(
	filePath string,
	fork string,
	gameVersion version.Version,
) version.Version {
	if !concreteVersion(gameVersion) {
		return version.Unknown
	}
	pattern := regexp.MustCompile(
		`^` + regexp.QuoteMeta(fork) +
			`-(\d+(?:\.\d+)*)-(\d+)(?:[-+].*)?\.jar$`,
	)
	match := pattern.FindStringSubmatch(filepath.Base(filePath))
	if len(match) != 3 || match[1] != gameVersion.String() {
		return version.Unknown
	}
	return version.Version(match[2])
}

func matchesAnyTitle(actual []string, wanted []string) bool {
	return slices.ContainsFunc(actual, func(title string) bool {
		return title != "" && slices.ContainsFunc(wanted, func(candidate string) bool {
			return strings.EqualFold(title, candidate)
		})
	})
}

func matchesAnyMainClass(mainClasses []string, tokens []string) bool {
	return slices.ContainsFunc(mainClasses, func(mainClass string) bool {
		if mainClass == "" {
			return false
		}
		lowered := strings.ToLower(mainClass)
		return slices.ContainsFunc(tokens, func(token string) bool {
			return strings.Contains(lowered, token)
		})
	})
}

func matchesAnyPatch(
	properties map[string]string,
	patches []string,
) bool {
	value := properties["patch"]
	for _, token := range patches {
		if strings.Contains(value, token) {
			return true
		}
	}
	return false
}

func linesContain(lines []string, want string) bool {
	return slices.ContainsFunc(lines, func(line string) bool {
		return strings.Contains(line, want)
	})
}
