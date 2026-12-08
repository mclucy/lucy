package discovery

import (
	"archive/zip"
	"path/filepath"
	"regexp"
	"strings"

	versionpkg "github.com/mclucy/lucy/version"
)

var forgeRuntimeVersionDirPattern = regexp.MustCompile(
	`^(\d+\.\d+(?:\.\d+)?)-(\d+(?:\.\d+)+)$`,
)

var forgeJarNameVersionPattern = regexp.MustCompile(
	`^forge-(\d+\.\d+(?:\.\d+)?)-(\d+(?:\.\d+)+)(?:-[a-z]+)?\.jar$`,
)

// LaunchLayout is the proven way an installed Forge-family server starts.
//
//sumtype:decl
type LaunchLayout interface{ isLaunchLayout() }

// shimLaunch boots through a bootstrap shim jar and optional validated
// generated arguments.
type shimLaunch struct {
	shim *artifact
	args []*artifact
}

// generatedArgsLaunch boots through validated generated argument sidecars.
type generatedArgsLaunch struct{ args []*artifact }

// runnableServerLaunch boots a server jar directly.
type runnableServerLaunch struct{ server *artifact }

// universalLegacyLaunch boots a legacy universal jar directly.
type universalLegacyLaunch struct{ universal *artifact }

// noLaunch is a layout with no launch target.
type noLaunch struct{}

func (shimLaunch) isLaunchLayout()            {}
func (generatedArgsLaunch) isLaunchLayout()   {}
func (runnableServerLaunch) isLaunchLayout()  {}
func (universalLegacyLaunch) isLaunchLayout() {}
func (noLaunch) isLaunchLayout()              {}

// launchEntryPoints lists the entry-point artifacts of a layout in launch
// order.
func launchEntryPoints(layout LaunchLayout) []*artifact {
	switch typed := layout.(type) {
	case shimLaunch:
		return append([]*artifact{typed.shim}, typed.args...)
	case generatedArgsLaunch:
		return typed.args
	case runnableServerLaunch:
		return []*artifact{typed.server}
	case universalLegacyLaunch:
		return []*artifact{typed.universal}
	case noLaunch:
		return nil
	}
	return nil
}

// forgeLaunchArgs keeps the generated argument sidecars that validate as
// launch targets.
func forgeLaunchArgs(
	unixArgs *artifact,
	winArgs *artifact,
	unixValid bool,
	winValid bool,
) []*artifact {
	args := make([]*artifact, 0, 2)
	if unixValid {
		args = append(args, unixArgs)
	}
	if winValid {
		args = append(args, winArgs)
	}
	return args
}

// loaderMember is one optional member a proven loader layout claims.
type loaderMember struct {
	file *artifact
	role FileRole
}

// loaderInstallation builds one installation from a launch proof. Entry points
// come from the layout; every other member keeps its role unless the layout
// already launches it.
func loaderInstallation(
	identity Identity,
	layout LaunchLayout,
	members []loaderMember,
) Installation {
	entries := launchEntryPoints(layout)
	installation := NewInstallation(identity, entries[0].Path())
	for _, entry := range entries[1:] {
		installation.AddFile(entry.Path(), RoleEntryPoint)
	}
	for _, member := range members {
		if member.file == nil || containsArtifact(entries, member.file) {
			continue
		}
		installation.AddFile(member.file.Path(), member.role)
	}
	return installation
}

// chooseLoaderLayout applies the shared launch precedence: a complete shim,
// then validated generated arguments, then a runnable server jar, then a
// legacy universal jar with its own launch class.
func chooseLoaderLayout(
	shim *artifact,
	shimValid bool,
	unixArgs *artifact,
	winArgs *artifact,
	unixValid bool,
	winValid bool,
	complete bool,
	server *artifact,
	serverRunnable bool,
	universal *artifact,
	universalRunnable bool,
) LaunchLayout {
	switch {
	case shimValid && complete:
		return shimLaunch{
			shim: shim,
			args: forgeLaunchArgs(unixArgs, winArgs, unixValid, winValid),
		}
	case (unixValid || winValid) && complete:
		return generatedArgsLaunch{
			args: forgeLaunchArgs(unixArgs, winArgs, unixValid, winValid),
		}
	case serverRunnable:
		return runnableServerLaunch{server: server}
	case universalRunnable:
		return universalLegacyLaunch{universal: universal}
	}
	return noLaunch{}
}

// parseForgeManifest reads the Forge and Minecraft versions from the
// per-section attributes of a Forge universal jar manifest.
func parseForgeManifest(
	zipReader *zip.Reader,
) (forgeVersion versionpkg.Version, gameVersion versionpkg.Version) {
	forgeVersion = versionpkg.Unknown
	gameVersion = versionpkg.Unknown
	manifest, ok := readArchiveManifest(zipReader)
	if !ok {
		return versionpkg.Unknown, versionpkg.Unknown
	}

	mainVersion := versionpkg.Version(
		manifestMainValue(manifest, "implementation-version"),
	)
	hasForgeSection := false
	for _, section := range manifest {
		if strings.EqualFold(
			section["implementation-title"],
			"net.minecraftforge",
		) {
			hasForgeSection = true
			if value := section["implementation-version"]; value != "" {
				forgeVersion = versionpkg.Version(value)
			}
		}
		if strings.EqualFold(section["specification-title"], "Minecraft") {
			if value := section["specification-version"]; isMinecraftReleaseVersion(
				value,
			) {
				gameVersion = versionpkg.Version(value)
			}
		}
	}
	if hasForgeSection && forgeVersion == versionpkg.Unknown &&
		mainVersion != versionpkg.Unknown {
		forgeVersion = mainVersion
	}
	if gameVersion != versionpkg.Unknown {
		return forgeVersion, gameVersion
	}

	// Without a Minecraft specification section, a manifest may still repeat
	// the game version. Skip the loader's own specification, which shares the
	// Forge version prefix.
	for _, section := range manifest {
		value := section["specification-version"]
		if !isMinecraftReleaseVersion(value) {
			continue
		}
		candidate := versionpkg.Version(value)
		if !versionSharesPrefix(candidate, forgeVersion) {
			gameVersion = candidate
		}
	}
	return forgeVersion, gameVersion
}

func parseForgeVersionTupleFromPath(
	filePath string,
) (gameVersion versionpkg.Version, forgeVersion versionpkg.Version, ok bool) {
	parts := strings.Split(filepath.ToSlash(filePath), "/")
	for i := 0; i < len(parts)-1; i++ {
		if parts[i] != "forge" {
			continue
		}
		match := forgeRuntimeVersionDirPattern.FindStringSubmatch(parts[i+1])
		if match == nil {
			continue
		}
		return versionpkg.Version(match[1]), versionpkg.Version(match[2]), true
	}
	if match := forgeJarNameVersionPattern.FindStringSubmatch(filepath.Base(filePath)); match != nil {
		return versionpkg.Version(match[1]), versionpkg.Version(match[2]), true
	}
	return versionpkg.Unknown, versionpkg.Unknown, false
}

// versionSharesPrefix reports whether candidate is the loader version or one
// of its prefixes. Forge manifests repeat the loader specification version,
// which must not be mistaken for a Minecraft release id.
func versionSharesPrefix(candidate versionpkg.Version, loader versionpkg.Version) bool {
	if candidate == "" || loader == "" {
		return false
	}
	return candidate == loader ||
		strings.HasPrefix(string(loader), string(candidate)+".")
}

// parseLoaderArgs extracts the loader and Minecraft versions from the
// generated Forge/NeoForge argument sidecar. Both `--fml.forgeVersion` and
// `--fml.neoForgeVersion` are accepted because the installer uses the same
// argument shape for both products.
func parseLoaderArgs(data []byte) (
	loaderVersion versionpkg.Version,
	gameVersion versionpkg.Version,
) {
	loaderVersion = versionpkg.Unknown
	gameVersion = versionpkg.Unknown
	for line := range strings.SplitSeq(string(data), "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		for i := 0; i+1 < len(fields); i++ {
			switch fields[i] {
			case "--fml.forgeVersion", "--fml.neoForgeVersion":
				loaderVersion = versionpkg.Version(fields[i+1])
			case "--fml.mcVersion":
				gameVersion = versionpkg.Version(fields[i+1])
			}
		}
	}
	return loaderVersion, gameVersion
}

// parseLaunchTarget returns the value of --launchTarget in a generated loader
// argument sidecar. Server layouts name a server target; the client installer
// spec names a client target.
func parseLaunchTarget(data []byte) string {
	for line := range strings.SplitSeq(string(data), "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		for i := 0; i+1 < len(fields); i++ {
			if fields[i] == "--launchTarget" {
				return fields[i+1]
			}
		}
	}
	return ""
}
