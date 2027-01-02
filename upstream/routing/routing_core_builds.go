package routing

import (
	"cmp"
	"context"
	"errors"
	"fmt"

	"github.com/mclucy/lucy/server"
	"github.com/mclucy/lucy/upstream"
	"github.com/mclucy/lucy/version"
)

// ErrUnsupportedServerProduct indicates that the product has no creation catalog.
var ErrUnsupportedServerProduct = errors.New("unsupported server product for build discovery")

// ServerProductBuilds lists selectable core versions for an exact Minecraft
// release using only provider metadata. An empty list with RequiresSelector
// set means the provider publishes no eligible build for this release.
func (r *Router) ServerProductBuilds(
	ctx context.Context,
	product server.Product,
	minecraft version.Version,
) (upstream.ServerProductBuilds, error) {
	if err := ctx.Err(); err != nil {
		return upstream.ServerProductBuilds{}, err
	}
	parsed, err := version.ParseVersion(minecraft, version.DialectMinecraft)
	if err != nil {
		return upstream.ServerProductBuilds{}, fmt.Errorf("expected an exact Minecraft release: %w", err)
	}
	if _, ok := parsed.(*version.MinecraftVersion); !ok || !isMinecraftRelease(string(minecraft)) {
		return upstream.ServerProductBuilds{}, fmt.Errorf("expected an exact Minecraft release, got %q", minecraft)
	}
	if product == server.ProductMinecraft {
		return upstream.ServerProductBuilds{}, nil
	}
	result, _, err := r.productBuilds(ctx, product, minecraft)
	return result, err
}

// The provider's latest channel can differ from both the newest published
// file and the default. Forge and Purpur name that channel explicitly.
func (r *Router) productBuilds(
	ctx context.Context,
	product server.Product,
	minecraft version.Version,
) (upstream.ServerProductBuilds, version.Version, error) {
	list := r.routes[product].builds
	if list == nil {
		return upstream.ServerProductBuilds{}, "", fmt.Errorf("%w: %q", ErrUnsupportedServerProduct, product)
	}
	result, err := list(ctx, minecraft)
	if err != nil {
		return upstream.ServerProductBuilds{}, "", fmt.Errorf("list %s builds for Minecraft %s: %w", product, minecraft, err)
	}
	result.RequiresSelector = true
	for _, build := range result.Builds {
		if build.Stability == upstream.BuildStable {
			result.Recommended = build.Version
			break
		}
	}
	latest := result.Default
	if product != server.ProductForge && product != server.ProductPurpur && len(result.Builds) != 0 {
		latest = result.Builds[0].Version
	}
	result.Default = latest
	if product == server.ProductForge || product == server.ProductNeoForge {
		result.Default = cmp.Or(result.Recommended, latest)
	}
	return result, latest, nil
}

func (r *Router) selectProductBuild(
	ctx context.Context,
	req upstream.ServerProductRequest,
) (version.Version, error) {
	builds, latest, err := r.productBuilds(ctx, req.Product, req.Minecraft)
	if err != nil {
		return "", err
	}
	if len(builds.Builds) == 0 {
		return "", fmt.Errorf("no %s builds for Minecraft %s; choose another Minecraft release", req.Product, req.Minecraft)
	}
	selected := builds.Default
	switch req.ProductVersion {
	case version.Stable:
		// Purpur serves its latest successful build for every floating selector.
		if req.Product != server.ProductPurpur {
			selected = builds.Recommended
		}
	case version.Beta:
		selected = cmp.Or(latest, builds.Recommended)
	}
	if selected == "" {
		return "", fmt.Errorf("no %s build for %s on Minecraft %s; choose an exact build",
			req.ProductVersion, req.Product, req.Minecraft)
	}
	return selected, nil
}
