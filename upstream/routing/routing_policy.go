package routing

import (
	"slices"

	"github.com/mclucy/lucy/catalog"
)

// providersInPriorityOrder is the provider preference order shared by
// ecosystem selection and hash lookup order.
var providersInPriorityOrder = []catalog.Provider{
	catalog.ProviderModrinth,
	catalog.ProviderCurseForge,
	catalog.ProviderHangar,
	catalog.ProviderSpiget,
	catalog.ProviderMCDR,
}

// searchEcosystems lists the ecosystems each provider serves.
var searchEcosystems = map[catalog.Provider][]catalog.Ecosystem{
	catalog.ProviderModrinth: {
		catalog.EcosystemFabric,
		catalog.EcosystemQuilt,
		catalog.EcosystemForge,
		catalog.EcosystemNeoForge,
		catalog.EcosystemBukkit,
		catalog.EcosystemPaper,
	},
	catalog.ProviderCurseForge: {
		catalog.EcosystemFabric,
		catalog.EcosystemQuilt,
		catalog.EcosystemForge,
		catalog.EcosystemNeoForge,
	},
	catalog.ProviderHangar: {
		catalog.EcosystemBukkit,
		catalog.EcosystemPaper,
	},
	catalog.ProviderSpiget: {
		catalog.EcosystemBukkit,
		catalog.EcosystemPaper,
	},
	catalog.ProviderMCDR: {
		catalog.EcosystemMCDR,
	},
}

// EcosystemSupportedBy reports whether provider serves ecosystem.
func EcosystemSupportedBy(
	provider catalog.Provider,
	ecosystem catalog.Ecosystem,
) bool {
	return slices.Contains(searchEcosystems[provider], ecosystem)
}

// autoProviders is the default candidate list for an unspecified platform.
// curseforge reports whether the configured provider instances include it.
func autoProviders(curseforge bool) []catalog.Provider {
	providers := []catalog.Provider{catalog.ProviderModrinth}
	if curseforge {
		providers = append(providers, catalog.ProviderCurseForge)
	}
	return append(providers, catalog.ProviderMCDR)
}

// providersForEcosystem returns the ordered providers that serve ecosystem,
// filtered by configured credentials.
func providersForEcosystem(
	ecosystem catalog.Ecosystem,
	curseforge bool,
) []catalog.Provider {
	if ecosystem == catalog.EcosystemUnspecified {
		return autoProviders(curseforge)
	}
	providers := make([]catalog.Provider, 0, len(providersInPriorityOrder))
	for _, provider := range providersInPriorityOrder {
		if !EcosystemSupportedBy(provider, ecosystem) {
			continue
		}
		if provider == catalog.ProviderCurseForge && !curseforge {
			continue
		}
		providers = append(providers, provider)
	}
	return providers
}
