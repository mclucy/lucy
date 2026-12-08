// Package modrinth provides functions to interact with Modrinth API.
//
// Terminology: a Modrinth project maps to a Lucy project, and a Modrinth
// version maps to a Lucy package version. Lucy-side names are Modrinth slugs;
// private helpers say "slug" for the project and "version" for a release,
// beta, or alpha.
package modrinth

import (
	"context"
	"errors"

	"github.com/mclucy/lucy/cache"
	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/log"
	"github.com/mclucy/lucy/upstream"
)

// Provider is one configured Modrinth API client. Every request it performs
// shares the network cache and logger it was constructed with.
type Provider struct {
	network *cache.Client
	logger  *log.Logger
}

// New constructs a Modrinth provider over network and logger. Construction
// performs no network requests.
func New(network *cache.Client, logger *log.Logger) *Provider {
	return &Provider{network: network, logger: logger}
}

func (p *Provider) Provider() catalog.Provider {
	return catalog.ProviderModrinth
}

func (p *Provider) Search(
	ctx context.Context,
	q upstream.Query,
) (upstream.SearchResponse, error) {
	facets := []facetGroup{loaderFacets(q.FilterEcosystem)}
	if q.Audience == upstream.AudienceServer {
		facets = append(facets, facetServerSupported)
	}
	result := &searchResultResponse{}
	searchURL := searchUrl(
		q.Keyword,
		searchOptions{index: "relevance", facets: facets},
	)
	if err := p.requestJSON(ctx, searchURL, result, nil); err != nil {
		return upstream.SearchResponse{}, err
	}
	items := make([]upstream.SearchResult, len(result.Hits))
	for i, hit := range result.Hits {
		items[i] = upstream.SearchResult{
			ProjectName: hit.Slug,
			Provider:    p.Provider(),
			Title:       hit.Title,
			Description: hit.Description,
			Downloads:   int64(hit.Downloads),
			LastUpdated: hit.DateModified,
		}
	}
	return upstream.SearchResponse{Provider: p.Provider(), Items: items}, nil
}

func (p *Provider) Info(
	ctx context.Context,
	ref catalog.Ref,
) (catalog.Metadata, error) {
	project, err := p.getProjectByName(ctx, ref.Name)
	if err != nil {
		return catalog.Metadata{}, err
	}
	return project.ToProjectInformation(), nil
}

var ErrInvalidAPIResponse = errors.New("received non-200 code from modrinth api")
