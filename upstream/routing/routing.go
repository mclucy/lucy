// Package routing composes configured provider instances with provider
// selection and execution policy.
//
// Responsibilities:
//   - Resolve ProviderUnspecified against an Ecosystem into ordered providers.
//   - Map an explicit Provider to its registry capability.
//   - Route search, project metadata, candidates, hash lookups, import packs,
//     and server products.
//   - Return typed selection errors for invalid or unsupported inputs.
//
// Non-responsibilities:
//   - Do not aggregate or merge upstream result payloads.
package routing

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/mclucy/lucy/cache"
	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/log"
	"github.com/mclucy/lucy/server"
	"github.com/mclucy/lucy/upstream"
	"github.com/mclucy/lucy/upstream/internal/providers/curseforge"
	"github.com/mclucy/lucy/upstream/internal/providers/hangar"
	"github.com/mclucy/lucy/upstream/internal/providers/loadermeta"
	"github.com/mclucy/lucy/upstream/internal/providers/mcdr"
	"github.com/mclucy/lucy/upstream/internal/providers/modrinth"
	"github.com/mclucy/lucy/upstream/internal/providers/spiget"
)

var (
	ErrUnsupportedProvider = errors.New("unsupported provider")
	ErrInvalidEcosystem    = errors.New("cannot find providers for ecosystem")
)

// packImporter turns a registry project into a downloadable server pack.
type packImporter interface {
	ResolveImportPack(
		ctx context.Context,
		project, version string,
	) (upstream.ImportPack, error)
}

// Router binds configured provider instances to their capabilities and applies
// provider selection policy. One Router belongs to one invocation: providers
// own the network cache, logger, and API keys they were constructed with.
type Router struct {
	logger  *log.Logger
	network *cache.Client

	providers map[catalog.Provider]upstream.Registry
	loaders   map[server.Product]*loadermeta.Provider
	routes    map[server.Product]serverProductRoute
}

// New constructs a router over provider instances. network carries HTTP and
// cache configuration for metadata and artifact requests; logger may be nil.
// curseforgeAPIKey is the effective key: an empty key leaves CurseForge
// unregistered. Construction performs no network requests.
func New(
	network *cache.Client,
	logger *log.Logger,
	curseforgeAPIKey string,
) *Router {
	modrinthProvider := modrinth.New(network, logger)
	router := &Router{
		logger:  logger,
		network: network,
		providers: map[catalog.Provider]upstream.Registry{
			catalog.ProviderModrinth: modrinthProvider,
			catalog.ProviderHangar:   hangar.New(network, logger),
			catalog.ProviderSpiget:   spiget.New(network, logger),
			catalog.ProviderMCDR:     mcdr.New(network, logger),
		},
		loaders: make(
			map[server.Product]*loadermeta.Provider,
			len(loaderRuntimes),
		),
	}
	for product, definition := range loaderRuntimes {
		router.loaders[product] = loadermeta.New(network, definition.meta)
	}
	router.routes = router.serverProductRoutes()
	if key := strings.TrimSpace(curseforgeAPIKey); key != "" {
		router.providers[catalog.ProviderCurseForge] = curseforge.New(
			network,
			logger,
			key,
		)
	}
	return router
}

func (r *Router) curseforgeAvailable() bool {
	_, ok := r.providers[catalog.ProviderCurseForge]
	return ok
}

// HashLookups returns the configured content identification capabilities in
// policy order.
func (r *Router) HashLookups() []upstream.HashLookup {
	lookups := make([]upstream.HashLookup, 0, len(r.providers))
	for _, key := range providersInPriorityOrder {
		if entry, ok := r.providers[key].(upstream.HashLookup); ok {
			lookups = append(lookups, entry)
		}
	}
	return lookups
}

// ResolveSearchProviders resolves search providers for the platform. With an
// explicit registry, the platform filter validates registry capability.
func (r *Router) ResolveSearchProviders(
	platform catalog.Ecosystem,
	registry catalog.Provider,
) ([]upstream.Registry, error) {
	if registry != catalog.ProviderUnspecified &&
		platform.IsSearchable() &&
		!EcosystemSupportedBy(registry, platform) {
		return nil, fmt.Errorf(
			"registry %s does not support platform %s",
			registry,
			platform,
		)
	}
	return r.resolveProviders(platform, registry, true)
}

// ResolveInfoProviders resolves info providers for the platform and
// user-specified provider.
func (r *Router) ResolveInfoProviders(
	platform catalog.Ecosystem,
	provider catalog.Provider,
) ([]upstream.Registry, error) {
	return r.resolveProviders(platform, provider, false)
}

// resolveProviders maps an optional explicit provider, or an ecosystem, to
// ordered registry entries. search selects the search-specific debug context.
func (r *Router) resolveProviders(
	platform catalog.Ecosystem,
	provider catalog.Provider,
	search bool,
) ([]upstream.Registry, error) {
	if provider != catalog.ProviderUnspecified {
		entry, ok := r.providers[provider]
		if !ok {
			return nil, fmt.Errorf("%w: %s", ErrUnsupportedProvider, provider)
		}
		return []upstream.Registry{entry}, nil
	}
	keys := providersForEcosystem(platform, r.curseforgeAvailable())
	if len(keys) == 0 {
		return nil, fmt.Errorf("%w: %s", ErrInvalidEcosystem, platform)
	}
	registries := make([]upstream.Registry, 0, len(keys))
	for _, key := range keys {
		if entry, ok := r.providers[key]; ok {
			registries = append(registries, entry)
		}
	}
	r.logger.Debug(
		"routing: providers selected from ecosystem candidates",
		"platform", platform,
		"search", search,
		"providers", keys,
	)
	return registries, nil
}

// ResolveImportPack resolves a registry project and optional version selector
// to a server pack downloadable from provider. An empty version selects the
// provider's newest suitable release.
func (r *Router) ResolveImportPack(
	ctx context.Context,
	provider catalog.Provider,
	project, version string,
) (upstream.ImportPack, error) {
	entry, ok := r.providers[provider]
	if provider == catalog.ProviderCurseForge && !ok {
		return upstream.ImportPack{}, curseforge.ErrNoApiKey
	}
	packs, ok := entry.(packImporter)
	if !ok {
		return upstream.ImportPack{}, fmt.Errorf(
			"%w: %s",
			ErrUnsupportedProvider,
			provider,
		)
	}
	return packs.ResolveImportPack(ctx, project, version)
}
