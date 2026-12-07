package routing

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/mclucy/lucy/cache"
	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/internal/fileschema"
	"github.com/mclucy/lucy/version"
)

// mojangVersionManifestURL is Mojang's version index.
const mojangVersionManifestURL = "https://piston-meta.mojang.com/mc/game/version_manifest_v2.json"

// legacyJavaAdvisory is the Java major version for versions whose metadata
// predates the javaVersion block.
const legacyJavaAdvisory = 8

type mojangVersionDetail struct {
	JavaVersion *struct {
		MajorVersion int `json:"majorVersion"`
	} `json:"javaVersion"`
	Downloads struct {
		Server *struct {
			Sha1 string `json:"sha1"`
			URL  string `json:"url"`
		} `json:"server"`
	} `json:"downloads"`
}

func (r *Router) mojangVersionManifest(
	ctx context.Context,
) (*fileschema.ApiMojangMinecraftVersionManifest, error) {
	data, err := r.network.CachedGetBytes(
		ctx,
		mojangVersionManifestURL,
		cache.BytesRequestOptions{Kind: cache.KindMetadata},
	)
	if err != nil {
		return nil, fmt.Errorf("fetch mojang version manifest failed: %w", err)
	}
	manifest := &fileschema.ApiMojangMinecraftVersionManifest{}
	if err := json.Unmarshal(data, manifest); err != nil {
		return nil, fmt.Errorf("parse mojang version manifest failed: %w", err)
	}
	if len(manifest.Versions) == 0 {
		return nil, errors.New("mojang version manifest has no versions")
	}
	return manifest, nil
}

// resolveMojangVersionEntry selects the manifest entry for a version selector.
// A floating selector resolves to the latest release, or to the latest
// snapshot when it names the snapshot channel.
func resolveMojangVersionEntry(
	manifest *fileschema.ApiMojangMinecraftVersionManifest,
	target version.Version,
) (string, string, error) {
	selected := target.String()
	if target == "" || target.CanInfer() || target == version.Unknown {
		selected = manifest.Latest.Release
	}
	if strings.EqualFold(selected, "snapshot") {
		selected = manifest.Latest.Snapshot
	}
	for i := range manifest.Versions {
		if manifest.Versions[i].ID == selected {
			return manifest.Versions[i].ID, manifest.Versions[i].URL, nil
		}
	}
	return "", "", fmt.Errorf(
		"minecraft version %s not found in mojang manifest",
		target.String(),
	)
}

func (r *Router) fetchMojangVersionDetail(
	ctx context.Context,
	versionURL string,
) (*mojangVersionDetail, error) {
	data, err := r.network.CachedGetBytes(
		ctx,
		versionURL,
		cache.BytesRequestOptions{
			Kind: cache.KindMetadata,
			TTL:  7 * 24 * time.Hour,
		},
	)
	if err != nil {
		return nil, fmt.Errorf(
			"fetch minecraft version metadata failed: %w",
			err,
		)
	}
	detail := &mojangVersionDetail{}
	if err := json.Unmarshal(data, detail); err != nil {
		return nil, fmt.Errorf(
			"parse minecraft version metadata failed: %w",
			err,
		)
	}
	return detail, nil
}

// mojangVersion resolves a selector to the manifest ID and version metadata in
// one pass.
func (r *Router) mojangVersion(
	ctx context.Context,
	target version.Version,
) (string, *mojangVersionDetail, error) {
	manifest, err := r.mojangVersionManifest(ctx)
	if err != nil {
		return "", nil, err
	}
	versionID, versionURL, err := resolveMojangVersionEntry(manifest, target)
	if err != nil {
		return "", nil, err
	}
	detail, err := r.fetchMojangVersionDetail(ctx, versionURL)
	if err != nil {
		return "", nil, err
	}
	return versionID, detail, nil
}

// javaAdvisory returns the Java major version Mojang's launcher ships for the
// Minecraft version. Lucy treats it as an advisory minimum.
//
// Versions from 13w24a through 1.6.4 carry no javaVersion block. Mojang pairs
// the versions on both sides of that gap with JRE 8, so they fall back to 8.
func (r *Router) javaAdvisory(
	ctx context.Context,
	minecraft version.Version,
) (int, error) {
	versionID, detail, err := r.mojangVersion(ctx, minecraft)
	if err != nil {
		return 0, err
	}
	if detail.JavaVersion == nil {
		return legacyJavaAdvisory, nil
	}
	if detail.JavaVersion.MajorVersion <= 0 {
		return 0, fmt.Errorf(
			"minecraft version %s declares no java major version",
			versionID,
		)
	}
	return detail.JavaVersion.MajorVersion, nil
}

// minecraftArtifact selects Mojang's dedicated server jar for the requested
// version, including its published SHA-1.
func (r *Router) minecraftArtifact(
	ctx context.Context,
	minecraft version.Version,
) (catalog.Artifact, error) {
	versionID, detail, err := r.mojangVersion(ctx, minecraft)
	if err != nil {
		return catalog.Artifact{}, err
	}
	if detail.Downloads.Server == nil {
		return catalog.Artifact{}, fmt.Errorf(
			"minecraft version %s does not provide a dedicated server jar",
			versionID,
		)
	}
	return catalog.Artifact{
		Provider:  catalog.ProviderMojang,
		ProjectID: "minecraft",
		Version:   minecraft,
		Filename:  "server.jar",
		URL:       detail.Downloads.Server.URL,
		Hashes:    map[string]string{"sha1": detail.Downloads.Server.Sha1},
	}, nil
}
