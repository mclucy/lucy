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

func (p Product) String() string { return string(p) }

// Ecosystem returns the package ecosystem p natively serves, or
// catalog.EcosystemUnspecified when p serves none on its own.
func (p Product) Ecosystem() catalog.Ecosystem { return productDefinitions[p].Ecosystem }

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

func (p Product) SupportsCreate() bool { return productDefinitions[p].SupportsCreate }

// TracksMinecraftChannels reports whether p supports new releases and snapshots as they ship.
func (p Product) TracksMinecraftChannels() bool {
	return productDefinitions[p].TracksMinecraftChannels
}

func (p Product) CoreVersionExample() string { return productDefinitions[p].CoreVersionExample }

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
func LoaderComponentName(ecosystem catalog.Ecosystem, spelling string) (catalog.Name, bool) {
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

func rank(tier, order int) *preferenceRank { return &preferenceRank{Tier: tier, Order: order} }

// Canonical names and aliases match with or without the native ecosystem.
// QualifiedAliases require it, so "forge" can identify SpongeForge only in Sponge.
var productDefinitions = map[Product]productDefinition{
	ProductMinecraft: {
		Title: "Minecraft", Ecosystem: catalog.EcosystemMinecraft,
		Preference:     rank(4, 0),
		Aliases:        []catalog.Name{"mc", "vanilla"},
		SupportsCreate: true, TracksMinecraftChannels: true,
	},
	ProductFabric: {
		Title: "Fabric", Ecosystem: catalog.EcosystemFabric,
		Preference: rank(1, 2),
		Loader: loaderDefinition{
			Component: "fabric-loader",
			Spellings: []catalog.Name{"fabric", "fabricloader"},
		},
		Aliases:        []catalog.Name{"fabric-loader"},
		SupportsCreate: true, TracksMinecraftChannels: true,
		CoreVersionExample: "0.16.9",
	},
	ProductQuilt: {
		Title: "Quilt", Ecosystem: catalog.EcosystemQuilt,
		Preference: rank(1, 3),
		Loader: loaderDefinition{
			Component: "quilt-loader",
			Spellings: []catalog.Name{"quilt", "quiltloader"},
		},
		Aliases:        []catalog.Name{"quilt-loader"},
		SupportsCreate: true, TracksMinecraftChannels: true,
		CoreVersionExample: "0.27.1",
	},
	ProductForge: {
		Title: "Forge", Ecosystem: catalog.EcosystemForge,
		Preference:               rank(1, 1),
		Loader:                   loaderDefinition{Component: "forge"},
		SupportsCreate:           true,
		CoreVersionExample:       "47.3.0",
		InstallerVersionArgument: "--fml.forgeVersion",
	},
	ProductNeoForge: {
		Title: "NeoForge", Ecosystem: catalog.EcosystemNeoForge,
		Preference:               rank(1, 0),
		Loader:                   loaderDefinition{Component: "neoforge"},
		SupportsCreate:           true,
		CoreVersionExample:       "21.1.233",
		InstallerVersionArgument: "--fml.neoForgeVersion",
	},
	ProductMCDReforged: {
		Title: "MCDReforged", Ecosystem: catalog.EcosystemMCDR,
		Aliases: []catalog.Name{"mcdr"},
	},
	ProductCraftBukkit: {
		Title: "CraftBukkit", Ecosystem: catalog.EcosystemBukkit,
		Preference: rank(3, 2),
		Aliases:    []catalog.Name{"bukkit"},
	},
	ProductSpigot: {
		Title: "Spigot", Ecosystem: catalog.EcosystemBukkit,
		Preference: rank(3, 1),
	},
	ProductPaper: {
		Title: "Paper", Ecosystem: catalog.EcosystemPaper,
		Preference:     rank(3, 0),
		SupportsCreate: true, SupportsStableCoreVersion: true,
		CoreVersionExample: "232",
	},
	ProductPurpur: {
		Title: "Purpur", Ecosystem: catalog.EcosystemPaper,
		Preference:         rank(2, 4),
		SupportsCreate:     true,
		CoreVersionExample: "latest",
	},
	ProductFolia: {
		Title: "Folia", Ecosystem: catalog.EcosystemPaper,
		Preference: rank(2, 5),
	},
	ProductLeaves: {
		Title: "Leaves", Ecosystem: catalog.EcosystemPaper,
		Preference: rank(2, 6),
	},
	ProductArclight: {
		Title: "Arclight", Preference: rank(0, 1),
	},
	ProductArclightForge: {
		Title: "Arclight Forge", Preference: rank(0, 1),
	},
	ProductArclightNeoForge: {
		Title: "Arclight NeoForge", Preference: rank(0, 1),
	},
	ProductArclightFabric: {
		Title: "Arclight Fabric", Preference: rank(0, 1),
	},
	ProductCatServer: {
		Title: "CatServer", Preference: rank(0, 2),
	},
	ProductYouer: {
		Title: "Youer", Preference: rank(0, 0),
	},
	ProductReaper: {
		Title: "Reaper", Ecosystem: catalog.EcosystemPaper, Preference: rank(2, 0),
	},
	ProductLeaf: {
		Title: "Leaf", Ecosystem: catalog.EcosystemPaper, Preference: rank(2, 1),
	},
	ProductDivine: {
		Title: "Divine", Ecosystem: catalog.EcosystemPaper, Preference: rank(2, 2),
	},
	ProductPufferfish: {
		Title: "Pufferfish", Ecosystem: catalog.EcosystemPaper, Preference: rank(2, 3),
	},
	ProductSpongeVanilla: {
		Title: "SpongeVanilla", Ecosystem: catalog.EcosystemSponge,
		Preference:       rank(3, 3),
		Aliases:          []catalog.Name{"sponge"},
		QualifiedAliases: []catalog.Name{"vanilla", "minecraft", "mc"},
	},
	ProductSpongeForge: {
		Title: "SpongeForge", Ecosystem: catalog.EcosystemSponge,
		Preference:       rank(0, 4),
		QualifiedAliases: []catalog.Name{"forge"},
	},
	ProductSpongeNeo: {
		Title: "SpongeNeo", Ecosystem: catalog.EcosystemSponge,
		Preference:       rank(0, 3),
		QualifiedAliases: []catalog.Name{"neo", "neoforge"},
	},
	ProductBungeeCord: {
		Title: "BungeeCord", Ecosystem: catalog.EcosystemBungeeCord,
		Preference: rank(5, 0),
	},
	ProductVelocity: {
		Title: "Velocity", Ecosystem: catalog.EcosystemVelocity,
		Preference: rank(5, 0),
	},
	ProductWaterfall: {
		Title: "Waterfall", Ecosystem: catalog.EcosystemBungeeCord,
		Preference: rank(5, 0),
	},
}

// NormalizeProduct resolves a request against the server product
// catalog. Provider is intentionally not considered.
func NormalizeProduct(request catalog.VersionedRef) (Match, bool) {
	name := strings.ToLower(request.Name.String())
	ecosystem := request.Ecosystem
	if definition, ok := productDefinitions[Product(name)]; ok &&
		(ecosystem.IsUnspecified() || ecosystem == definition.Ecosystem) {
		return Match{Product: Product(name), Ecosystem: definition.Ecosystem}, true
	}
	for product, definition := range productDefinitions {
		if !ecosystem.IsUnspecified() && ecosystem != definition.Ecosystem {
			continue
		}
		if slices.Contains(definition.Aliases, catalog.Name(name)) ||
			(!ecosystem.IsUnspecified() &&
				slices.Contains(definition.QualifiedAliases, catalog.Name(name))) {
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
			if definition.Loader.recognizes(name) {
				product, known = candidate, true
				break
			}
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

// Products lists every defined product in canonical name order.
func Products() []Product {
	products := make([]Product, 0, len(productDefinitions))
	for product := range productDefinitions {
		if product == ProductUnknown {
			continue
		}
		products = append(products, product)
	}
	slices.Sort(products)
	return products
}
