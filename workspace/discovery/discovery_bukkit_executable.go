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

func inspectBukkitInstallation(
	s *scan,
	primary *artifact,
) ([]Installation, error) {
	manifest, ok, err := readProductManifest(s, primary)
	if err != nil || !ok {
		return nil, err
	}
	metaMainClass, err := readProductText(
		s,
		primary,
		paperMetaMainClassPath,
	)
	if err != nil {
		return nil, err
	}
	properties, err := readProductProperties(
		s,
		primary,
		paperPatchPropertiesPath,
	)
	if err != nil {
		return nil, err
	}
	libraries, err := readProductLines(s, primary, paperLibrariesListPath)
	if err != nil {
		return nil, err
	}

	legacyProducts, legacyConfirmed := paperLegacyProducts(
		manifest,
		metaMainClass,
		properties,
	)
	if !paperBukkitConfirmed(manifest, metaMainClass) && !legacyConfirmed {
		return nil, nil
	}
	products, err := paperProbedProducts(s, primary)
	if err != nil {
		return nil, err
	}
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

	gameVersion, err := paperGameVersion(s, primary, manifest, properties)
	if err != nil {
		return nil, err
	}
	installations := make([]Installation, 0, len(compatibilities))
	for _, compatibility := range compatibilities {
		fork := compatibility.fork()
		identity := NewPaperIdentity(
			fork,
			gameVersion,
			paperBuildFromFilename(primary.Path(), fork, gameVersion),
		)
		installation := NewInstallation(identity, primary.Path())
		installation.SetCore(primary.Path())
		installations = append(installations, installation)
	}
	return installations, nil
}

// paperProbedProducts returns the forks a jar proves by markers that predate
// the API library list. Legacy Paperclip jars carry these sidecars and
// launcher classes.
func paperProbedProducts(
	s *scan,
	primary *artifact,
) ([]server.Product, error) {
	var products []server.Product
	for _, probe := range paperForkProbes {
		var (
			found bool
			err   error
		)
		if probe.prefix {
			found, err = productEntryPrefixExists(s, primary, probe.entry)
		} else {
			found, err = productEntryExists(s, primary, probe.entry)
		}
		if err != nil {
			return nil, err
		}
		if found {
			products = append(products, probe.product)
		}
	}
	// The sidecars carry the Leaves build identity rather than a launchable
	// class, so only their content is evidence.
	buildInfo, err := readProductText(s, primary, paperBuildInfoPath)
	if err != nil {
		return nil, err
	}
	if strings.HasPrefix(buildInfo, paperBuildInfoLeavesPrefix) {
		products = append(products, server.ProductLeaves)
	}
	leavesclipVersion, err := readProductText(
		s,
		primary,
		paperLeavesclipVersionPath,
	)
	if err != nil {
		return nil, err
	}
	if leavesclipVersion != "" {
		products = append(products, server.ProductLeaves)
	}
	return products, nil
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
		for _, coordinate := range row.coordinates {
			if linesContain(libraries, coordinate+":") {
				products = append(products, row.product)
				break
			}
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
func mostDerivedPaperProducts(
	products []server.Product,
) []server.Product {
	seen := make(map[server.Product]bool, len(products))
	unique := make([]server.Product, 0, len(products))
	for _, product := range products {
		if product == server.ProductUnknown || seen[product] {
			continue
		}
		seen[product] = true
		unique = append(unique, product)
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
		if ancestors[product] {
			continue
		}
		derived = append(derived, product)
	}
	slices.SortFunc(derived, func(left, right server.Product) int {
		return strings.Compare(left.String(), right.String())
	})
	return derived
}

func paperProductParent(product server.Product) server.Product {
	for _, row := range paperBrandRows {
		if row.product == product {
			return row.parent
		}
	}
	return server.ProductUnknown
}

func paperPluginAPIProduct(product server.Product) paperPluginAPI {
	for _, row := range paperBrandRows {
		if row.product == product {
			return row.pluginAPI
		}
	}
	return paperAPIPaper
}

func paperBukkitConfirmed(
	manifest []map[string]string,
	metaMainClass string,
) bool {
	mainClass := manifestMainValue(manifest, "main-class")
	implementationTitle := manifestMainValue(
		manifest,
		"implementation-title",
	)
	return mainClass == bukkitManifestMainClass ||
		strings.EqualFold(
			implementationTitle,
			bukkitImplementationCraftBukkit,
		) ||
		metaMainClass == bukkitManifestMainClass
}

// paperGameVersion reads the Minecraft release from version.json, then the
// manifest implementation version, then the legacy patch properties.
func paperGameVersion(
	s *scan,
	primary *artifact,
	manifest []map[string]string,
	properties map[string]string,
) (version.Version, error) {
	data, ok, err := readProductEntry(s, primary, mojangVersionJSONEntry)
	if err != nil {
		return version.Unknown, err
	}
	if ok {
		if spec, err := readVersionJSON(data); err == nil {
			if gameVersion := spec.gameVersion(); hasConcreteVersion(
				gameVersion,
			) {
				return gameVersion, nil
			}
		}
	}
	if gameVersion := minecraftVersionPrefix(
		manifestMainValue(manifest, "implementation-version"),
	); hasConcreteVersion(gameVersion) {
		return gameVersion, nil
	}
	if gameVersion, err := paperVersionsListVersion(s, primary); err != nil {
		return version.Unknown, err
	} else if hasConcreteVersion(gameVersion) {
		return gameVersion, nil
	}
	patchVersion := strings.TrimSpace(properties["version"])
	if isMinecraftReleaseVersion(patchVersion) {
		return version.Version(patchVersion), nil
	}
	return version.Unknown, nil
}

// paperVersionsListVersion returns the Minecraft release named by one
// META-INF/versions.list line, or Unknown.
func paperVersionsListVersion(
	s *scan,
	primary *artifact,
) (version.Version, error) {
	lines, err := readProductLines(s, primary, paperVersionsListPath)
	if err != nil {
		return version.Unknown, err
	}
	for _, line := range lines {
		fields := strings.Split(line, "\t")
		if len(fields) < 2 {
			continue
		}
		candidate := strings.TrimSpace(fields[1])
		if isMinecraftReleaseVersion(candidate) {
			return version.Version(candidate), nil
		}
	}
	return version.Unknown, nil
}

// paperBuildFromFilename recovers the build number that the paperclip jar
// itself does not carry. The convention is <fork>-<minecraft>-<build>.jar;
// a renamed jar falls back to the published-build digest in init.
func paperBuildFromFilename(
	filePath string,
	fork string,
	gameVersion version.Version,
) version.Version {
	if !hasConcreteVersion(gameVersion) {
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
	for _, title := range actual {
		if title == "" {
			continue
		}
		for _, candidate := range wanted {
			if strings.EqualFold(title, candidate) {
				return true
			}
		}
	}
	return false
}

func matchesAnyMainClass(mainClasses []string, tokens []string) bool {
	for _, mainClass := range mainClasses {
		if mainClass == "" {
			continue
		}
		lowered := strings.ToLower(mainClass)
		for _, token := range tokens {
			if strings.Contains(lowered, token) {
				return true
			}
		}
	}
	return false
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
	for _, line := range lines {
		if strings.Contains(line, want) {
			return true
		}
	}
	return false
}
