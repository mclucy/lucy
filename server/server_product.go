package server

import (
	"slices"
	"strings"

	"github.com/mclucy/lucy/catalog"
)

// Product identifies the executable server product. It is the ground
// fact about what the server runs; an Ecosystem describes what it can serve.
type Product string

const (
	ProductUnknown Product = ""

	ProductMinecraft        Product = "minecraft"
	ProductFabric           Product = "fabric"
	ProductQuilt            Product = "quilt"
	ProductForge            Product = "forge"
	ProductNeoForge         Product = "neoforge"
	ProductMCDReforged      Product = "mcdreforged"
	ProductCraftBukkit      Product = "craftbukkit"
	ProductSpigot           Product = "spigot"
	ProductPaper            Product = "paper"
	ProductPurpur           Product = "purpur"
	ProductFolia            Product = "folia"
	ProductLeaves           Product = "leaves"
	ProductArclight         Product = "arclight"
	ProductArclightForge    Product = "arclight-forge"
	ProductArclightNeoForge Product = "arclight-neoforge"
	ProductArclightFabric   Product = "arclight-fabric"
	ProductCatServer        Product = "catserver"
	ProductYouer            Product = "youer"
	ProductSpongeVanilla    Product = "spongevanilla"
	ProductSpongeForge      Product = "spongeforge"
	ProductSpongeNeo        Product = "spongeneo"
	ProductBungeeCord       Product = "bungeecord"
	ProductVelocity         Product = "velocity"
	ProductWaterfall        Product = "waterfall"
	ProductReaper           Product = "reaper"
	ProductLeaf             Product = "leaf"
	ProductDivine           Product = "divine"
	ProductPufferfish       Product = "pufferfish"
)

func (p Product) String() string {
	return string(p)
}

// Ecosystem returns the package ecosystem p natively serves, or
// catalog.EcosystemUnspecified when p serves none on its own.
func (p Product) Ecosystem() catalog.Ecosystem {
	return productDefinitions[p].Ecosystem
}

// Title returns the presentation name of p.
func (p Product) Title() string {
	if definition, ok := productDefinitions[p]; ok {
		return definition.Title
	}
	return "Unknown"
}

// LoaderComponent returns the runtime component name p reports as a mod
// loader, or an empty name when p is not a mod loader.
func (p Product) LoaderComponent() catalog.Name {
	return productDefinitions[p].Loader.Component
}

func (p Product) SupportsCreate() bool {
	return productDefinitions[p].SupportsCreate
}

// TracksMinecraftChannels reports whether p supports new releases and snapshots as they ship.
func (p Product) TracksMinecraftChannels() bool {
	return productDefinitions[p].TracksMinecraftChannels
}

func (p Product) CoreVersionExample() string {
	return productDefinitions[p].CoreVersionExample
}

func (p Product) SupportsStableCoreVersion() bool {
	return productDefinitions[p].SupportsStableCoreVersion
}

// InstallerVersionArgument is empty for products without a profiled installer.
func (p Product) InstallerVersionArgument() string {
	return productDefinitions[p].InstallerVersionArgument
}

// LoaderEcosystem returns the ecosystem of the mod loader that spelling
// names, or catalog.EcosystemUnspecified. Only loader component spellings
// match; product aliases such as "paper" do not.
func LoaderEcosystem(spelling string) catalog.Ecosystem {
	name := catalog.Name(strings.ToLower(strings.TrimSpace(spelling)))
	for _, definition := range productDefinitions {
		if definition.Loader.recognizes(name) {
			return definition.Ecosystem
		}
	}
	return catalog.EcosystemUnspecified
}

// LoaderComponentName returns the component name that the mod loader of
// ecosystem reports for spelling. The second result reports whether spelling
// names that loader.
func LoaderComponentName(
	ecosystem catalog.Ecosystem,
	spelling string,
) (catalog.Name, bool) {
	name := catalog.Name(strings.ToLower(strings.TrimSpace(spelling)))
	for _, definition := range productDefinitions {
		if definition.Ecosystem != ecosystem || !definition.Loader.recognizes(name) {
			continue
		}
		return definition.Loader.Component, true
	}
	return "", false
}

type Match struct {
	Product   Product
	Ecosystem catalog.Ecosystem
}

// loaderDefinition names the runtime component a mod loader reports.
type loaderDefinition struct {
	// Component is the component name the loader reports.
	Component catalog.Name
	// Spellings are the other accepted names of that component, such as the
	// name without the hyphen.
	Spellings []catalog.Name
}

func (l loaderDefinition) recognizes(name catalog.Name) bool {
	if name == "" || l.Component == "" {
		return false
	}
	return name == l.Component || slices.Contains(l.Spellings, name)
}

type productDefinition struct {
	Title                     string
	Ecosystem                 catalog.Ecosystem
	Loader                    loaderDefinition
	Aliases                   []catalog.Name
	QualifiedAliases          []catalog.Name
	SupportsCreate            bool
	TracksMinecraftChannels   bool
	CoreVersionExample        string
	SupportsStableCoreVersion bool
	InstallerVersionArgument  string
	// Preference ranks an observed runtime whose primary spelling maps to
	// this product. Lower tiers, then lower orders, win.
	Preference *preferenceRank
}

type preferenceRank struct {
	Tier  int
	Order int
}

// Canonical names and aliases match with or without the native ecosystem.
// QualifiedAliases require it, so "forge" can identify SpongeForge only in Sponge.
var productDefinitions = map[Product]productDefinition{
	ProductMinecraft: {
		Preference:              &preferenceRank{Tier: 4, Order: 0},
		Title:                   "Minecraft",
		Ecosystem:               catalog.EcosystemMinecraft,
		Aliases:                 []catalog.Name{"mc", "vanilla"},
		SupportsCreate:          true,
		TracksMinecraftChannels: true,
	},
	ProductFabric: {
		Preference: &preferenceRank{Tier: 1, Order: 2},
		Title:      "Fabric",
		Ecosystem:  catalog.EcosystemFabric,
		Loader: loaderDefinition{
			Component: "fabric-loader",
			Spellings: []catalog.Name{"fabric", "fabricloader"},
		},
		Aliases:                 []catalog.Name{"fabric-loader"},
		SupportsCreate:          true,
		TracksMinecraftChannels: true,
		CoreVersionExample:      "0.16.9",
	},
	ProductQuilt: {
		Preference: &preferenceRank{Tier: 1, Order: 3},
		Title:      "Quilt",
		Ecosystem:  catalog.EcosystemQuilt,
		Loader: loaderDefinition{
			Component: "quilt-loader",
			Spellings: []catalog.Name{"quilt", "quiltloader"},
		},
		Aliases:                 []catalog.Name{"quilt-loader"},
		SupportsCreate:          true,
		TracksMinecraftChannels: true,
		CoreVersionExample:      "0.27.1",
	},
	ProductForge: {
		Preference:               &preferenceRank{Tier: 1, Order: 1},
		Title:                    "Forge",
		Ecosystem:                catalog.EcosystemForge,
		Loader:                   loaderDefinition{Component: "forge"},
		SupportsCreate:           true,
		CoreVersionExample:       "47.3.0",
		InstallerVersionArgument: "--fml.forgeVersion",
	},
	ProductNeoForge: {
		Preference:               &preferenceRank{Tier: 1, Order: 0},
		Title:                    "NeoForge",
		Ecosystem:                catalog.EcosystemNeoForge,
		Loader:                   loaderDefinition{Component: "neoforge"},
		SupportsCreate:           true,
		CoreVersionExample:       "21.1.233",
		InstallerVersionArgument: "--fml.neoForgeVersion",
	},
	ProductMCDReforged: {
		Title:     "MCDReforged",
		Ecosystem: catalog.EcosystemMCDR,
		Aliases:   []catalog.Name{"mcdr"},
	},
	ProductCraftBukkit: {
		Preference: &preferenceRank{Tier: 3, Order: 2},
		Title:      "CraftBukkit",
		Ecosystem:  catalog.EcosystemBukkit,
		Aliases:    []catalog.Name{"bukkit"},
	},
	ProductSpigot: {
		Preference: &preferenceRank{Tier: 3, Order: 1},
		Title:      "Spigot",
		Ecosystem:  catalog.EcosystemBukkit,
	},
	ProductPaper: {
		Preference:                &preferenceRank{Tier: 3, Order: 0},
		Title:                     "Paper",
		Ecosystem:                 catalog.EcosystemPaper,
		SupportsCreate:            true,
		CoreVersionExample:        "232",
		SupportsStableCoreVersion: true,
	},
	ProductPurpur: {
		Preference:         &preferenceRank{Tier: 2, Order: 4},
		Title:              "Purpur",
		Ecosystem:          catalog.EcosystemPaper,
		SupportsCreate:     true,
		CoreVersionExample: "latest",
	},
	ProductFolia: {
		Preference: &preferenceRank{Tier: 2, Order: 5},
		Title:      "Folia",
		Ecosystem:  catalog.EcosystemPaper,
	},
	ProductLeaves: {
		Preference: &preferenceRank{Tier: 2, Order: 6},
		Title:      "Leaves",
		Ecosystem:  catalog.EcosystemPaper,
	},
	ProductArclight: {
		Title:      "Arclight",
		Preference: &preferenceRank{Tier: 0, Order: 1},
	},
	ProductArclightForge: {
		Title:      "Arclight Forge",
		Preference: &preferenceRank{Tier: 0, Order: 1},
	},
	ProductArclightNeoForge: {
		Title:      "Arclight NeoForge",
		Preference: &preferenceRank{Tier: 0, Order: 1},
	},
	ProductArclightFabric: {
		Title:      "Arclight Fabric",
		Preference: &preferenceRank{Tier: 0, Order: 1},
	},
	ProductCatServer: {
		Title:      "CatServer",
		Preference: &preferenceRank{Tier: 0, Order: 2},
	},
	ProductYouer: {
		Title:      "Youer",
		Preference: &preferenceRank{Tier: 0, Order: 0},
	},
	ProductReaper: {
		Title:      "Reaper",
		Ecosystem:  catalog.EcosystemPaper,
		Preference: &preferenceRank{Tier: 2, Order: 0},
	},
	ProductLeaf: {
		Title:      "Leaf",
		Ecosystem:  catalog.EcosystemPaper,
		Preference: &preferenceRank{Tier: 2, Order: 1},
	},
	ProductDivine: {
		Title:      "Divine",
		Ecosystem:  catalog.EcosystemPaper,
		Preference: &preferenceRank{Tier: 2, Order: 2},
	},
	ProductPufferfish: {
		Title:      "Pufferfish",
		Ecosystem:  catalog.EcosystemPaper,
		Preference: &preferenceRank{Tier: 2, Order: 3},
	},
	ProductSpongeVanilla: {
		Preference:       &preferenceRank{Tier: 3, Order: 3},
		Title:            "SpongeVanilla",
		Ecosystem:        catalog.EcosystemSponge,
		Aliases:          []catalog.Name{"sponge"},
		QualifiedAliases: []catalog.Name{"vanilla", "minecraft", "mc"},
	},
	ProductSpongeForge: {
		Preference:       &preferenceRank{Tier: 0, Order: 4},
		Title:            "SpongeForge",
		Ecosystem:        catalog.EcosystemSponge,
		QualifiedAliases: []catalog.Name{"forge"},
	},
	ProductSpongeNeo: {
		Preference:       &preferenceRank{Tier: 0, Order: 3},
		Title:            "SpongeNeo",
		Ecosystem:        catalog.EcosystemSponge,
		QualifiedAliases: []catalog.Name{"neo", "neoforge"},
	},
	ProductBungeeCord: {
		Preference: &preferenceRank{Tier: 5, Order: 0},
		Title:      "BungeeCord",
		Ecosystem:  catalog.EcosystemBungeeCord,
	},
	ProductVelocity: {
		Preference: &preferenceRank{Tier: 5, Order: 0},
		Title:      "Velocity",
		Ecosystem:  catalog.EcosystemVelocity,
	},
	ProductWaterfall: {
		Preference: &preferenceRank{Tier: 5, Order: 0},
		Title:      "Waterfall",
		Ecosystem:  catalog.EcosystemBungeeCord,
	},
}

// NormalizeProduct resolves a request against the server product
// catalog. Provider is intentionally not considered.
func NormalizeProduct(request catalog.VersionedRef) (Match, bool) {
	name := strings.ToLower(request.Name.String())
	ecosystem := request.Ecosystem
	product := Product(name)
	if definition, ok := productDefinitions[product]; ok &&
		(ecosystem.IsUnspecified() || ecosystem == definition.Ecosystem) {
		return Match{Product: product, Ecosystem: definition.Ecosystem}, true
	}
	for product, definition := range productDefinitions {
		if !ecosystem.IsUnspecified() && ecosystem != definition.Ecosystem {
			continue
		}
		if slices.Contains(definition.Aliases, catalog.Name(name)) ||
			(!ecosystem.IsUnspecified() && slices.Contains(definition.QualifiedAliases, catalog.Name(name))) {
			return Match{Product: product, Ecosystem: definition.Ecosystem}, true
		}
	}
	return Match{}, false
}

// PreferenceRank returns the observation preference rank of a product or
// loader spelling. Lower tiers, then lower orders, win. A spelling that names
// no ranked product returns false.
func PreferenceRank(spelling string) (tier, order int, ok bool) {
	product, known := ParseProduct(spelling)
	if !known {
		name := catalog.Name(strings.ToLower(strings.TrimSpace(spelling)))
		for candidate, definition := range productDefinitions {
			if !definition.Loader.recognizes(name) {
				continue
			}
			product, known = candidate, true
			break
		}
	}
	if !known {
		return 0, 0, false
	}
	definition, exists := productDefinitions[product]
	if !exists || definition.Preference == nil {
		return 0, 0, false
	}
	return definition.Preference.Tier, definition.Preference.Order, true
}

// ParseProduct resolves a product spelling without an ecosystem
// qualifier. It is used for persisted server declarations.
func ParseProduct(name string) (Product, bool) {
	match, ok := NormalizeProduct(catalog.VersionedRef{
		Name: catalog.Name(strings.TrimSpace(name)),
	})
	return match.Product, ok
}

func IsProduct(request catalog.VersionedRef) bool {
	_, ok := NormalizeProduct(request)
	return ok
}
