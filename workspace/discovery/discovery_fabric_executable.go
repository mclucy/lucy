package discovery

import (
	"archive/zip"
	"encoding/json/v2"
	"path/filepath"
	"strings"

	"github.com/mclucy/lucy/internal/fileschema"
	versionpkg "github.com/mclucy/lucy/version"
)

const (
	fabricInstallPropertiesPath   = "install.properties"
	fabricLaunchPropertiesPath    = "fabric-server-launch.properties"
	fabricMetaLauncherMainClass   = "net.fabricmc.installer.ServerLauncher"
	fabricServerDataDir           = ".fabric/server"
	fabricGeneratedLauncherPrefix = "fabric-loader-server-"
	fabricVersionSidecarPath      = "version.json"
	// fabricLauncherPropertiesPath is the sidecar file FabricServerLauncher
	// keeps beside the shim; note the extra "r" versus
	// fabricLaunchPropertiesPath, which sits inside the jar.
	fabricLauncherPropertiesPath = "fabric-server-launcher.properties"
	fabricServerJarProperty      = "serverJar"
	minecraftServerJarName       = "server.jar"
	fabricModernKnotServer       = "net.fabricmc.loader.impl.launch.knot.KnotServer"
	fabricLegacyKnotServer       = "net.fabricmc.loader.launch.knot.KnotServer"
)

// parseFabricInstallProperties reads the unattended install.properties entry
// that a Fabric meta launcher embeds. Only a complete loader and game version
// pair counts as a runtime identity.
func parseFabricInstallProperties(zipReader *zip.Reader) (
	loaderVersion versionpkg.Version,
	gameVersion versionpkg.Version,
	ok bool,
) {
	data, found, err := readArchiveEntry(zipReader, fabricInstallPropertiesPath)
	if err != nil || !found {
		return versionpkg.Unknown, versionpkg.Unknown, false
	}
	properties := parseProperties(data)
	loaderVersion = versionpkg.Version(
		strings.TrimSpace(properties["fabric-loader-version"]),
	)
	gameVersion = versionpkg.Version(
		strings.TrimSpace(properties["game-version"]),
	)
	if !hasConcreteVersion(loaderVersion) || !hasConcreteVersion(gameVersion) {
		return versionpkg.Unknown, versionpkg.Unknown, false
	}
	return loaderVersion, gameVersion, true
}

func fabricLauncherPropertiesAreServer(properties map[string]string) bool {
	mainClass := properties["launch.mainClass"]
	return mainClass == fabricModernKnotServer ||
		mainClass == fabricLegacyKnotServer
}

// parseFabricLauncherManifest returns the loader and game versions named by
// the Class-Path entries of a Fabric launch jar manifest, together with the
// raw classpath. Installer shims keep library paths relative to the root;
// generated .fabric/server launchers walk back with "./../..".
func parseFabricLauncherManifest(zipReader *zip.Reader) (
	loaderVersion versionpkg.Version,
	gameVersion versionpkg.Version,
	classPath []string,
) {
	loaderVersion = versionpkg.Unknown
	gameVersion = versionpkg.Unknown
	classPath = archiveClassPath(zipReader)
	for _, entry := range classPath {
		if parsed, found := fabricClassPathVersion(entry, "fabric-loader"); found {
			loaderVersion = parsed
		} else if parsed, found := fabricClassPathVersion(entry, "intermediary"); found {
			gameVersion = parsed
		}
	}
	return loaderVersion, gameVersion, classPath
}

// fabricClassPathVersion extracts the version segment after
// libraries/net/fabricmc/<artifact>/ in a manifest Class-Path entry.
func fabricClassPathVersion(classPath, artifact string) (versionpkg.Version, bool) {
	segments := strings.Split(filepath.ToSlash(classPath), "/")
	for i := 0; i+4 < len(segments); i++ {
		if segments[i] != "libraries" || segments[i+1] != "net" ||
			segments[i+2] != "fabricmc" || segments[i+3] != artifact {
			continue
		}
		candidate := segments[i+4]
		if candidate == "" || candidate == "." || candidate == ".." {
			return versionpkg.Unknown, false
		}
		return versionpkg.Version(candidate), true
	}
	return versionpkg.Unknown, false
}

func parseFabricLauncherBundledLoaderVersion(zipReader *zip.Reader) versionpkg.Version {
	data, ok, err := readArchiveEntry(zipReader, "fabric.mod.json")
	if err != nil || !ok {
		return versionpkg.Unknown
	}

	var metadata fileschema.FileFabricModIdentifier
	if err := json.Unmarshal(data, &metadata); err != nil {
		return versionpkg.Unknown
	}
	if metadata.ID != "fabricloader" || strings.TrimSpace(metadata.Version) == "" {
		return versionpkg.Unknown
	}

	return versionpkg.Version(metadata.Version)
}

func parseFabricLauncherSidecarGameVersion(
	s *scan,
	primaryFile *artifact,
) versionpkg.Version {
	sidecar, ok := s.Sibling(primaryFile, fabricVersionSidecarPath)
	if !ok || sidecar.IsDirectory() {
		return versionpkg.Unknown
	}
	data, err := sidecar.Read()
	if err != nil {
		return versionpkg.Unknown
	}
	spec, err := readVersionJSON(data)
	if err != nil {
		return versionpkg.Unknown
	}
	return spec.minecraftVersion()
}

// parseServerJarGameVersion reads the game version from the version.json of a
// server jar on disk. Legacy ids embed a build hash after " / "; the name and
// release_target fields carry the clean release id. Any problem yields
// VersionUnknown: this source is the last resort for launch shims with no
// embedded version evidence.
func parseServerJarGameVersion(file *artifact) versionpkg.Version {
	zipReader, err := file.Archive()
	if err != nil {
		return versionpkg.Unknown
	}
	data, ok, err := readArchiveEntry(zipReader, mojangVersionJSONEntry)
	if err != nil || !ok {
		return versionpkg.Unknown
	}
	spec, err := readVersionJSON(data)
	if err != nil || spec.installer {
		return versionpkg.Unknown
	}
	return spec.gameVersion()
}

// fabricLauncherServerJarPath returns the server jar that the launch shim at
// primaryPath boots. FabricServerLauncher reads serverJar from
// fabric-server-launcher.properties beside the shim and falls back to
// server.jar when the file or the entry is missing.
func fabricLauncherServerJarPath(
	primaryPath string,
	properties map[string]string,
) string {
	name := minecraftServerJarName
	if value := properties[fabricServerJarProperty]; value != "" {
		name = value
	}
	if filepath.IsAbs(name) {
		return filepath.Clean(name)
	}
	return filepath.Join(filepath.Dir(primaryPath), name)
}
