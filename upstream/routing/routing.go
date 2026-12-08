// Package routing composes configured provider instances with provider
// selection and execution policy.
//
// Responsibilities:
//   - Resolve ProviderUnspecified against an Ecosystem into ordered provider
//     candidates.
//   - Map an explicit Provider to its registry capability.
//   - Route search, project metadata, package catalogues, hash lookups, import
//     packs, and server products.
//   - Return typed selection errors for invalid/unsupported inputs.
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

// provider bundles the capabilities one configured provider publishes.
type provider struct {
	registry upstream.Registry
	// hashes identifies artifact content; nil when the provider has none.
	hashes upstream.HashLookup
	// packs publishes server packs; nil when the provider publishes none.
	packs packImporter
}

// Router binds configured provider instances to their capabilities and applies
// provider selection policy. One Router belongs to one invocation: providers
// own the network cache, logger, and API keys they were constructed with.
type Router struct {
	logger  *log.Logger
	network *cache.Client

	providers map[catalog.Provider]provider
	loaders   map[server.Product]*loadermeta.Provider
	routes    map[server.Product]serverProductRoute
}

// New constructs a router over provider instances. network carries HTTP and
// cache configuration for metadata and artifact requests; logger may be nil.
// curseforgeAPIKey is the effective key: an empty key leaves CurseForge
// unregistered. Construction performs no network requests and decodes no key.
func New(
	network *cache.Client,
	logger *log.Logger,
	curseforgeAPIKey string,
) *Router {
	modrinthProvider := modrinth.New(network, logger)
	hangarProvider := hangar.New(network, logger)
	spigetProvider := spiget.New(network, logger)
	mcdrProvider := mcdr.New(network, logger)

	router := &Router{
		logger:  logger,
		network: network,
		providers: map[catalog.Provider]provider{
			catalog.ProviderModrinth: {
				registry: modrinthProvider,
				hashes:   modrinthProvider,
				packs:    modrinthProvider,
			},
			catalog.ProviderHangar: {registry: hangarProvider},
			catalog.ProviderSpiget: {registry: spigetProvider},
			catalog.ProviderMCDR:   {registry: mcdrProvider},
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
		curseforgeProvider := curseforge.New(network, logger, key)
		router.providers[catalog.ProviderCurseForge] = provider{
			registry: curseforgeProvider,
			hashes:   curseforgeProvider,
			packs:    curseforgeProvider,
		}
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
		if entry := r.providers[key]; entry.hashes != nil {
			lookups = append(lookups, entry.hashes)
		}
	}
	return lookups
}

// ResolveSearchProviders resolves search providers for the platform. With a
// platform filter active, explicit registry selection is validated against
// registry capability data.
func (r *Router) ResolveSearchProviders(
	platform catalog.Ecosystem,
	registry catalog.Provider,
) ([]upstream.Registry, error) {
	if registry != catalog.ProviderUnspecified {
		if err := validateSearchRegistryEcosystem(registry, platform); err != nil {
			r.logger.Debug(
				"routing: search registry rejected for platform",
				"registry", registry,
				"platform", platform,
				"reason", "registry does not support platform",
			)
			return nil, err
		}
		entry, ok := r.providers[registry]
		if !ok {
			r.logger.Debug(
				"routing: explicit search registry rejected",
				"registry", registry,
				"reason", "provider is not configured",
			)
			return nil, fmt.Errorf("%w: %s", ErrUnsupportedProvider, registry)
		}
		return []upstream.Registry{entry.registry}, nil
	}

	keys := providersForEcosystem(platform, r.curseforgeAvailable())
	if len(keys) == 0 {
		r.logger.Debug(
			"routing: search providers unavailable for platform",
			"platform", platform,
			"reason", "no provider supports platform search",
		)
		return nil, fmt.Errorf("%w: %s", ErrInvalidEcosystem, platform)
	}
	r.logger.Debug(
		"routing: search providers selected for platform",
		"platform", platform,
		"providers", keys,
	)
	return r.registries(keys), nil
}

// ResolveInfoProviders resolves info providers for the platform and
// user-specified provider.
func (r *Router) ResolveInfoProviders(
	platform catalog.Ecosystem,
	provider catalog.Provider,
) ([]upstream.Registry, error) {
	if provider != catalog.ProviderUnspecified {
		entry, ok := r.providers[provider]
		if !ok {
			r.logger.Debug(
				"routing: explicit info provider rejected",
				"provider", provider,
				"reason", "provider is not configured",
			)
			return nil, fmt.Errorf("%w: %s", ErrUnsupportedProvider, provider)
		}
		return []upstream.Registry{entry.registry}, nil
	}

	keys := providersForEcosystem(platform, r.curseforgeAvailable())
	if len(keys) == 0 {
		r.logger.Debug(
			"routing: info providers unavailable for ecosystem",
			"platform", platform,
			"reason", "unsupported ecosystem",
		)
		return nil, fmt.Errorf("%w: %s", ErrInvalidEcosystem, platform)
	}
	r.logger.Debug(
		"routing: info providers selected from ecosystem candidates",
		"platform", platform,
		"providers", keys,
	)
	return r.registries(keys), nil
}

func (r *Router) registries(keys []catalog.Provider) []upstream.Registry {
	registries := make([]upstream.Registry, 0, len(keys))
	for _, key := range keys {
		if entry, ok := r.providers[key]; ok {
			registries = append(registries, entry.registry)
		}
	}
	return registries
}

func validateSearchRegistryEcosystem(
	registry catalog.Provider,
	platform catalog.Ecosystem,
) error {
	if !platform.IsSearchable() {
		return nil
	}

	if EcosystemSupportedBy(registry, platform) {
		return nil
	}

	return fmt.Errorf(
		"registry %s does not support platform %s",
		registry,
		platform,
	)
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
	if !ok || entry.packs == nil {
		if provider == catalog.ProviderCurseForge {
			return upstream.ImportPack{}, curseforge.ErrNoApiKey
		}
		r.logger.Debug(
			"routing: import pack rejected",
			"provider", provider,
			"reason", "provider is not configured or publishes no server pack",
		)
		return upstream.ImportPack{}, fmt.Errorf(
			"%w: %s",
			ErrUnsupportedProvider,
			provider,
		)
	}
	return entry.packs.ResolveImportPack(ctx, project, version)
}
