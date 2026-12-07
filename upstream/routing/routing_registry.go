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
	return entry.Builds(ctx, ref.Name.String())
}

// Candidates routes explicit project identities, never context aliases.
func (r *Router) Candidates(
	ctx context.Context,
	registry catalog.Provider,
	project, minecraft string,
	loader catalog.Ecosystem,
) ([]upstream.Candidate, error) {
	entry, ok := r.providers[registry]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrUnsupportedProvider, registry)
	}
	return entry.Candidates(ctx, project, minecraft, loader)
}
