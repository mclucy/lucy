package routing

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/mclucy/lucy/upstream"
	versionpkg "github.com/mclucy/lucy/version"
)

var (
	neoForgeMavenBaseURL = "https://maven.neoforged.net/releases/net/neoforged/neoforge"
	neoForgeMetadataURL  = "https://maven.neoforged.net/releases/net/neoforged/neoforge/maven-metadata.xml"
	neoForgeDocsURL      = "https://docs.neoforged.net/user/docs/server/"
)

// latestNeoForgeMinecraft reports the newest Minecraft version the metadata
// lists a build for. NeoForge encodes the Minecraft version in the loader
// version prefix.
func (r *Router) latestNeoForgeMinecraft(
	ctx context.Context,
) (versionpkg.Version, error) {
	loaders, err := r.mavenVersions(ctx, neoForgeMetadataURL)
	if err != nil {
		return "", err
	}
	versions := make([]versionpkg.Version, 0, len(loaders))
	for _, loader := range loaders {
		if minecraft, ok := minecraftVersionOf(loader); ok {
			versions = append(versions, minecraft)
		}
	}
	return versionpkg.NewestMinecraft(versions)
}

func (r *Router) neoForgeBuilds(
	ctx context.Context,
	minecraft versionpkg.Version,
) (upstream.ServerProductBuilds, error) {
	catalog, err := r.neoForgeCatalog(ctx, minecraft)
	return catalog.list(), err
}

func (r *Router) neoForgeCatalog(
	ctx context.Context,
	minecraft versionpkg.Version,
) (forgeBuildCatalog, error) {
	loaders, err := r.mavenVersions(ctx, neoForgeMetadataURL)
	if err != nil {
		return forgeBuildCatalog{}, err
	}
	var catalog forgeBuildCatalog
	for _, loader := range slices.Backward(loaders) {
		game, ok := minecraftVersionOf(loader)
		if !ok || game != minecraft {
			continue
		}
		build := upstream.ServerProductBuild{
			Version:   versionpkg.Version(loader),
			Stability: upstream.BuildStable,
		}
		if isPrereleaseVersion(loader) {
			build.Stability = upstream.BuildPrerelease
		} else if catalog.recommended == "" {
			catalog.recommended = build.Version
		}
		if catalog.latest == "" {
			catalog.latest = build.Version
		}
		catalog.builds = append(catalog.builds, build)
	}
	return catalog, nil
}

// minecraftVersionOf inverts the loader version prefix: 21.4.16 belongs to
// Minecraft 1.21.4, 21.1.66 to 1.21.1, and 26.3.0.98 to 26.3.
func minecraftVersionOf(loader string) (versionpkg.Version, bool) {
	// Qualifiers such as +snapshot-1 and +pre-3 target a preview of the game.
	if strings.Contains(loader, "+") || !forgeBuildVersion.MatchString(loader) {
		return "", false
	}
	base, _, _ := strings.Cut(loader, "-")
	parts := strings.Split(base, ".")
	if len(parts) < 3 {
		return "", false
	}
	major, err := strconv.Atoi(parts[0])
	if err != nil {
		return "", false
	}
	minor, err := strconv.Atoi(parts[1])
	if err != nil {
		return "", false
	}
	if major >= 26 {
		patch, err := strconv.Atoi(parts[2])
		if err != nil {
			return "", false
		}
		if patch != 0 {
			return versionpkg.Version(fmt.Sprintf("%d.%d.%d", major, minor, patch)), true
		}
		return versionpkg.Version(fmt.Sprintf("%d.%d", major, minor)), true
	}
	if minor == 0 {
		return versionpkg.Version(fmt.Sprintf("1.%d", major)), true
	}
	return versionpkg.Version(fmt.Sprintf("1.%d.%d", major, minor)), true
}

func (r *Router) neoForgePackage(
	ctx context.Context,
	minecraft versionpkg.Version,
	selector versionpkg.Version,
) (upstream.ResolvedPackage, error) {
	gameVersion, err := minecraftVersionForInstall(minecraft, "neoforge")
	if err != nil {
		return upstream.ResolvedPackage{}, err
	}
	neoForgeVersion := selector.String()
	if floatingSelector(selector) {
		catalog, err := r.neoForgeCatalog(ctx, gameVersion)
		if err != nil {
			return upstream.ResolvedPackage{}, err
		}
		neoForgeVersion = string(catalog.selectVersion(selector))
		if neoForgeVersion == "" && selector == versionpkg.Stable {
			return upstream.ResolvedPackage{}, fmt.Errorf(
				"no stable NeoForge release found for Minecraft %s; see %s",
				gameVersion,
				neoForgeDocsURL,
			)
		}
		if neoForgeVersion == "" {
			return upstream.ResolvedPackage{}, fmt.Errorf(
				"no NeoForge version found for Minecraft %s; see %s",
				gameVersion,
				neoForgeDocsURL,
			)
		}
	} else if game, ok := minecraftVersionOf(neoForgeVersion); !ok || game != gameVersion {
		return upstream.ResolvedPackage{}, fmt.Errorf(
			"NeoForge version %q does not target Minecraft %s",
			neoForgeVersion,
			gameVersion,
		)
	}
	return upstream.ResolvedPackage{
		FileURL: neoForgeInstallerURL(neoForgeVersion),
		Filename: fmt.Sprintf(
			"neoforge-%s-installer.jar",
			neoForgeVersion,
		),
	}, nil
}

func isPrereleaseVersion(version string) bool {
	lower := strings.ToLower(version)
	for _, marker := range []string{
		"-beta", "-alpha", "-pre", "-rc", "-snapshot",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func neoForgeInstallerURL(neoForgeVersion string) string {
	return fmt.Sprintf(
		"%s/%s/neoforge-%s-installer.jar",
		neoForgeMavenBaseURL,
		neoForgeVersion,
		neoForgeVersion,
	)
}
