package style

import (
	"embed"
	"io/fs"
	"regexp"
	"strings"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/server"
	"github.com/mclucy/lucy/version"
)

// Logo selects the status view's platform logo.
type Logo uint8

const (
	// LogoNone omits the logo.
	LogoNone Logo = iota
	// LogoSmall shows the compact art.
	LogoSmall
	// LogoLarge shows the full-size art.
	LogoLarge
)

// ParseLogo parses a --logo flag value; an empty value selects the small logo.
func ParseLogo(s string) (Logo, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "small":
		return LogoSmall, true
	case "none":
		return LogoNone, true
	case "large":
		return LogoLarge, true
	default:
		return LogoSmall, false
	}
}

// Art returns the logo art for the product at the selected size. Colored art
// is used when the theme allows color and the asset exists.
func (l Logo) Art(
	product server.Product,
	ecosystem catalog.Ecosystem,
	minecraftVersion version.Version,
	theme Theme,
) string {
	size, ok := l.size()
	if !ok {
		return ""
	}
	name := logoAssetName(product, ecosystem, minecraftVersion)
	if name == "" {
		return ""
	}
	if theme.Colors() {
		if art := embeddedLogoAssets[size+"_colored/"+name+".txt"]; art != "" {
			return art
		}
	}
	return embeddedLogoAssets[size+"_plain/"+name+".txt"]
}

func (l Logo) size() (string, bool) {
	switch l {
	case LogoSmall:
		return "small", true
	case LogoLarge:
		return "large", true
	case LogoNone:
	}
	return "", false
}

// The logo assets are generated from assets/logos.yaml by scripts/genlogo.
// Colored assets carry their own SGR escapes.
//
//go:embed assets/large_plain/*.txt assets/small_plain/*.txt assets/large_colored/*.txt assets/small_colored/*.txt
var logoAssets embed.FS

var embeddedLogoAssets = loadEmbeddedLogoAssets()

func loadEmbeddedLogoAssets() map[string]string {
	assets := make(map[string]string)
	err := fs.WalkDir(logoAssets, "assets", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		data, err := fs.ReadFile(logoAssets, path)
		if err != nil {
			return err
		}
		assets[strings.TrimPrefix(path, "assets/")] = string(data)
		return nil
	})
	if err != nil {
		panic(err)
	}
	return assets
}

func logoAssetName(
	product server.Product,
	ecosystem catalog.Ecosystem,
	minecraftVersion version.Version,
) string {
	name := strings.ToLower(strings.TrimSpace(product.String()))
	switch name {
	case "minecraft", "vanilla":
		if strings.Contains(strings.ToLower(minecraftVersion.String()), "snapshot") ||
			snapshotVersionPattern.MatchString(minecraftVersion.String()) {
			return "vanilla-snapshot"
		}
		return "vanilla"
	case "paper":
		return "papermc"
	case "mcdreforged":
		return "mcdr"
	case "bukkit", "craftbukkit":
		return "spigot"
	case "spongevanilla", "spongeforge", "spongeneo":
		return "sponge"
	}

	if embeddedLogoAssets["small_plain/"+name+".txt"] != "" {
		return name
	}

	switch ecosystem {
	case catalog.EcosystemFabric:
		return "fabric"
	case catalog.EcosystemForge:
		return "forge"
	case catalog.EcosystemNeoForge:
		return "neoforge"
	case catalog.EcosystemBukkit, catalog.EcosystemPaper:
		return "spigot"
	case catalog.EcosystemSponge:
		return "sponge"
	case catalog.EcosystemVelocity:
		return "velocity"
	case catalog.EcosystemMCDR:
		return "mcdr"
	case catalog.EcosystemUnspecified, catalog.EcosystemMinecraft,
		catalog.EcosystemQuilt, catalog.EcosystemBungeeCord:
	}
	return ""
}

var snapshotVersionPattern = regexp.MustCompile(`^\d\dw\d+[a-z]$`)
