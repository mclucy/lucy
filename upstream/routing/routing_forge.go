package routing

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"net/url"
	"strings"

	"github.com/mclucy/lucy/cache"
	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/upstream"
	"github.com/mclucy/lucy/version"
)

const (
	forgeDocsURL          = "https://files.minecraftforge.net/"
	forgePromotionsURL    = "https://files.minecraftforge.net/net/minecraftforge/forge/promotions_slim.json"
	forgeMavenBaseURL     = "https://maven.minecraftforge.net/net/minecraftforge/forge"
	neoForgeComparisonURL = "https://docs.neoforged.net/user/docs/server"
)

type forgePromotions struct {
	Promos map[string]string `json:"promos"`
}

// latestForgeMinecraft reports the newest Minecraft version the promotions
// list a build for. Forge publishes release builds only.
func (r *Router) latestForgeMinecraft(
	ctx context.Context,
) (version.Version, error) {
	body, err := r.network.CachedGetBytes(
		ctx,
		forgePromotionsURL,
		cache.BytesRequestOptions{Kind: cache.KindMetadata},
	)
	if err != nil {
		return "", fmt.Errorf("fetch forge promotions failed: %w", err)
	}
	var data forgePromotions
	if err := json.Unmarshal(body, &data); err != nil {
		return "", fmt.Errorf("parse forge promotions failed: %w", err)
	}
	versions := make([]version.Version, 0, len(data.Promos))
	for key := range data.Promos {
		minecraft, _, found := strings.Cut(key, "-")
		if found && minecraft != "" {
			versions = append(versions, version.Version(minecraft))
		}
	}
	return version.NewestMinecraft(versions)
}

func (r *Router) forgePackage(
	ctx context.Context,
	minecraft version.Version,
	id catalog.VersionedRef,
) (upstream.ResolvedPackage, error) {
	gameVersion, err := minecraftVersionForInstall(minecraft, "forge")
	if err != nil {
		return upstream.ResolvedPackage{}, err
	}

	forgeVersion, err := r.forgeVersionFromPackageRef(ctx, id, gameVersion)
	if err != nil {
		return upstream.ResolvedPackage{}, err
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

func (r *Router) forgeVersionFromPackageRef(
	ctx context.Context,
	ref catalog.VersionedRef,
	gameVersion version.Version,
) (string, error) {
	if ref.Version != version.Beta &&
		ref.Version != version.Stable &&
		ref.Version != version.Any &&
		ref.Version != version.Unknown {
		return ref.Version.String(), nil
	}
	return r.forgeVersion(ctx, gameVersion, ref.Version)
}

// forgeVersion selects a Forge version from the `promotions` data. stable
// accepts the recommended promotion only; beta accepts the latest promotion;
// any prefers the recommended release and falls back to the latest.
func (r *Router) forgeVersion(
	ctx context.Context,
	gameVersion version.Version,
	selector version.Version,
) (string, error) {
	body, err := r.network.CachedGetBytes(
		ctx,
		forgePromotionsURL,
		cache.BytesRequestOptions{Kind: cache.KindMetadata},
	)
	if err != nil {
		return "", fmt.Errorf("fetch forge promotions failed: %w", err)
	}

	var data forgePromotions
	if err := json.Unmarshal(body, &data); err != nil {
		return "", fmt.Errorf("parse forge promotions failed: %w", err)
	}
	if len(data.Promos) == 0 {
		return "", fmt.Errorf("forge promotions is empty; see %s", forgeDocsURL)
	}

	keyBase := gameVersion.String()
	recommended := data.Promos[keyBase+"-recommended"]
	latest := data.Promos[keyBase+"-latest"]
	switch selector {
	case version.Stable:
		if recommended != "" {
			return recommended, nil
		}
	case version.Beta:
		if latest != "" {
			return latest, nil
		}
		if recommended != "" {
			return recommended, nil
		}
	default:
		if recommended != "" {
			return recommended, nil
		}
		if latest != "" {
			return latest, nil
		}
	}

	return "", fmt.Errorf(
		"no forge version found for minecraft %s in promotions data; see %s (Forge) and %s (NeoForge comparison)",
		gameVersion,
		forgeDocsURL,
		neoForgeComparisonURL,
	)
}

func forgeInstallerURL(
	gameVersion version.Version,
	forgeVersion string,
) string {
	combinedVersion := fmt.Sprintf("%s-%s", gameVersion.String(), forgeVersion)
	escaped := url.PathEscape(combinedVersion)
	return fmt.Sprintf(
		"%s/%s/forge-%s-installer.jar",
		forgeMavenBaseURL,
		escaped,
		escaped,
	)
}
