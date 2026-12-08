package discovery

import (
	"path/filepath"
	"strings"

	versionpkg "github.com/mclucy/lucy/version"
)

const forgeLibraryRoot = "libraries/net/minecraftforge/forge"

// forgeArtifactKind is the Maven-style role a Forge artifact filename names.
type forgeArtifactKind uint8

const (
	forgeKindNone forgeArtifactKind = iota
	forgeKindServer
	forgeKindUniversal
	forgeKindShim
)

func (k forgeArtifactKind) suffix() string {
	switch k {
	case forgeKindServer:
		return "-server.jar"
	case forgeKindUniversal:
		return "-universal.jar"
	case forgeKindShim:
		return "-shim.jar"
	case forgeKindNone:
		return ""
	}
	return ""
}

// discoverForge recognizes installed Forge servers under the Forge Maven
// library directory. One directory holds at most one Forge installation:
// modern layouts keep the runtime in a universal library and launch it
// through a generated argument file or a bootstrap shim; legacy layouts use
// the universal jar directly. The installer jar itself is a provisioning
// tool and is never a runtime.
func discoverForge(s *scan) ([]Installation, []Finding) {
	if s == nil {
		return nil, nil
	}

	root := filepath.Join(s.root, filepath.FromSlash(forgeLibraryRoot))
	installations := make([]Installation, 0)
	if entries, err := s.ReadDir(root); err == nil {
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			installation, ok := forgeInstallation(
				s,
				filepath.Join(root, entry.Name()),
			)
			if ok {
				installations = append(installations, installation)
			}
		}
	}
	installations = append(
		installations,
		discoverRootForgeInstallations(s)...,
	)
	return installations, nil
}

// discoverRootForgeInstallations recognizes standalone Forge launchers kept
// directly in the server directory. These are the legacy universal and server
// jars that predate the Maven-shaped installed layout. Installers and shims
// are provisioning/launch fragments, not standalone installations.
func discoverRootForgeInstallations(s *scan) []Installation {
	installations := make([]Installation, 0)
	for _, file := range s.RootFiles() {
		if file.IsDirectory() || !isJarArtifact(file) {
			continue
		}
		installation, ok := rootForgeInstallation(s, file)
		if ok {
			installations = append(installations, installation)
		}
	}
	return installations
}

func rootForgeInstallation(
	s *scan,
	file *artifact,
) (Installation, bool) {
	archive, err := file.Archive()
	if err != nil {
		return Installation{}, false
	}
	if verifyForgeShimArtifact(file) || installerArtifact(archive) {
		return Installation{}, false
	}

	manifestForge, manifestGame := parseForgeManifest(archive)
	tupleGame, tupleForge, _ := parseForgeVersionTupleFromPath(file.Path())

	unixArgs, hasUnixArgs := s.Sibling(file, "unix_args.txt")
	winArgs, hasWinArgs := s.Sibling(file, "win_args.txt")
	argsLoader, argsGame := versionpkg.Unknown, versionpkg.Unknown
	if hasUnixArgs {
		if data, err := unixArgs.Read(); err == nil {
			argsLoader, argsGame = parseLoaderArgs(data)
		}
	}
	if !concreteVersion(argsGame) && hasWinArgs {
		if data, err := winArgs.Read(); err == nil {
			argsLoader, argsGame = parseLoaderArgs(data)
		}
	}

	gameVersion := firstConcreteVersion(manifestGame, tupleGame, argsGame)
	forgeVersion := firstConcreteVersion(manifestForge, tupleForge, argsLoader)
	if !concreteVersion(gameVersion) || !concreteVersion(forgeVersion) {
		return Installation{}, false
	}

	unixArgsValid := hasUnixArgs &&
		loaderArgsLaunchValid(unixArgs, forgeVersion, gameVersion)
	winArgsValid := hasWinArgs &&
		loaderArgsLaunchValid(winArgs, forgeVersion, gameVersion)

	base := filepath.Base(file.Path())
	kind := forgeKindFromName(base)
	universalSibling, hasUniversalSibling := forgeRootSibling(
		s,
		file,
		base,
		forgeKindUniversal,
	)
	serverSibling, hasServerSibling := forgeRootSibling(
		s,
		file,
		base,
		forgeKindServer,
	)
	shim, hasShim := forgeRootSibling(s, file, base, forgeKindShim)

	universalValid := kind == forgeKindUniversal &&
		verifyForgeArtifact(file, forgeVersion, gameVersion)
	if !universalValid && hasUniversalSibling {
		universalValid = verifyForgeArtifact(
			universalSibling,
			forgeVersion,
			gameVersion,
		)
	}
	serverReadable := (kind == forgeKindServer && artifactReadable(file)) ||
		(hasServerSibling && artifactReadable(serverSibling))
	fileReadable := artifactReadable(file)
	shimValid := hasShim && verifyForgeShimArtifact(shim)
	runnable := artifactHasLaunchMainClass(file)
	manifestMatches := concreteVersion(manifestForge) &&
		manifestForge == forgeVersion &&
		(!concreteVersion(manifestGame) || manifestGame == gameVersion)
	productContent := manifestMatches || forgeProductContent(archive)

	bootable := runnable && productContent
	universalRunnable := bootable && kind == forgeKindUniversal
	serverRunnable := bootable && kind != forgeKindUniversal
	layout := chooseLoaderLayout(
		shim,
		shimValid,
		unixArgs,
		winArgs,
		unixArgsValid,
		winArgsValid,
		universalValid || serverReadable || fileReadable,
		file,
		serverRunnable,
		file,
		universalRunnable,
	)
	if len(launchEntryPoints(layout)) == 0 {
		return Installation{}, false
	}

	universalArtifact := universalSibling
	if kind == forgeKindUniversal {
		universalArtifact = file
	}
	serverArtifact := serverSibling
	if kind == forgeKindServer {
		serverArtifact = file
	}
	members := []loaderMember{
		{optional(universalArtifact, universalValid), RoleLibrary},
		{optional(serverArtifact, serverReadable), RolePayload},
		{optional(file, kind == forgeKindNone && fileReadable), RolePayload},
		{optional(unixArgs, hasUnixArgs && !unixArgsValid), RoleConfiguration},
		{optional(winArgs, hasWinArgs && !winArgsValid), RoleConfiguration},
	}
	installation := loaderInstallation(
		NewForgeIdentity(forgeVersion, gameVersion),
		layout,
		members,
	)
	if shimValid {
		addForgeClassPathFiles(s, &installation, shim, versionpkg.Unknown, false)
	}
	addForgeClassPathFiles(s, &installation, file, gameVersion, true)
	addMatchingMinecraftPayload(s, &installation, gameVersion)
	addMinecraftServerLibraryPayload(s, &installation, gameVersion)
	return installation, true
}

func forgeRootSibling(
	s *scan,
	file *artifact,
	base string,
	kind forgeArtifactKind,
) (*artifact, bool) {
	prefix := forgeArtifactNamePrefix(base)
	if prefix == "" {
		return nil, false
	}
	sibling, ok := s.Sibling(file, prefix+kind.suffix())
	if !ok || sibling.IsDirectory() {
		return nil, false
	}
	return sibling, true
}

func forgeArtifactNamePrefix(base string) string {
	for _, kind := range [...]forgeArtifactKind{
		forgeKindServer,
		forgeKindUniversal,
		forgeKindShim,
	} {
		if strings.HasSuffix(base, kind.suffix()) {
			return strings.TrimSuffix(base, kind.suffix())
		}
	}
	return ""
}

func forgeKindFromName(base string) forgeArtifactKind {
	for _, kind := range [...]forgeArtifactKind{
		forgeKindServer,
		forgeKindUniversal,
		forgeKindShim,
	} {
		if strings.HasSuffix(base, kind.suffix()) {
			return kind
		}
	}
	return forgeKindNone
}

func firstConcreteVersion(values ...versionpkg.Version) versionpkg.Version {
	for _, value := range values {
		if concreteVersion(value) {
			return value
		}
	}
	return versionpkg.Unknown
}

func forgeInstallation(s *scan, versionDir string) (Installation, bool) {
	version := filepath.Base(versionDir)
	match := forgeRuntimeVersionDirPattern.FindStringSubmatch(version)
	if match == nil {
		return Installation{}, false
	}
	gameVersion := versionpkg.Version(match[1])
	forgeVersion := versionpkg.Version(match[2])

	universal, hasUniversal := artifactAt(
		s,
		versionDir,
		"forge-"+version+"-universal.jar",
	)
	server, hasServer := artifactAt(
		s,
		versionDir,
		"forge-"+version+"-server.jar",
	)
	shim, hasShim := artifactAt(
		s,
		versionDir,
		"forge-"+version+"-shim.jar",
	)
	unixArgs, hasUnixArgs := artifactAt(s, versionDir, "unix_args.txt")
	winArgs, hasWinArgs := artifactAt(s, versionDir, "win_args.txt")

	shimValid := hasShim && verifyForgeShimArtifact(shim)
	serverReadable := hasServer && artifactReadable(server)
	universalValid := hasUniversal &&
		verifyForgeArtifact(universal, forgeVersion, gameVersion)
	unixArgsValid := hasUnixArgs &&
		loaderArgsLaunchValid(unixArgs, forgeVersion, gameVersion)
	winArgsValid := hasWinArgs &&
		loaderArgsLaunchValid(winArgs, forgeVersion, gameVersion)
	serverRunnable := serverReadable && artifactHasLaunchMainClass(server) &&
		verifyForgeArtifact(server, forgeVersion, gameVersion)
	universalRunnable := universalValid && artifactHasLaunchMainClass(universal)

	layout := chooseLoaderLayout(
		shim,
		shimValid,
		unixArgs,
		winArgs,
		unixArgsValid,
		winArgsValid,
		universalValid || serverReadable,
		server,
		serverRunnable,
		universal,
		universalRunnable,
	)
	if len(launchEntryPoints(layout)) == 0 {
		// An installer, a library-only universal, or a bare argument file
		// is not a runnable layout.
		return Installation{}, false
	}

	members := []loaderMember{
		{optional(universal, universalValid), RoleLibrary},
		{optional(server, serverReadable), RolePayload},
		{optional(unixArgs, hasUnixArgs && !unixArgsValid), RoleConfiguration},
		{optional(winArgs, hasWinArgs && !winArgsValid), RoleConfiguration},
	}
	installation := loaderInstallation(
		NewForgeIdentity(forgeVersion, gameVersion),
		layout,
		members,
	)
	if shimValid {
		addForgeClassPathFiles(s, &installation, shim, versionpkg.Unknown, false)
	}
	addMatchingMinecraftPayload(s, &installation, gameVersion)
	addMinecraftServerLibraryPayload(s, &installation, gameVersion)
	return installation, true
}

func containsArtifact(artifacts []*artifact, target *artifact) bool {
	for _, artifact := range artifacts {
		if artifact == target {
			return true
		}
	}
	return false
}

// addForgeClassPathFiles claims the local files a Forge manifest names. Forge
// writes entries relative to the server root, so the root is tried first.
// payload makes a Minecraft server jar entry a payload instead of a library.
func addForgeClassPathFiles(
	s *scan,
	installation *Installation,
	jar *artifact,
	gameVersion versionpkg.Version,
	payload bool,
) {
	for _, entry := range parseArchiveClassPathFromArtifact(jar) {
		entry = strings.Trim(strings.TrimSpace(entry), `"`)
		if entry == "" || strings.Contains(entry, "://") ||
			strings.HasPrefix(entry, "file:") {
			continue
		}
		path := filepath.FromSlash(entry)
		candidates := []string{filepath.Join(s.root, path)}
		if filepath.IsAbs(path) {
			candidates = []string{path}
		} else {
			candidates = append(
				candidates,
				filepath.Join(filepath.Dir(jar.Path()), path),
			)
		}
		for _, candidate := range candidates {
			file, ok := s.File(candidate)
			if !ok || file.IsDirectory() {
				continue
			}
			role := RoleLibrary
			if base := strings.ToLower(filepath.Base(file.Path())); payload &&
				(strings.Contains(base, "minecraft_server") ||
					strings.HasPrefix(base, "server-") &&
						strings.HasSuffix(base, ".jar")) {
				if recorded := parseServerJarGameVersion(file); recorded == versionpkg.Unknown ||
					recorded == gameVersion {
					role = RolePayload
				}
			}
			installation.AddFile(file.Path(), role)
			break
		}
	}
}

// artifactAt resolves one named member of a layout directory.
func artifactAt(s *scan, dir string, name string) (*artifact, bool) {
	file, ok := s.File(filepath.Join(dir, name))
	if !ok || file.IsDirectory() {
		return nil, false
	}
	return file, true
}

// artifactReadable reports whether the artifact is a readable archive.
func artifactReadable(file *artifact) bool {
	_, err := file.Archive()
	return err == nil
}

// optional returns file only when proven, so a claim list can carry every
// candidate in one pass.
func optional(file *artifact, proven bool) *artifact {
	if !proven {
		return nil
	}
	return file
}

func parseArchiveClassPathFromArtifact(file *artifact) []string {
	archive, err := file.Archive()
	if err != nil {
		return nil
	}
	return archiveClassPath(archive)
}
