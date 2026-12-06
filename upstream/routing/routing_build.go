package routing

import (
	"context"
	"fmt"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/upstream"
)

// Builds lists the published versions of an explicitly identified project.
func (r *Router) Builds(
	ctx context.Context,
	ref catalog.Ref,
) ([]upstream.Build, error) {
	entry, ok := r.providers[ref.Provider]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrUnsupportedProvider, ref.Provider)
	}
	return entry.registry.Builds(ctx, ref.Name.String())
}
