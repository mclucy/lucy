package routing

import (
	"context"
	"fmt"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/upstream"
)

// Candidates routes explicit project identities, never context aliases.
func (r *Router) Candidates(
	ctx context.Context,
	registry catalog.Provider,
	project, minecraft string,
	loader catalog.Ecosystem,
) ([]upstream.Candidate, error) {
	r.logger.Debug(
		"routing: catalogue candidates requested",
		"registry", registry,
		"project", project,
		"minecraft", minecraft,
		"loader", loader,
	)
	entry, ok := r.providers[registry]
	if !ok {
		r.logger.Debug(
			"routing: catalogue registry rejected",
			"registry", registry,
			"reason", "provider is not configured",
		)
		return nil, fmt.Errorf("%w: %s", ErrUnsupportedProvider, registry)
	}
	return entry.registry.Candidates(ctx, project, minecraft, loader)
}
