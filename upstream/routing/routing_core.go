package routing

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"strings"

	"github.com/mclucy/lucy/artifact"
	"github.com/mclucy/lucy/cache"
	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/server"
	"github.com/mclucy/lucy/upstream"
	"github.com/mclucy/lucy/version"
)

// serverProductRoute is the per-product resolution behavior the router binds.
// The table replaces per-product branching in the resolution paths.
type serverProductRoute struct {
	// latestMinecraft reports the newest Minecraft version the product builds.
	latestMinecraft func(context.Context) (version.Version, error)
	// resolve selects the core artifact, bootstrap, and product version.
	resolve func(
		context.Context,
		upstream.ServerProductRequest,
		*upstream.ServerProductResolution,
	) error
	// install runs once the core is acquired, when selection needs its bytes.
	install func(
		context.Context,
		upstream.ServerProductRequest,
		*upstream.ServerProductResolution,
		string,
	) error
	// identify matches a core digest against the published builds.
	identify func(
		context.Context,
		version.Version,
		string,
	) (version.Version, bool, error)
}

// serverProductRoutes binds every supported server product to its resolution
// behavior.
func (r *Router) serverProductRoutes() map[server.Product]serverProductRoute {
	routes := map[server.Product]serverProductRoute{
		server.ProductMinecraft: {
			latestMinecraft: func(ctx context.Context) (version.Version, error) {
				return r.LatestMojangMinecraft(ctx, false)
			},
		},
		server.ProductForge: {
			latestMinecraft: r.latestForgeMinecraft,
			resolve:         r.resolveForge,
			install:         r.resolveInstaller,
		},
		server.ProductNeoForge: {
			latestMinecraft: r.latestNeoForgeMinecraft,
			resolve:         r.resolveNeoForge,
			install:         r.resolveInstaller,
		},
		server.ProductPaper: {
			latestMinecraft: r.latestPaperMinecraft,
			resolve:         r.resolvePaper,
			identify:        r.identifyPaperBuild,
		},
		server.ProductFolia: {
			identify: r.identifyFoliaBuild,
		},
		server.ProductPurpur: {
			latestMinecraft: r.latestPurpurMinecraft,
			resolve:         r.resolvePurpur,
			identify:        r.identifyPurpurBuild,
		},
	}
	for product, metaProvider := range r.loaders {
		definition := loaderRuntimes[product]
		routes[product] = serverProductRoute{
			latestMinecraft: metaProvider.LatestGameVersion,
			resolve: func(
				ctx context.Context,
				req upstream.ServerProductRequest,
				out *upstream.ServerProductResolution,
			) error {
				return r.resolveLoaderProduct(ctx, req, out, definition)
			},
		}
	}
	return routes
}

// LatestMinecraftVersion reports the newest Minecraft version a server product
// serves. It answers a floating Minecraft request: each product names the
// version it builds for, which can lag Mojang's release channel.
func (r *Router) LatestMinecraftVersion(
	ctx context.Context,
	product server.Product,
) (version.Version, error) {
	route, ok := r.routes[product]
	if !ok || route.latestMinecraft == nil {
		return "", fmt.Errorf(
			"server product %q publishes no Minecraft versions",
			product,
		)
	}
	return route.latestMinecraft(ctx)
}

// IdentifyBuild matches an installed core digest against the published builds
// of its server product.
func (r *Router) IdentifyBuild(
	ctx context.Context,
	product server.Product,
	minecraft version.Version,
	digest string,
) (version.Version, bool, error) {
	route, ok := r.routes[product]
	if !ok || route.identify == nil {
		return "", false, fmt.Errorf(
			"server product %q has no build identification",
			product,
		)
	}
	return route.identify(ctx, minecraft, digest)
}

// CoreModules reports the descriptor modules the server core artifact ships.
// A lock may predate module recording, so the artifact is read when the lock
// carries none. Fabric and Quilt loaders ship their own mod descriptors.
func CoreModules(
	ctx context.Context,
	product server.Product,
	core catalog.Artifact,
	acquire artifact.Materializer,
) ([]catalog.DescriptorModule, error) {
	definition, ok := loaderRuntimeFor(product)
	if !ok {
		return nil, nil
	}
	if len(core.Modules) > 0 {
		return core.Modules, nil
	}
	materialized, err := acquire(ctx, &core)
	if err != nil {
		return nil, err
	}
	return artifact.ReadModules(ctx, materialized.Path, definition.ecosystem)
}

// Metadata fetches JSON metadata through the router's configured network.
func (r *Router) Metadata(
	ctx context.Context,
	endpoint string,
	target any,
) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	r.logger.Debug("routing: metadata request", "endpoint", endpoint)
	data, err := r.network.CachedGetBytes(
		ctx,
		endpoint,
		cache.BytesRequestOptions{Kind: cache.KindMetadata},
	)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, target)
}

// trustMavenChecksum adopts the digest the artifact's Maven repository
// publishes beside it. Acquisition records whatever digest it computes when
// nothing is supplied to compare against, so a core artifact without a trusted
// checksum would pin unverified bytes in the lock. The repository sidecar is
// that source, and an unavailable one fails the resolution rather than
// lowering the guarantee.
func (r *Router) trustMavenChecksum(
	ctx context.Context,
	a *catalog.Artifact,
) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	data, err := r.network.CachedGetBytes(
		ctx,
		a.URL+".sha256",
		cache.BytesRequestOptions{Kind: cache.KindMetadata},
	)
	if err != nil {
		return fmt.Errorf("no trusted checksum for %s: %w", a.Filename, err)
	}
	sum := strings.TrimSpace(string(data))
	if len(sum) != 64 {
		return fmt.Errorf("malformed checksum for %s", a.Filename)
	}
	if a.Hashes == nil {
		a.Hashes = map[string]string{}
	}
	a.Hashes["sha256"] = sum
	r.logger.Debug(
		"routing: trusted checksum adopted",
		"artifact", a.Filename,
		"sha256", sum,
	)
	return nil
}

// ResolveServerProduct resolves the server product artifact, its bootstrap
// method, its input artifacts, and the Java advisory for the requested
// Minecraft version. The advisory comes from Mojang's per-version metadata. It
// always acquires the selected core because the lock records the bytes it pins.
func (r *Router) ResolveServerProduct(
	ctx context.Context,
	req upstream.ServerProductRequest,
	acquire artifact.Materializer,
) (upstream.ServerProductResolution, error) {
	out := upstream.ServerProductResolution{
		Minecraft:      req.Minecraft,
		Product:        req.Product,
		ProductVersion: req.ProductVersion,
	}
	advisory, err := r.javaAdvisory(ctx, req.Minecraft)
	if err != nil {
		return out, err
	}
	out.JavaAdvisory = advisory
	minecraft, err := r.minecraftArtifact(ctx, req.Minecraft)
	if err != nil {
		return out, err
	}
	if req.Product == server.ProductMinecraft {
		r.logger.Debug(
			"routing: server product route selected",
			"product", req.Product,
			"provider", catalog.ProviderMojang,
		)
		out.Artifact = minecraft
		out.Bootstrap = server.BootstrapMethodVanilla
		out.ProductVersion = req.Minecraft
		materialized, err := acquire(ctx, &out.Artifact)
		if err != nil {
			return out, err
		}
		out.Artifact.Hashes = materialized.Hashes
		return out, nil
	}
	out.Inputs = []catalog.Artifact{minecraft}

	route, routed := r.routes[req.Product]
	routed = routed && route.resolve != nil
	switch {
	case req.Repository != "":
		r.logger.Debug(
			"routing: server product route selected",
			"product", req.Product,
			"provider", catalog.ProviderGitHub,
			"repository", req.Repository,
		)
		err = r.resolveGithubProduct(ctx, req, &out, acquire)
	case !routed:
		r.logger.Debug(
			"routing: server product route rejected",
			"product", req.Product,
			"reason", "unsupported server product",
		)
		return out, fmt.Errorf("unsupported server product %q", req.Product)
	default:
		err = route.resolve(ctx, req, &out)
	}
	if err != nil {
		return out, err
	}
	materialized, err := acquire(ctx, &out.Artifact)
	if err != nil {
		return out, err
	}
	out.Artifact.Hashes = materialized.Hashes
	if req.Repository == "" && route.install != nil {
		if err := route.install(ctx, req, &out, materialized.Path); err != nil {
			return out, err
		}
	}
	if definition, ok := loaderRuntimeFor(out.Product); ok {
		modules, e := artifact.ReadModules(
			ctx,
			materialized.Path,
			definition.ecosystem,
		)
		if e != nil {
			return out, e
		}
		out.Artifact.Modules = modules
	}
	if out.Bootstrap == server.BootstrapMethodPaperclip {
		if err := paperclipInput(&out, materialized.Path); err != nil {
			return out, err
		}
	}
	if err := acquireInputs(ctx, out.Inputs, acquire); err != nil {
		return out, err
	}
	return out, nil
}

func (r *Router) resolveForge(
	ctx context.Context,
	req upstream.ServerProductRequest,
	out *upstream.ServerProductResolution,
) error {
	remote, err := r.forgePackage(
		ctx,
		req.Minecraft,
		catalog.VersionedRef{
			Name:      "forge",
			Ecosystem: catalog.EcosystemForge,
			Version:   req.ProductVersion,
		},
	)
	if err != nil {
		return err
	}
	out.Artifact = catalog.Artifact{
		Provider:  catalog.ProviderForge,
		ProjectID: req.Product.String(),
		Version:   req.ProductVersion,
		Filename:  remote.Filename,
		URL:       remote.FileURL,
		Hashes:    map[string]string{},
	}
	r.logger.Debug(
		"routing: server product route selected",
		"product", req.Product,
		"provider", catalog.ProviderForge,
	)
	return nil
}

func (r *Router) resolveNeoForge(
	ctx context.Context,
	req upstream.ServerProductRequest,
	out *upstream.ServerProductResolution,
) error {
	remote, err := r.neoForgePackage(
		ctx,
		req.Minecraft,
		catalog.VersionedRef{
			Name:      "neoforge",
			Ecosystem: catalog.EcosystemNeoForge,
			Version:   req.ProductVersion,
		},
	)
	if err != nil {
		return err
	}
	out.Artifact = catalog.Artifact{
		Provider:  catalog.ProviderNeoForge,
		ProjectID: req.Product.String(),
		Version:   req.ProductVersion,
		Filename:  remote.Filename,
		URL:       remote.FileURL,
		Hashes:    map[string]string{},
	}
	r.logger.Debug(
		"routing: server product route selected",
		"product", req.Product,
		"provider", catalog.ProviderNeoForge,
	)
	return nil
}

func floating(v version.Version) bool {
	switch v {
	case "", version.Any, version.Beta, version.Stable, "latest":
		return true
	default:
		return false
	}
}
