package resolve

import (
	"strconv"
	"strings"

	"github.com/mclucy/lucy/catalog"
	serverpkg "github.com/mclucy/lucy/server"
	versionpkg "github.com/mclucy/lucy/version"
)

// loaderRuntime names the module a server loader provides.
type loaderRuntime struct {
	id        string
	ecosystem catalog.Ecosystem
	fml       bool
}

// loaderRuntimes is the one table of loader-provided runtime modules.
var loaderRuntimes = map[serverpkg.Product]loaderRuntime{
	serverpkg.ProductFabric: {
		id:        "fabricloader",
		ecosystem: catalog.EcosystemFabric,
	},
	serverpkg.ProductQuilt: {
		id:        "quilt_loader",
		ecosystem: catalog.EcosystemQuilt,
	},
	serverpkg.ProductForge: {
		id:        "forge",
		ecosystem: catalog.EcosystemForge,
		fml:       true,
	},
	serverpkg.ProductNeoForge: {
		id:        "neoforge",
		ecosystem: catalog.EcosystemNeoForge,
		fml:       true,
	},
}

// runtimeModuleAliases names runtime module identities that no loader table
// entry answers directly.
var runtimeModuleAliases = []string{
	"minecraft",
	"java",
	"fml",
	"fabric",
	"fabric-loader",
	"quilt",
	"quilt-loader",
	"bukkit",
	"paper",
	"spigot",
	"bungeecord",
	"velocity",
	"sponge",
	"mcdreforged",
}

var runtimeModuleIdentities = func() map[string]struct{} {
	identities := make(map[string]struct{}, len(runtimeModuleAliases)+len(loaderRuntimes))
	for _, id := range runtimeModuleAliases {
		identities[id] = struct{}{}
	}
	for _, runtime := range loaderRuntimes {
		identities[strings.ToLower(runtime.id)] = struct{}{}
	}
	return identities
}()

// IsRuntimeModule reports whether a module identity belongs to the server
// runtime rather than an installed package.
func IsRuntimeModule(id string) bool {
	_, ok := runtimeModuleIdentities[strings.ToLower(id)]
	return ok
}

// runtimeModules reports the modules the runtime itself provides. They answer
// requirements before any package does, the same way a loader resolves its own
// modules before the package graph.
func runtimeModules(target Target) map[string]catalog.DescriptorModule {
	modules := map[string]catalog.DescriptorModule{}
	add := func(module catalog.DescriptorModule) {
		id := normalizeModuleID(module.Ecosystem, module.ID)
		if id != "" {
			if _, ok := modules[id]; !ok {
				modules[id] = module
			}
		}
		if module.Group != "" && id != "" {
			groupID := module.Group + ":" + id
			if _, ok := modules[groupID]; !ok {
				alias := module
				alias.ID = groupID
				alias.Provides = nil
				alias.ProvidedVersions = nil
				modules[groupID] = alias
			}
		}
		for _, name := range module.Provides {
			key := normalizeModuleID(module.Ecosystem, name)
			if key == "" {
				continue
			}
			if _, ok := modules[key]; ok {
				continue
			}
			alias := module
			alias.ID = name
			alias.Version = module.ProvidedVersion(name)
			alias.Group = ""
			alias.Provides = nil
			alias.ProvidedVersions = nil
			alias.Dependencies = nil
			modules[key] = alias
		}
	}
	add(catalog.DescriptorModule{
		ID:        "minecraft",
		Version:   target.Minecraft,
		Ecosystem: catalog.EcosystemMinecraft,
	})
	if runtime, ok := loaderRuntimes[target.Product]; ok {
		add(catalog.DescriptorModule{
			ID:        runtime.id,
			Version:   target.CoreVersion,
			Ecosystem: runtime.ecosystem,
		})
	}
	if target.MCDRVersion != "" {
		add(catalog.DescriptorModule{
			ID:        "mcdreforged",
			Version:   versionpkg.Version(target.MCDRVersion),
			Ecosystem: catalog.EcosystemMCDR,
		})
	}
	if target.JavaMajor != 0 {
		add(catalog.DescriptorModule{
			ID:      "java",
			Version: versionpkg.Version(strconv.Itoa(target.JavaMajor)),
		})
	}
	for _, module := range target.CoreModules {
		add(module)
	}
	return modules
}
