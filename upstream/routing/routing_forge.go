package routing

import (
	"cmp"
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
	forgeDocsURL          = "https://files.minecraftforge.net/"
	forgePromotionsURL    = "https://files.minecraftforge.net/net/minecraftforge/forge/promotions_slim.json"
	forgeMavenBaseURL     = "https://maven.minecraftforge.net/net/minecraftforge/forge"
	forgeMetadataURL      = forgeMavenBaseURL + "/maven-metadata.xml"
	neoForgeComparisonURL = "https://docs.neoforged.net/user/docs/server"
)

type forgePromotions struct {
	Promos map[string]string `json:"promos"`
}

// Forge names the channels in promotions. NeoForge publishes builds in
// release order, with prerelease markers on the versions.
type forgeBuildCatalog struct {
	builds      []upstream.ServerProductBuild
	recommended version.Version
	latest      version.Version
}

func (c forgeBuildCatalog) selectVersion(selector version.Version) version.Version {
	switch selector {
	case version.Stable:
		return c.recommended
	case version.Beta:
		return cmp.Or(c.latest, c.recommended)
	default:
		return cmp.Or(c.recommended, c.latest)
	}
}

func (c forgeBuildCatalog) list() upstream.ServerProductBuilds {
	return upstream.ServerProductBuilds{
		Builds:      c.builds,
		Recommended: c.recommended,
		Default:     c.selectVersion(version.Any),
	}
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

// Lucy supports the Java 8 LaunchWrapper releases and the later installers
// that generate launch arguments. The intervening processor-based installers
// need a different server layout.
func supportsForgeInstaller(minecraft version.Version) bool {
	parsed, err := version.ParseVersion(minecraft, version.DialectMinecraft)
	if err != nil {
		return false
	}
	release, ok := parsed.(*version.MinecraftVersion)
	if !ok {
		return false
	}
	if release.Post26 || release.Update >= 17 {
		return true
	}
	return release.Update == 7 && release.Hotfix >= 10 ||
		release.Update >= 8 && release.Update <= 12
}

func (r *Router) forgeBuilds(
	ctx context.Context,
	minecraft version.Version,
) (upstream.ServerProductBuilds, error) {
	if !supportsForgeInstaller(minecraft) {
		return upstream.ServerProductBuilds{}, nil
	}
	catalog, err := r.forgeCatalog(ctx, minecraft)
	if err != nil || len(catalog.builds) < 2 {
		return catalog.list(), err
	}
	// Forge's Maven index mixes ascending and descending blocks.
	parsed := make(map[version.Version]version.ResolvableVersion, len(catalog.builds))
	for _, build := range catalog.builds {
		v, err := version.ParseVersion(build.Version, version.DialectMaven)
		if err != nil {
			return upstream.ServerProductBuilds{}, fmt.Errorf("parse Forge build: %w", err)
		}
		parsed[build.Version] = v
	}
	slices.SortFunc(catalog.builds, func(a, b upstream.ServerProductBuild) int {
		order, _ := version.Compare(parsed[b.Version], parsed[a.Version])
		return order
	})
	return catalog.list(), nil
}

func (r *Router) forgeCatalog(
	ctx context.Context,
	minecraft version.Version,
) (forgeBuildCatalog, error) {
	versions, err := r.mavenVersions(ctx, forgeMetadataURL)
	if err != nil {
		return forgeBuildCatalog{}, err
	}
	var catalog forgeBuildCatalog
	prefix := minecraft.String() + "-"
	for _, coordinate := range versions {
		build, ok := strings.CutPrefix(coordinate, prefix)
		if !ok || !forgeBuildVersion.MatchString(build) {
			continue
		}
		catalog.builds = append(catalog.builds, upstream.ServerProductBuild{
			Version:   version.Version(build),
			Stability: upstream.BuildUnknown,
		})
	}
	if len(catalog.builds) == 0 {
		return catalog, nil
	}
	promotions, err := r.forgePromotions(ctx)
	if err != nil {
		return forgeBuildCatalog{}, err
	}
	catalog.recommended = catalog.promoted(promotions.Promos[prefix+"recommended"])
	catalog.latest = catalog.promoted(promotions.Promos[prefix+"latest"])
	for i, build := range catalog.builds {
		if build.Version == catalog.recommended {
			catalog.builds[i].Stability = upstream.BuildStable
			break
		}
	}
	return catalog, nil
}

// Promotions omit the Maven branch suffix. Prefer an exact match and never
// select an unpublished build or guess between branches.
func (c forgeBuildCatalog) promoted(promotion string) version.Version {
	var match version.Version
	var ambiguous bool
	for _, build := range c.builds {
		if string(build.Version) == promotion {
			return build.Version
		}
		if number, _, _ := strings.Cut(string(build.Version), "-"); number == promotion {
			ambiguous = match != ""
			match = build.Version
		}
	}
	if ambiguous {
		return ""
	}
	return match
}

func (r *Router) forgePackage(
	ctx context.Context,
	minecraft version.Version,
	selector version.Version,
) (upstream.ResolvedPackage, error) {
	gameVersion, err := minecraftVersionForInstall(minecraft, "forge")
	if err != nil {
		return upstream.ResolvedPackage{}, err
	}
	forgeVersion := selector.String()
	if floatingSelector(selector) {
		catalog, err := r.forgeCatalog(ctx, gameVersion)
		if err != nil {
			return upstream.ResolvedPackage{}, err
		}
		forgeVersion = string(catalog.selectVersion(selector))
		if forgeVersion == "" && selector == version.Stable {
			return upstream.ResolvedPackage{}, fmt.Errorf(
				"no recommended Forge build published for Minecraft %s; see %s",
				gameVersion,
				forgeDocsURL,
			)
		}
		if forgeVersion == "" {
			return upstream.ResolvedPackage{}, fmt.Errorf(
				"no promoted Forge build published for Minecraft %s; see %s (Forge) and %s (NeoForge comparison)",
				gameVersion,
				forgeDocsURL,
				neoForgeComparisonURL,
			)
		}
	}
	return upstream.ResolvedPackage{
		FileURL: forgeInstallerURL(gameVersion, forgeVersion),
		Filename: fmt.Sprintf(
			"forge-%s-%s-installer.jar",
			gameVersion.String(),
			forgeVersion,
		),
	}, nil
}

// floatingSelector reports whether a selector names a channel instead of an
// exact version. This set intentionally differs from floating().
func floatingSelector(selector version.Version) bool {
	return selector == "" || selector.CanInfer() || selector == version.Unknown
}

func minecraftVersionForInstall(
	minecraft version.Version,
	product string,
) (version.Version, error) {
	if minecraft == "" || minecraft.IsInvalid() || minecraft.CanInfer() {
		return "", fmt.Errorf(
			"%s bootstrap requires a concrete Minecraft version",
			product,
		)
	}
	return minecraft, nil
}

func forgeInstallerURL(
	gameVersion version.Version,
	forgeVersion string,
) string {
	escaped := url.PathEscape(
		fmt.Sprintf("%s-%s", gameVersion.String(), forgeVersion),
	)
	return fmt.Sprintf(
		"%s/%s/forge-%s-installer.jar",
		forgeMavenBaseURL,
		escaped,
		escaped,
	)
}
