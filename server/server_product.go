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
}

// Canonical names and aliases match with or without the native ecosystem.
// QualifiedAliases require it, so "forge" can identify SpongeForge only in Sponge.
var productDefinitions = map[Product]productDefinition{
	ProductMinecraft: {
		Title:                   "Minecraft",
		Ecosystem:               catalog.EcosystemMinecraft,
		Aliases:                 []catalog.Name{"mc", "vanilla"},
		SupportsCreate:          true,
		TracksMinecraftChannels: true,
	},
	ProductFabric: {
		Title:     "Fabric",
		Ecosystem: catalog.EcosystemFabric,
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
		Title:     "Quilt",
		Ecosystem: catalog.EcosystemQuilt,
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
		Title:                    "Forge",
		Ecosystem:                catalog.EcosystemForge,
		Loader:                   loaderDefinition{Component: "forge"},
		SupportsCreate:           true,
		CoreVersionExample:       "47.3.0",
		InstallerVersionArgument: "--fml.forgeVersion",
	},
	ProductNeoForge: {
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
		Title:     "CraftBukkit",
		Ecosystem: catalog.EcosystemBukkit,
		Aliases:   []catalog.Name{"bukkit"},
	},
	ProductSpigot: {
		Title:     "Spigot",
		Ecosystem: catalog.EcosystemBukkit,
	},
	ProductPaper: {
		Title:                     "Paper",
		Ecosystem:                 catalog.EcosystemPaper,
		SupportsCreate:            true,
		CoreVersionExample:        "232",
		SupportsStableCoreVersion: true,
	},
	ProductPurpur: {
		Title:              "Purpur",
		Ecosystem:          catalog.EcosystemPaper,
		SupportsCreate:     true,
		CoreVersionExample: "latest",
	},
	ProductFolia: {
		Title:     "Folia",
		Ecosystem: catalog.EcosystemPaper,
	},
	ProductLeaves: {
		Title:     "Leaves",
		Ecosystem: catalog.EcosystemPaper,
	},
	ProductArclight:         {Title: "Arclight"},
	ProductArclightForge:    {Title: "Arclight Forge"},
	ProductArclightNeoForge: {Title: "Arclight NeoForge"},
	ProductArclightFabric:   {Title: "Arclight Fabric"},
	ProductCatServer:        {Title: "CatServer"},
	ProductYouer:            {Title: "Youer"},
	ProductSpongeVanilla: {
		Title:            "SpongeVanilla",
		Ecosystem:        catalog.EcosystemSponge,
		Aliases:          []catalog.Name{"sponge"},
		QualifiedAliases: []catalog.Name{"vanilla", "minecraft", "mc"},
	},
	ProductSpongeForge: {
		Title:            "SpongeForge",
		Ecosystem:        catalog.EcosystemSponge,
		QualifiedAliases: []catalog.Name{"forge"},
	},
	ProductSpongeNeo: {
		Title:            "SpongeNeo",
		Ecosystem:        catalog.EcosystemSponge,
		QualifiedAliases: []catalog.Name{"neo", "neoforge"},
	},
	ProductBungeeCord: {
		Title:     "BungeeCord",
		Ecosystem: catalog.EcosystemBungeeCord,
	},
	ProductVelocity: {
		Title:     "Velocity",
		Ecosystem: catalog.EcosystemVelocity,
	},
	ProductWaterfall: {
		Title:     "Waterfall",
		Ecosystem: catalog.EcosystemBungeeCord,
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
