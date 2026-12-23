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

// ResolveProjectProvider qualifies a new requirement before build selection.
// Lack of compatible builds cannot move the request to another project.
func (r *Router) ResolveProjectProvider(
	ctx context.Context,
	ecosystem catalog.Ecosystem,
	name catalog.Name,
) (catalog.Provider, error) {
	providers, err := r.ResolveInfoProviders(ecosystem, catalog.ProviderUnspecified)
	if err != nil {
		return catalog.ProviderUnspecified, err
	}
	info, _, err := r.LookupInfo(ctx, providers, catalog.Ref{Name: name})
	if err != nil {
		return catalog.ProviderUnspecified, fmt.Errorf("resolve project %q: %w", name, err)
	}
	return info.Ref.Provider, nil
}

// LookupInfo consumes answers in provider priority order. Only a clean miss
// allows a lower provider to win. Other matches are advisory and never awaited.
func (r *Router) LookupInfo(
	ctx context.Context,
	providers []upstream.Registry,
	ref catalog.Ref,
) (upstream.Info, []catalog.Ref, error) {
	if len(providers) == 0 {
		return upstream.Info{}, nil, ErrNoProviderSucceeded
	}
	if err := ctx.Err(); err != nil {
		return upstream.Info{}, nil, err
	}
	if len(providers) == 1 {
		provider := providers[0]
		info, err := provider.Info(ctx, ref)
		if ctxErr := ctx.Err(); ctxErr != nil {
			return upstream.Info{}, nil, ctxErr
		}
		if err != nil && !errors.Is(err, upstream.ErrProjectNotFound) {
			err = upstream.ProviderError{Provider: provider.Provider(), Err: err}
		}
		return info, nil, err
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	type answer struct {
		info upstream.Info
		err  error
	}
	answers := make([]chan answer, len(providers))
	for i, provider := range providers {
		done := make(chan answer, 1)
		answers[i] = done
		go func() {
			info, err := provider.Info(ctx, ref)
			done <- answer{info, err}
		}()
	}
	for i, done := range answers {
		var result answer
		select {
		case <-ctx.Done():
			return upstream.Info{}, nil, ctx.Err()
		case result = <-done:
		}
		if err := ctx.Err(); err != nil {
			return upstream.Info{}, nil, err
		}
		if errors.Is(result.err, upstream.ErrProjectNotFound) {
			continue
		}
		if result.err != nil {
			return upstream.Info{}, nil, upstream.ProviderError{
				Provider: providers[i].Provider(),
				Err:      result.err,
			}
		}
		var others []catalog.Ref
		for _, pending := range answers[i+1:] {
			select {
			case other := <-pending:
				if other.err == nil {
					others = append(others, other.info.Ref)
				}
			default:
			}
		}
		return result.info, others, nil
	}
	return upstream.Info{}, nil, fmt.Errorf("%w: %s", upstream.ErrProjectNotFound, ref)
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
