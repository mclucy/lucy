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

// LookupInfo accepts an unqualified reference only when exactly one provider
// answers. A failed lookup cannot establish that the other hits are unique.
func (r *Router) LookupInfo(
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
	if len(providers) == 1 {
		provider := providers[0]
		info, err := provider.Info(ctx, ref)
		if ctxErr := ctx.Err(); ctxErr != nil {
			return upstream.Info{}, nil, ctxErr
		}
		if err != nil && !errors.Is(err, upstream.ErrProjectNotFound) {
			return upstream.Info{}, []upstream.ProviderError{{
				Provider: provider.Provider(),
				Err:      err,
			}}, err
		}
		return info, nil, err
	}
	type answer struct {
		info upstream.Info
		err  error
	}
	answers := make([]answer, len(providers))
	var wg sync.WaitGroup
	for i, provider := range providers {
		wg.Go(func() {
			answers[i].info, answers[i].err = provider.Info(ctx, ref)
		})
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return upstream.Info{}, nil, err
	}
	var match upstream.Info
	var failures []upstream.ProviderError
	var references []string
	for i, answer := range answers {
		switch {
		case errors.Is(answer.err, upstream.ErrProjectNotFound):
			continue
		case answer.err != nil:
			failures = append(failures, upstream.ProviderError{
				Provider: providers[i].Provider(),
				Err:      answer.err,
			})
		case match.ProjectID == "":
			match = answer.info
		default:
			if references == nil {
				references = append(references, match.Ref.String())
			}
			references = append(references, answer.info.Ref.String())
		}
	}
	switch {
	case len(references) != 0:
		return upstream.Info{}, failures, &upstream.AmbiguousProjectError{
			Name:       ref.Name,
			References: references,
		}
	case len(failures) != 0:
		return upstream.Info{}, failures, joinProviderErrors(failures)
	case match.ProjectID == "":
		return upstream.Info{}, nil, fmt.Errorf("%w: %s", upstream.ErrProjectNotFound, ref)
	default:
		return match, nil, nil
	}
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
	joined := make([]error, len(providerErrors))
	for i, providerErr := range providerErrors {
		joined[i] = providerErr
	}
	return errors.Join(joined...)
}
