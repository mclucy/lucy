package catalog

import (
	"slices"
	"strings"
)

// Provider identifies the execution layer that fetches metadata or artifacts.
type Provider string

const (
	ProviderUnspecified Provider = ""
	ProviderUnknown     Provider = "unknown"

	ProviderModrinth   Provider = "modrinth"
	ProviderCurseForge Provider = "curseforge"
	ProviderHangar     Provider = "hangar"
	ProviderSpiget     Provider = "spiget"
	ProviderMCDR       Provider = "mcdr"

	ProviderGitHub   Provider = "github"
	ProviderMojang   Provider = "mojang"
	ProviderFabric   Provider = "fabric"
	ProviderQuilt    Provider = "quilt"
	ProviderForge    Provider = "forge"
	ProviderNeoForge Provider = "neoforge"
	ProviderPaperMC  Provider = "papermc"
	ProviderPurpur   Provider = "purpur"
	ProviderMaven    Provider = "maven"
	ProviderPyPI     Provider = "pypi"
)

type providerDefinition struct {
	title             string
	displayKey        string
	isPackageRegistry bool
}

var providerDefinitions = map[Provider]providerDefinition{
	ProviderUnspecified: {title: "Any", displayKey: "any"},
	ProviderUnknown:     {title: "Unknown"},
	ProviderModrinth:    {title: "Modrinth", isPackageRegistry: true},
	ProviderCurseForge:  {title: "CurseForge", isPackageRegistry: true},
	ProviderHangar:      {title: "Hangar", isPackageRegistry: true},
	ProviderSpiget:      {title: "Spiget", isPackageRegistry: true},
	ProviderMCDR:        {title: "MCDR", isPackageRegistry: true},
	ProviderGitHub:      {title: "GitHub"},
	ProviderMojang:      {title: "Mojang"},
	ProviderFabric:      {title: "Fabric"},
	ProviderQuilt:       {title: "Quilt"},
	ProviderForge:       {title: "Forge"},
	ProviderNeoForge:    {title: "NeoForge"},
	ProviderPaperMC:     {title: "PaperMC"},
	ProviderPurpur:      {title: "Purpur"},
	ProviderMaven:       {title: "Maven"},
	ProviderPyPI:        {title: "PyPI"},
}

func (p Provider) String() string {
	if key := providerDefinitions[p].displayKey; key != "" {
		return key
	}
	return string(p)
}

func (p Provider) Title() string {
	if definition, ok := providerDefinitions[p]; ok {
		return definition.title
	}
	return providerDefinitions[ProviderUnknown].title
}

func (p Provider) IsPackageRegistry() bool {
	return providerDefinitions[p].isPackageRegistry
}

func PackageRegistries() []Provider {
	providers := make([]Provider, 0, len(providerDefinitions))
	for provider, definition := range providerDefinitions {
		if definition.isPackageRegistry {
			providers = append(providers, provider)
		}
	}
	slices.Sort(providers)
	return providers
}

// ParseProvider maps the empty key to an unspecified provider so routing can choose.
func ParseProvider(s string) (Provider, bool) {
	p := Provider(strings.ToLower(strings.TrimSpace(s)))
	if _, ok := providerDefinitions[p]; ok {
		return p, true
	}
	return ProviderUnknown, false
}
