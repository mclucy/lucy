package routing

import (
	"context"
	"encoding/json/v2"
	"encoding/xml"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/mclucy/lucy/cache"
	"github.com/mclucy/lucy/upstream"
	"github.com/mclucy/lucy/version"
)

const (
	forgeDocsURL       = "https://files.minecraftforge.net/"
	forgePromotionsURL = "https://files.minecraftforge.net/net/minecraftforge/forge/promotions_slim.json"
	forgeMavenBaseURL  = "https://maven.minecraftforge.net/net/minecraftforge/forge"
	forgeMetadataURL   = forgeMavenBaseURL + "/maven-metadata.xml"
)

type forgePromotions struct {
	Promos map[string]string `json:"promos"`
}

func (r *Router) mavenVersions(ctx context.Context, endpoint string) ([]string, error) {
	body, err := r.network.CachedGetBytes(
		ctx,
		endpoint,
		cache.BytesRequestOptions{Kind: cache.KindMetadata},
	)
	if err != nil {
		return nil, fmt.Errorf("fetch Maven metadata from %s: %w", endpoint, err)
	}
	var metadata struct {
		XMLName  xml.Name `xml:"metadata"`
		Versions *struct {
			List []string `xml:"version"`
		} `xml:"versioning>versions"`
	}
	if err := xml.Unmarshal(body, &metadata); err != nil {
		return nil, fmt.Errorf("parse Maven metadata from %s: %w", endpoint, err)
	}
	if metadata.Versions == nil {
		return nil, fmt.Errorf("Maven metadata from %s has no versions element", endpoint)
	}
	return metadata.Versions.List, nil
}

// latestForgeMinecraft reports the newest Minecraft version the promotions
// list a build for. Forge publishes release builds only.
func (r *Router) latestForgeMinecraft(
	ctx context.Context,
) (version.Version, error) {
	promotions, err := r.forgePromotions(ctx)
	if err != nil {
		return "", err
	}
	versions := make([]version.Version, 0, len(promotions.Promos))
	for key := range promotions.Promos {
		minecraft, _, found := strings.Cut(key, "-")
		if found && minecraft != "" {
			versions = append(versions, version.Version(minecraft))
		}
	}
	return version.NewestMinecraft(versions)
}

func (r *Router) forgePromotions(
	ctx context.Context,
) (*forgePromotions, error) {
	body, err := r.network.CachedGetBytes(
		ctx,
		forgePromotionsURL,
		cache.BytesRequestOptions{Kind: cache.KindMetadata},
	)
	if err != nil {
		return nil, fmt.Errorf("fetch forge promotions failed: %w", err)
	}
	var data forgePromotions
	if err := json.Unmarshal(body, &data); err != nil {
		return nil, fmt.Errorf("parse forge promotions failed: %w", err)
	}
	if data.Promos == nil {
		return nil, fmt.Errorf("forge promotions has no promos map; see %s", forgeDocsURL)
	}
	return &data, nil
}

var forgeBuildVersion = regexp.MustCompile(`^\d+(\.\d+)*(-[a-zA-Z0-9._+-]+)?$`)

func supportsForgeInstaller(minecraft version.Version) bool {
	parsed, err := version.ParseVersion(minecraft, version.DialectMinecraft)
	if err != nil {
		return false
	}
	release, ok := parsed.(*version.MinecraftVersion)
	if !ok {
		return false
	}
	return release.Post26 || release.Update >= 8 || release.Update == 7 && release.Hotfix >= 10
}

func (r *Router) forgeBuilds(
	ctx context.Context,
	minecraft version.Version,
) (upstream.ServerProductBuilds, error) {
	if !supportsForgeInstaller(minecraft) {
		return upstream.ServerProductBuilds{}, nil
	}
	versions, err := r.mavenVersions(ctx, forgeMetadataURL)
	if err != nil {
		return upstream.ServerProductBuilds{}, err
	}
	// Forge's Maven index mixes ascending and descending blocks.
	type mavenBuild struct {
		raw    version.Version
		parsed version.ResolvableVersion
	}
	matching := []mavenBuild{}
	prefix := minecraft.String() + "-"
	for _, coordinate := range versions {
		build, ok := strings.CutPrefix(coordinate, prefix)
		if !ok || !forgeBuildVersion.MatchString(build) {
			continue
		}
		raw := version.Version(build)
		parsed, err := version.ParseVersion(raw, version.DialectMaven)
		if err != nil {
			return upstream.ServerProductBuilds{}, fmt.Errorf("parse Forge build: %w", err)
		}
		matching = append(matching, mavenBuild{raw: raw, parsed: parsed})
	}
	if len(matching) == 0 {
		return upstream.ServerProductBuilds{}, nil
	}
	promotions, err := r.forgePromotions(ctx)
	if err != nil {
		return upstream.ServerProductBuilds{}, err
	}
	slices.SortFunc(matching, func(a, b mavenBuild) int {
		order, _ := version.Compare(b.parsed, a.parsed)
		return order
	})
	builds := make([]upstream.ServerProductBuild, len(matching))
	for i, build := range matching {
		builds[i] = upstream.ServerProductBuild{
			Version:   build.raw,
			Stability: upstream.BuildUnknown,
		}
	}
	if recommended := forgePromotion(builds, promotions.Promos[prefix+"recommended"]); recommended != nil {
		recommended.Stability = upstream.BuildStable
	}
	out := upstream.ServerProductBuilds{Builds: builds}
	if latest := forgePromotion(builds, promotions.Promos[prefix+"latest"]); latest != nil {
		out.Default = latest.Version
	}
	return out, nil
}

// Promotions omit the Maven branch suffix. Prefer an exact match and never
// select an unpublished build or guess between branches.
func forgePromotion(builds []upstream.ServerProductBuild, promotion string) *upstream.ServerProductBuild {
	if promotion == "" {
		return nil
	}
	var match *upstream.ServerProductBuild
	var ambiguous bool
	for i, build := range builds {
		if string(build.Version) == promotion {
			return &builds[i]
		}
		if number, _, _ := strings.Cut(string(build.Version), "-"); number == promotion {
			ambiguous = match != nil
			match = &builds[i]
		}
	}
	if ambiguous {
		return nil
	}
	return match
}

func forgePackage(minecraft, build version.Version) upstream.ResolvedPackage {
	coordinate := minecraft.String() + "-" + build.String()
	escaped := url.PathEscape(coordinate)
	return upstream.ResolvedPackage{
		FileURL:  forgeMavenBaseURL + "/" + escaped + "/forge-" + escaped + "-installer.jar",
		Filename: "forge-" + coordinate + "-installer.jar",
	}
}
