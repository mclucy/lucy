package mcdr

import (
	"context"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"sync"

	"github.com/junegunn/fzf/src/algo"
	"github.com/junegunn/fzf/src/util"
	"github.com/mclucy/lucy/upstream/internal/providers/providerapi"
)

const (
	pluginCatalogueRepoEndpoint = `https://api.github.com/repos/MCDReforged/PluginCatalogue/contents/`
	branchCatalogue             = "?ref=catalogue"

	mcdrCatalogueEndpoint = `https://api.mcdreforged.com/catalogue/`
)

// search lists plugin ids through the GitHub contents API. The official
// plugins.json carries the same ids in about 1.35 MB for one request, so this
// listing is kept while it stays far below the contents API's 1000-entry cap.
func (p *Provider) search(
	ctx context.Context,
	query string,
) (mcdrSearchResult, error) {
	msg, items, err := p.getDirectoryFromGitHub(
		ctx,
		pluginCatalogueRepoEndpoint+"plugins/"+branchCatalogue,
	)
	if err != nil {
		return nil, err
	}
	if msg != nil && msg.Message != "" {
		return nil, fmt.Errorf("%w: %s", ErrorGhApi, msg.Message)
	}
	pluginIds := make([]string, 0, len(items))
	for _, file := range items {
		pluginIds = append(pluginIds, file.Name)
	}
	return fuzzySearch(query, pluginIds), nil
}

var initFuzzyScoring sync.Once

// fuzzySearch ranks ids by how well they match query.
func fuzzySearch(query string, ids []string) []string {
	if query == "" {
		return nil
	}
	initFuzzyScoring.Do(func() { algo.Init("default") })
	pattern := []rune(strings.ToLower(query))
	slab := util.MakeSlab(16, 32)
	type ranked struct {
		index int
		score int
	}
	matches := make([]ranked, 0, len(ids))
	for i, id := range ids {
		chars := util.ToChars([]byte(id))
		result, _ := algo.FuzzyMatchV2(
			false, true, true, &chars, pattern, false, slab,
		)
		if result.Start >= 0 {
			matches = append(matches, ranked{i, result.Score})
		}
	}
	sort.SliceStable(matches, func(i, j int) bool {
		return matches[i].score > matches[j].score
	})
	result := make([]string, 0, len(matches))
	for _, match := range matches {
		result = append(result, ids[match.index])
	}
	return result
}

// getPlugin fetches one plugin's aggregate catalogue document. Sections the
// catalogue failed to refresh are null and stay absent from the metadata.
func (p *Provider) getPlugin(
	ctx context.Context,
	id string,
) (*pluginAll, error) {
	var all pluginAll
	if err := p.getPluginDocument(ctx, id, "all.json", &all); err != nil {
		return nil, err
	}
	if all.Meta == nil && all.Plugin == nil && all.Repository == nil {
		return nil, fmt.Errorf(
			"%w: %s has no catalogue data",
			ErrorCatalogueApi,
			id,
		)
	}
	return &all, nil
}

// getReleaseHistory fetches the plugin's narrow release document, which
// carries the release history without the readme and introduction.
func (p *Provider) getReleaseHistory(
	ctx context.Context,
	id string,
) (*pluginRelease, error) {
	var releaseHistory pluginRelease
	if err := p.getPluginDocument(
		ctx,
		id,
		"release.json",
		&releaseHistory,
	); err != nil {
		return nil, err
	}
	if releaseHistory.ID != "" && releaseHistory.ID != id {
		return nil, fmt.Errorf("%w: expected plugin %s, got %s", ErrorCatalogueApi, id, releaseHistory.ID)
	}
	return &releaseHistory, nil
}

// getAuthorLinks fetches the catalogue-wide author index. Author links are the
// one field the aggregate drops, and the index is shared by every plugin, so
// it is requested only when a plugin lists authors.
func (p *Provider) getAuthorLinks(
	ctx context.Context,
) (map[string]string, error) {
	var summary authorSummary
	if err := p.reader().GetJSON(
		ctx,
		mcdrCatalogueEndpoint+"authors.json",
		&summary,
		nil,
	); err != nil {
		return nil, err
	}
	links := make(map[string]string, len(summary.Authors))
	for name, record := range summary.Authors {
		if record.Link != "" {
			links[name] = record.Link
		}
	}
	return links, nil
}

func (p *Provider) getPluginDocument(
	ctx context.Context,
	id string,
	document string,
	out any,
) error {
	if !validPluginID(id) {
		return ErrPluginNotFound(id)
	}
	rawURL := mcdrCatalogueEndpoint + url.PathEscape(id) + "/" + document
	return p.reader().GetJSON(ctx, rawURL, out, ErrPluginNotFound(id))
}

// reader is one configured MCDR catalogue read.
func (p *Provider) reader() providerapi.Reader {
	return providerapi.Reader{
		Network:   p.network,
		Logger:    p.logger,
		Name:      "mcdr catalogue",
		LogPrefix: "mcdr catalogue: GET ",
		Status: func(status int) error {
			return fmt.Errorf("unexpected status %d", status)
		},
		Wrap: func(err error) error {
			return fmt.Errorf("%w: %w", ErrorCatalogueApi, err)
		},
		Decode: func(err error) error {
			return fmt.Errorf("%w: %w", ErrorCatalogueApi, err)
		},
	}
}
