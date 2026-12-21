package routing

import (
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
	list := r.routes[product].builds
	if list == nil {
		return upstream.ServerProductBuilds{}, fmt.Errorf("%w: %q", ErrUnsupportedServerProduct, product)
	}
	result, err := list(ctx, minecraft)
	if err != nil {
		return upstream.ServerProductBuilds{}, fmt.Errorf("list %s builds for Minecraft %s: %w", product, minecraft, err)
	}
	result.RequiresSelector = true
	return result, nil
}
