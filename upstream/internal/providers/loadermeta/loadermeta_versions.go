package loadermeta

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/mclucy/lucy/cache"
	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/upstream"
	"github.com/mclucy/lucy/version"
)

const metaTTL = 3 * 24 * time.Hour

// Builds lists compatible loaders in the API's newest-first order.
func (p *Provider) Builds(
	ctx context.Context,
	game version.Version,
) (upstream.ServerProductBuilds, error) {
	compatible, err := p.compatibleLoaders(ctx, game)
	if err != nil || len(compatible) == 0 {
		return upstream.ServerProductBuilds{}, err
	}
	// Quilt's game list is unordered. Both loaders publish release order
	// and stability in the global index.
	versions, err := p.loaderVersions(ctx)
	if err != nil {
		return upstream.ServerProductBuilds{}, err
	}
	builds := make([]upstream.ServerProductBuild, 0, min(len(compatible), len(versions)))
	for _, entry := range versions {
		if _, ok := compatible[entry.Version]; !ok {
			continue
		}
		builds = append(builds, upstream.ServerProductBuild{
			Version:   version.Version(entry.Version),
			Stability: entry.stability(p.definition.StableFlag),
		})
	}
	if len(builds) == 0 {
		return upstream.ServerProductBuilds{}, fmt.Errorf(
			"%s global index contains none of the loaders listed for Minecraft %s",
			p.definition.ProjectID,
			game,
		)
	}
	return upstream.ServerProductBuilds{Builds: builds}, nil
}

// ResolveLoaderVersion uses the smaller global index for an exact pin.
// The server profile then confirms compatibility with the game.
func (p *Provider) ResolveLoaderVersion(
	ctx context.Context,
	exact version.Version,
) (LoaderVersion, error) {
	if floating(exact) || exact.IsInvalid() {
		return LoaderVersion{}, errors.New("expected an exact loader version")
	}
	versions, err := p.loaderVersions(ctx)
	if err != nil {
		return LoaderVersion{}, err
	}
	i := slices.IndexFunc(versions, func(entry loaderVersionEntry) bool {
		return entry.Version == string(exact)
	})
	if i < 0 {
		return LoaderVersion{}, fmt.Errorf("loader version %s not found", exact)
	}
	entry := versions[i]
	return LoaderVersion{
		Version: exact,
		Maven:   entry.Maven,
		Hashes:  entry.Hashes,
	}, nil
}

// LatestGameVersion reports the newest Minecraft release the loader publishes
// builds for.
func (p *Provider) LatestGameVersion(
	ctx context.Context,
) (version.Version, error) {
	versions, err := p.gameVersions(ctx)
	if err != nil {
		return "", err
	}
	entry, err := selectGameVersion(versions, version.Stable)
	if err != nil {
		return "", err
	}
	return version.Version(entry.Version), nil
}

func (p *Provider) loaderVersions(ctx context.Context) ([]loaderVersionEntry, error) {
	var versions []loaderVersionEntry
	if err := p.fetchVersionsMeta(ctx, "loader", &versions); err != nil {
		return nil, err
	}
	return versions, nil
}

func (p *Provider) compatibleLoaders(
	ctx context.Context,
	game version.Version,
) (map[string]struct{}, error) {
	var rows []gameLoader
	kind := "loader/" + url.PathEscape(game.String())
	if err := p.fetchVersionsMeta(ctx, kind, &rows); err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	compatible := make(map[string]struct{}, len(rows))
	for _, row := range rows {
		v := version.Version(row.Loader.Version)
		if floating(v) || v.IsInvalid() || strings.TrimSpace(row.Loader.Version) != row.Loader.Version {
			return nil, fmt.Errorf(
				"invalid %s loader version %q for Minecraft %s",
				p.definition.ProjectID,
				row.Loader.Version,
				game,
			)
		}
		compatible[row.Loader.Version] = struct{}{}
	}
	return compatible, nil
}

func (p *Provider) gameVersions(
	ctx context.Context,
) ([]gameVersionEntry, error) {
	var versions []gameVersionEntry
	if err := p.fetchVersionsMeta(ctx, "game", &versions); err != nil {
		return nil, err
	}
	return versions, nil
}

// fetchVersionsMeta reads one version list of the loader meta API.
func (p *Provider) fetchVersionsMeta(
	ctx context.Context,
	kind string,
	target any,
) error {
	endpoint := p.definition.APIBase + "/" +
		p.definition.APIVersion + "/versions/" + kind
	res, err := p.network.CachedGetRequest(
		ctx,
		endpoint,
		cache.BytesRequestOptions{
			Kind: cache.KindMetadata,
			TTL:  metaTTL,
		},
	)
	if err != nil {
		return fmt.Errorf(
			"fetch %s %s versions meta failed: %w",
			p.definition.ProjectID,
			kind,
			err,
		)
	}
	if res.StatusCode != http.StatusOK {
		if strings.HasPrefix(kind, "loader/") && p.unsupportedGame(res) {
			return nil
		}
		return fmt.Errorf(
			"fetch %s %s versions meta failed: status %d",
			p.definition.ProjectID,
			kind,
			res.StatusCode,
		)
	}
	if jsontext.Value(res.Data).Kind() == 'n' {
		return fmt.Errorf("null %s %s versions meta", p.definition.ProjectID, kind)
	}
	if err := json.Unmarshal(res.Data, target); err != nil {
		return fmt.Errorf(
			"parse %s %s versions meta failed: %w",
			p.definition.ProjectID,
			kind,
			err,
		)
	}
	return nil
}

// Fabric returns an empty array with status 400. Quilt returns a structured
// 404. A proxy error with the same status does not establish incompatibility.
func (p *Provider) unsupportedGame(res *cache.BytesResponse) bool {
	switch {
	case p.definition.Provider == catalog.ProviderFabric && res.StatusCode == http.StatusBadRequest:
		var rows []gameLoader
		return json.Unmarshal(res.Data, &rows) == nil && rows != nil && len(rows) == 0
	case p.definition.Provider == catalog.ProviderQuilt && res.StatusCode == http.StatusNotFound:
		var body struct {
			Code string `json:"code"`
		}
		return json.Unmarshal(res.Data, &body) == nil && body.Code == "not_found"
	default:
		return false
	}
}

func (entry loaderVersionEntry) stability(stableFlag bool) upstream.BuildStability {
	// Fabric marks the recommended loader, not every release, as stable.
	if stableFlag && entry.Stable {
		return upstream.BuildStable
	}
	if strings.Contains(entry.Version, "-") {
		return upstream.BuildPrerelease
	}
	if stableFlag {
		return upstream.BuildUnknown
	}
	return upstream.BuildStable
}

// selectGameVersion picks from the newest-first Minecraft version list.
func selectGameVersion(
	versions []gameVersionEntry,
	selector version.Version,
) (gameVersionEntry, error) {
	if selector.IsInvalid() || selector == "" {
		return gameVersionEntry{}, errors.New("unknown game selector")
	}
	if len(versions) == 0 {
		return gameVersionEntry{}, errors.New(
			"no game versions available",
		)
	}
	switch selector {
	case version.Stable:
		for _, entry := range versions {
			if entry.Stable {
				return entry, nil
			}
		}
		return gameVersionEntry{}, errors.New(
			"no stable Minecraft version in loader metadata",
		)
	case version.Beta, version.Any:
		return versions[0], nil
	}
	for _, entry := range versions {
		if entry.Version == selector.String() {
			return entry, nil
		}
	}
	return gameVersionEntry{}, fmt.Errorf(
		"game version %s not found", selector.String(),
	)
}
