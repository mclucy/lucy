// Package modrinth provides functions to interact with Modrinth API.
//
// A project lookup accepts a slug or an opaque project ID. Only Modrinth
// can resolve one to the other.
package modrinth

import (
	"cmp"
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
	items := make([]upstream.SearchResult, 0, len(result.Hits))
	for _, hit := range result.Hits {
		if hit == nil || hit.ProjectID == "" {
			continue
		}
		item := upstream.NewSearchResult(modrinthProject(hit.ProjectID, hit.Slug))
		item.Title = hit.Title
		item.Description = hit.Description
		item.Downloads = int64(hit.Downloads)
		item.LastUpdated = hit.DateModified
		items = append(items, item)
	}
	return upstream.SearchResponse{Provider: p.Provider(), Items: items}, nil
}

func (p *Provider) Info(
	ctx context.Context,
	ref catalog.Ref,
) (upstream.Info, error) {
	project, err := p.getProject(ctx, ref.Name.String())
	if err != nil {
		return upstream.Info{}, err
	}
	return upstream.Info{
		Project:  modrinthProject(project.ID, project.Slug),
		Metadata: project.ToProjectInformation(),
	}, nil
}

func modrinthProject(id, slug string) catalog.Project {
	return catalog.NewProject(catalog.ProviderModrinth, id, cmp.Or(slug, id))
}

var ErrInvalidAPIResponse = errors.New("received non-200 code from modrinth api")
