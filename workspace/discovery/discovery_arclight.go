package discovery

import (
	"encoding/json/v2"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/mclucy/lucy/catalog"
	versionpkg "github.com/mclucy/lucy/version"
)

var arclightJarNamePattern = regexp.MustCompile(
	`^arclight-(?:forge|neoforge|fabric)-(\d+\.\d+(?:\.\d+)?)(?:[-.].*)?\.jar$`,
)

// discoverArclight recognizes Arclight hybrid server jars. Loader evidence is
// kept as a concrete runtime component; the jar itself is the sole entry
// point of the installation.
func discoverArclight(s *scan) ([]Installation, []Finding) {
	return discoverProductCandidates(s, inspectArclightInstallation)
}

// Sources:
// - https://arclight.izzel.io/
// - https://deepwiki.com/IzzelAliz/Arclight/1-overview
func inspectArclightInstallation(
	s *scan,
	primary *artifact,
) ([]Installation, error) {
	manifest, ok, err := readProductManifest(s, primary)
	if err != nil || !ok {
		return nil, err
	}
	if manifestMainValue(manifest, "main-class") !=
		"io.izzel.arclight.server.Launcher" ||
		manifestMainValue(manifest, "implementation-title") != "Arclight" {
		return nil, nil
	}

	launchProperties, err := readProductProperties(
		s,
		primary,
		"arclight-server-launch.properties",
	)
	if err != nil {
		return nil, err
	}
	hasCommonJar, err := productEntryExists(s, primary, "common.jar")
	if err != nil {
		return nil, err
	}
	if launchProperties == nil && !hasCommonJar {
		return nil, nil
	}

	implementationVersion := versionpkg.Version(
		manifestMainValue(manifest, "implementation-version"),
	)
	gameVersion := versionpkg.Unknown
	if strings.HasPrefix(string(implementationVersion), "arclight-") {
		gameVersion = minecraftVersionPrefix(
			string(implementationVersion),
			"arclight-",
		)
	}
	if !hasConcreteVersion(gameVersion) {
		gameVersion = arclightGameVersionFromName(primary.Path())
	}

	loaders := make([]catalog.VersionedRef, 0, 1)
	if loader, ok := arclightLoaderEcosystem(launchProperties); ok {
		component := arclightLoaderComponent(loader)
		installerJSON, found, err := readProductEntry(
			s,
			primary,
			"META-INF/installer.json",
		)
		if err != nil {
			return nil, err
		}
		if found {
			if loaderVersion, ok := parseArclightLoaderVersion(
				installerJSON,
				loader,
			); ok {
				component.Version = loaderVersion
			}
		}
		loaders = append(loaders, component)
	}

	identity := NewHybridIdentity(
		"arclight",
		implementationVersion,
		gameVersion,
		loaders...,
	)
	installation := NewInstallation(identity, primary.Path())
	return []Installation{installation}, nil
}

// arclightGameVersionFromName extracts the Minecraft release from an Arclight
// jar filename. The release is followed by an optional dot- or
// hyphen-separated build suffix.
func arclightGameVersionFromName(path string) versionpkg.Version {
	match := arclightJarNamePattern.FindStringSubmatch(filepath.Base(path))
	if match == nil {
		return versionpkg.Unknown
	}
	return versionpkg.Version(match[1])
}

func arclightLoaderEcosystem(
	properties map[string]string,
) (catalog.Ecosystem, bool) {
	switch strings.TrimSpace(properties["launch.mainClass"]) {
	case "io.izzel.arclight.boot.fabric.application.Main_Fabric":
		return catalog.EcosystemFabric, true
	case "io.izzel.arclight.boot.neoforge.application.Main_Neoforge":
		return catalog.EcosystemNeoForge, true
	case "io.izzel.arclight.boot.forge.application.Main_Forge":
		return catalog.EcosystemForge, true
	default:
		return catalog.EcosystemUnspecified, false
	}
}

type arclightInstallerMetadata struct {
	Installer struct {
		Forge        string `json:"forge"`
		NeoForge     string `json:"neoforge"`
		FabricLoader string `json:"fabricLoader"`
	} `json:"installer"`
}

func arclightLoaderComponent(
	loader catalog.Ecosystem,
) catalog.VersionedRef {
	var name catalog.Name
	switch loader {
	case catalog.EcosystemFabric:
		name = "fabric-loader"
	case catalog.EcosystemNeoForge:
		name = "neoforge"
	case catalog.EcosystemForge:
		name = "forge"
	case catalog.EcosystemUnspecified, catalog.EcosystemMinecraft,
		catalog.EcosystemQuilt, catalog.EcosystemBukkit,
		catalog.EcosystemPaper, catalog.EcosystemBungeeCord,
		catalog.EcosystemVelocity, catalog.EcosystemSponge,
		catalog.EcosystemMCDR:
	}
	return catalog.VersionedRef{
		Ecosystem: loader,
		Name:      name,
		Version:   versionpkg.Unknown,
	}
}

func parseArclightLoaderVersion(
	data []byte,
	loader catalog.Ecosystem,
) (versionpkg.Version, bool) {
	var metadata arclightInstallerMetadata
	if err := json.Unmarshal(data, &metadata); err != nil {
		return versionpkg.Unknown, false
	}

	var version string
	switch loader {
	case catalog.EcosystemFabric:
		version = metadata.Installer.FabricLoader
	case catalog.EcosystemNeoForge:
		version = metadata.Installer.NeoForge
	case catalog.EcosystemForge:
		version = metadata.Installer.Forge
	case catalog.EcosystemUnspecified, catalog.EcosystemMinecraft,
		catalog.EcosystemQuilt, catalog.EcosystemBukkit,
		catalog.EcosystemPaper, catalog.EcosystemBungeeCord,
		catalog.EcosystemVelocity, catalog.EcosystemSponge,
		catalog.EcosystemMCDR:
	}

	loaderVersion := versionpkg.Version(strings.TrimSpace(version))
	if !hasConcreteVersion(loaderVersion) {
		return versionpkg.Unknown, false
	}
	return loaderVersion, true
}
