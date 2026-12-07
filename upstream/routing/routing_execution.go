package routing

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/upstream"
)

var ErrNoProviderSucceeded = errors.New("no provider succeeded")

// SearchMany executes search on all providers in parallel. Each provider
// contributes one SearchResponse, kept separate from the others' results.
func (r *Router) SearchMany(
	ctx context.Context,
	providers []upstream.Registry,
	query upstream.Query,
) ([]upstream.SearchResponse, []upstream.ProviderError) {
	if len(providers) == 0 {
		return nil, nil
	}
	results := make([]upstream.SearchResponse, len(providers))
	failures := make([]upstream.ProviderError, len(providers))
	failed := make([]bool, len(providers))
	var wg sync.WaitGroup
	for i, provider := range providers {
		wg.Go(func() {
			res, err := provider.Search(ctx, query)
			if err == nil && len(res.Items) == 0 {
				err = fmt.Errorf(
					"no projects found for \"%s\"",
					query.Keyword,
				)
			}
			if err != nil {
				failures[i] = upstream.ProviderError{
					Provider: provider.Provider(),
					Err:      err,
				}
				failed[i] = true
				return
			}
			if res.Provider == catalog.ProviderUnknown {
				res.Provider = provider.Provider()
			}
			results[i] = res
		})
	}
	wg.Wait()
	successful := make([]upstream.SearchResponse, 0, len(providers))
	providerErrors := make([]upstream.ProviderError, 0)
	for i := range providers {
		if failed[i] {
			providerErrors = append(providerErrors, failures[i])
			continue
		}
		successful = append(successful, results[i])
	}
	return successful, providerErrors
}

// GetInfoFirstSuccess executes info on all providers in parallel and returns
// the first successful result. Ref.Provider records the provider that answered.
func (r *Router) GetInfoFirstSuccess(
	ctx context.Context,
	providers []upstream.Registry,
	ref catalog.Ref,
) (upstream.Info, []upstream.ProviderError, error) {
	if len(providers) == 0 {
		return upstream.Info{}, nil, ErrNoProviderSucceeded
	}
	if err := ctx.Err(); err != nil {
		return upstream.Info{}, nil, err
	}
	infos := make(chan upstream.Info, len(providers))
	failures := make(chan upstream.ProviderError, len(providers))
	for _, provider := range providers {
		go func(provider upstream.Registry) {
			metadata, err := provider.Info(ctx, ref)
			if err != nil {
				failures <- upstream.ProviderError{
					Provider: provider.Provider(),
					Err:      fmt.Errorf("information failed: %w", err),
				}
				return
			}
			infos <- upstream.Info{
				Ref:      catalog.Ref{Name: ref.Name, Provider: provider.Provider()},
				Metadata: metadata,
			}
		}(provider)
	}
	providerErrors := make([]upstream.ProviderError, 0, len(providers))
	for pending := len(providers); pending > 0; pending-- {
		select {
		case info := <-infos:
			return info, providerErrors, nil
		case providerErr := <-failures:
			providerErrors = append(providerErrors, providerErr)
		case <-ctx.Done():
			return upstream.Info{}, providerErrors, ctx.Err()
		}
	}
	return upstream.Info{}, providerErrors, joinProviderErrors(providerErrors)
}

// ResolveArtifactByHash resolves one artifact's canonical upstream release.
func (r *Router) ResolveArtifactByHash(
	ctx context.Context,
	artifact upstream.ArtifactFingerprint,
) upstream.Lookup {
	return r.ResolveArtifactsByHash(
		ctx,
		[]upstream.ArtifactFingerprint{artifact},
	)[0]
}

// ResolveArtifactsByHash resolves canonical upstream releases for artifacts in
// input order. Only a release that names its project counts as a match. A
// resolved artifact carries no provider errors; a failed artifact lists the
// attempts that did not finish.
func (r *Router) ResolveArtifactsByHash(
	ctx context.Context,
	artifacts []upstream.ArtifactFingerprint,
) []upstream.Lookup {
	return upstream.LookupArtifacts(ctx, artifacts, r.HashLookups(), nil)
}

func joinProviderErrors(providerErrors []upstream.ProviderError) error {
	if len(providerErrors) == 0 {
		return ErrNoProviderSucceeded
	}
	joined := make([]error, len(providerErrors))
	for i, providerErr := range providerErrors {
		joined[i] = providerErr
	}
	return errors.Join(joined...)
}
