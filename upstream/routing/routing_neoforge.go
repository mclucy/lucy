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

const (
	neoForgeMavenBaseURL = "https://maven.neoforged.net/releases/net/neoforged/neoforge"
	neoForgeMetadataURL  = neoForgeMavenBaseURL + "/maven-metadata.xml"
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
	loaders, err := r.mavenVersions(ctx, neoForgeMetadataURL)
	if err != nil {
		return upstream.ServerProductBuilds{}, err
	}
	var out upstream.ServerProductBuilds
	// NeoForge publishes its Maven versions in release order.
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
		}
		out.Builds = append(out.Builds, build)
	}
	return out, nil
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

func neoForgePackage(minecraft, build versionpkg.Version) (upstream.ResolvedPackage, error) {
	loader := build.String()
	if game, ok := minecraftVersionOf(loader); !ok || game != minecraft {
		return upstream.ResolvedPackage{}, fmt.Errorf(
			"NeoForge version %q does not target Minecraft %s",
			loader,
			minecraft,
		)
	}
	filename := "neoforge-" + loader + "-installer.jar"
	return upstream.ResolvedPackage{
		FileURL:  neoForgeMavenBaseURL + "/" + loader + "/" + filename,
		Filename: filename,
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
