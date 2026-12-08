package workspace

import (
	"slices"
	"strings"

	"github.com/mclucy/lucy/catalog"
	serverpkg "github.com/mclucy/lucy/server"
	"github.com/mclucy/lucy/workspace/discovery"
)

// ServedEcosystem is one ecosystem that a runtime can serve with a
// compatibility note.
type ServedEcosystem struct {
	Ecosystem     catalog.Ecosystem `json:"ecosystem"`
	Compatibility Compatibility     `json:"compatibility"`
}

// ServedEcosystems lists the package ecosystems an observed workspace
// can serve. The list contains:
//
//   - direct ecosystems from the detected runtime
//   - bridged ecosystems through installed packages. Example: Sinytra
//     Connector
//
// Consumers should call this method. selectionServedEcosystems gives only the
// direct ecosystems.
func (ws *Workspace) ServedEcosystems() []ServedEcosystem {
	if ws == nil {
		return nil
	}
	offers := selectionServedEcosystems(ws.Runtime())
	if !hasDirectOffer(offers, catalog.EcosystemForge) &&
		!hasDirectOffer(offers, catalog.EcosystemNeoForge) {
		return offers
	}
	for _, pkg := range ws.Packages {
		if isConnectorBridgePackage(pkg) {
			return appendServedEcosystem(offers, catalog.EcosystemFabric, CompatDegraded)
		}
	}
	return offers
}

// ProductServedEcosystems derives native offers from a server product and its
// loader components, independent of installed packages.
func ProductServedEcosystems(
	product catalog.VersionedRef,
	components []catalog.VersionedRef,
) []ServedEcosystem {
	return productServedEcosystems(product.Name.String(), product, components)
}

// selectionServedEcosystems derives offers from the selected installation
// identity only; installed packages never contribute.
func selectionServedEcosystems(
	selection *discovery.Selected,
) []ServedEcosystem {
	if selection == nil || !selection.IsValid() || selection.Installation == nil {
		return nil
	}
	identity := selection.Installation.Identity
	return productServedEcosystems(
		identity.PrimaryRef().Name.String(),
		identity.PrimaryRef(),
		identity.Components(),
	)
}

// fixedProductOffers lists the ecosystems a hybrid product serves with no
// dependency on its observed components.
var fixedProductOffers = map[string][]catalog.Ecosystem{
	"catserver":  {catalog.EcosystemForge, catalog.EcosystemBukkit},
	"youer":      {catalog.EcosystemNeoForge, catalog.EcosystemPaper, catalog.EcosystemBukkit},
	"velocity":   {catalog.EcosystemVelocity},
	"bungeecord": {catalog.EcosystemBungeeCord},
	"waterfall":  {catalog.EcosystemBungeeCord},
}

func productServedEcosystems(
	name string,
	primary catalog.VersionedRef,
	components []catalog.VersionedRef,
) []ServedEcosystem {
	name = strings.ToLower(strings.TrimSpace(name))
	offers := make([]ServedEcosystem, 0, 3)
	switch {
	case name == "arclight" || name == "arclight-forge" ||
		name == "arclight-neoforge" || name == "arclight-fabric":
		// Hybrid products bridge ecosystems that no loader table row
		// expresses, such as Arclight serving both Forge and Bukkit.
		offers = arclightOffers(name, components)
	case name == "spongevanilla" || name == "spongeforge" ||
		name == "spongeneo":
		offers = appendServedEcosystem(offers, catalog.EcosystemSponge, CompatFull)
		for _, ecosystem := range selectedLoaderEcosystems(components) {
			if ecosystem != catalog.EcosystemFabric {
				offers = appendServedEcosystem(offers, ecosystem, CompatFull)
			}
		}
	default:
		if ecosystems, ok := fixedProductOffers[name]; ok {
			for _, ecosystem := range ecosystems {
				offers = appendServedEcosystem(offers, ecosystem, CompatFull)
			}
			break
		}
		offers = appendProductOffers(offers, primary, name)
	}
	return offers
}

func arclightOffers(name string, components []catalog.VersionedRef) []ServedEcosystem {
	var offers []ServedEcosystem
	switch name {
	case "arclight-forge":
		offers = appendServedEcosystem(offers, catalog.EcosystemForge, CompatFull)
	case "arclight-neoforge":
		offers = appendServedEcosystem(offers, catalog.EcosystemNeoForge, CompatFull)
	case "arclight-fabric":
		offers = appendServedEcosystem(offers, catalog.EcosystemFabric, CompatFull)
	default:
		for _, ecosystem := range selectedLoaderEcosystems(components) {
			offers = appendServedEcosystem(offers, ecosystem, CompatFull)
		}
	}
	if len(offers) == 0 {
		return nil
	}
	return appendServedEcosystem(offers, catalog.EcosystemBukkit, CompatFull)
}

// appendProductOffers adds the ecosystems a product serves on its own. A
// product without a package family serves no packages, unless its name
// resolves to one that does.
func appendProductOffers(
	offers []ServedEcosystem,
	primary catalog.VersionedRef,
	name string,
) []ServedEcosystem {
	ecosystem := primary.Ecosystem
	if ecosystem.IsUnspecified() {
		if product, ok := serverpkg.ParseProduct(name); ok {
			ecosystem = product.Ecosystem()
		}
	}
	if !ecosystem.ServesPackages() {
		return offers
	}
	for _, served := range ecosystem.Loads() {
		offers = appendServedEcosystem(offers, served, CompatFull)
	}
	return offers
}

func appendServedEcosystem(
	offers []ServedEcosystem,
	ecosystem catalog.Ecosystem,
	compatibility Compatibility,
) []ServedEcosystem {
	if ecosystem == catalog.EcosystemUnspecified {
		return offers
	}
	for i := range offers {
		if offers[i].Ecosystem != ecosystem {
			continue
		}
		if compatibility == CompatFull {
			offers[i].Compatibility = compatibility
		}
		return offers
	}
	return append(offers, ServedEcosystem{
		Compatibility: compatibility,
		Ecosystem:     ecosystem,
	})
}

func selectedLoaderEcosystems(
	components []catalog.VersionedRef,
) []catalog.Ecosystem {
	var ecosystems []catalog.Ecosystem
	for _, component := range components {
		if _, ok := serverpkg.LoaderComponentName(
			component.Ecosystem,
			component.Name.String(),
		); !ok {
			continue
		}
		ecosystems = appendUniqueEcosystem(ecosystems, component.Ecosystem)
	}
	return ecosystems
}

func appendUniqueEcosystem(
	ecosystems []catalog.Ecosystem,
	ecosystem catalog.Ecosystem,
) []catalog.Ecosystem {
	if slices.Contains(ecosystems, ecosystem) {
		return ecosystems
	}
	return append(ecosystems, ecosystem)
}

func hasDirectOffer(
	offers []ServedEcosystem,
	ecosystem catalog.Ecosystem,
) bool {
	return slices.ContainsFunc(offers, func(offer ServedEcosystem) bool {
		return offer.Ecosystem == ecosystem && offer.Compatibility == CompatFull
	})
}

// isConnectorBridgePackage reports whether pkg is Sinytra Connector. The
// mod id varied over time:
//
//   - "connectormod": FML modId of releases up to 1.20.1
//   - "connector": FML modId since 1.21 (renamed per
//     https://github.com/Sinytra/Connector/discussions/1293) and the
//     Modrinth project slug
//   - "sinytra-connector": the CurseForge project slug
func isConnectorBridgePackage(pkg DiscoveredPackage) bool {
	if pkg.ID.Ecosystem != catalog.EcosystemForge &&
		pkg.ID.Ecosystem != catalog.EcosystemNeoForge {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(pkg.ID.Name.String())) {
	case "sinytra-connector", "connector", "connectormod":
		return true
	}
	return false
}
