package discovery

import (
	"archive/zip"
	"encoding/json/v2"
	"path/filepath"
	"strings"

	versionpkg "github.com/mclucy/lucy/version"
)

const (
	neoForgeLibraryRoot           = "libraries/net/neoforged/neoforge"
	neoForgePatchedServerRoot     = "libraries/net/neoforged/minecraft-server-patched"
	neoForgeVersionPropertiesPath = "net/neoforged/neoforge/common/version.properties"
	neoForgeModsTomlPath          = "META-INF/neoforge.mods.toml"
)

// discoverNeoForge recognizes installed NeoForge servers under the NeoForge
// Maven library directory. The installer only provisions the layout; the
// runtime identity and its members are proven from local archives and the
// generated argument sidecars. The universal jar is the entry point when no
// server jar is present; otherwise it is a runtime library.
func discoverNeoForge(s *scan) ([]Installation, []Finding) {
	if s == nil {
		return nil, nil
	}

	root := filepath.Join(s.root, filepath.FromSlash(neoForgeLibraryRoot))
	entries, err := s.ReadDir(root)
	if err != nil {
		return nil, nil
	}

	installations := make([]Installation, 0)
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		installation, ok := neoForgeInstallation(
			s,
			filepath.Join(root, entry.Name()),
		)
		if ok {
			installations = append(installations, installation)
		}
	}
	return installations, nil
}

func neoForgeInstallation(s *scan, versionDir string) (Installation, bool) {
	loaderVersion := versionpkg.Version(filepath.Base(versionDir))
	tupleGameVersion, _, ok := neoforgeVersionTuple(versionDir)
	if !ok {
		return Installation{}, false
	}

	universal, hasUniversal := artifactAt(
		s, versionDir,
		"neoforge-"+string(loaderVersion)+"-universal.jar",
	)
	server, hasServer := artifactAt(
		s, versionDir,
		"neoforge-"+string(loaderVersion)+"-server.jar",
	)
	unixArgs, hasUnixArgs := artifactAt(s, versionDir, "unix_args.txt")
	winArgs, hasWinArgs := artifactAt(s, versionDir, "win_args.txt")

	universalGameVersion, universalValid := versionpkg.Unknown, false
	if hasUniversal {
		universalGameVersion, universalValid = neoForgeUniversalEvidence(
			universal,
			loaderVersion,
		)
	}
	serverGameVersion, serverReadable := versionpkg.Unknown, false
	if hasServer {
		serverGameVersion, serverReadable = neoForgeServerEvidence(server)
	}
	patched, hasPatched := neoForgePatchedServerArtifact(s, loaderVersion)
	patchedGameVersion, patchedReadable := versionpkg.Unknown, false
	if hasPatched {
		patchedGameVersion, patchedReadable = neoForgeServerEvidence(patched)
	}

	gameVersion := tupleGameVersion
	switch {
	case universalValid && concreteVersion(universalGameVersion):
		gameVersion = universalGameVersion
	default:
		if candidate := neoForgeArgsGameVersion(
			s,
			versionDir,
			loaderVersion,
			hasUnixArgs,
			hasWinArgs,
		); concreteVersion(candidate) {
			gameVersion = candidate
		} else if candidate := neoForgeInstallerGameVersion(s, loaderVersion); concreteVersion(candidate) {
			gameVersion = candidate
		} else if concreteVersion(serverGameVersion) {
			gameVersion = serverGameVersion
		} else if concreteVersion(patchedGameVersion) {
			gameVersion = patchedGameVersion
		}
	}

	unixArgsValid := hasUnixArgs &&
		loaderArgsLaunchValid(unixArgs, loaderVersion, gameVersion)
	winArgsValid := hasWinArgs &&
		loaderArgsLaunchValid(winArgs, loaderVersion, gameVersion)
	serverRunnable := serverReadable && artifactHasLaunchMainClass(server) &&
		verifyNeoForgeServerArtifact(server, loaderVersion)
	universalRunnable := universalValid && artifactHasLaunchMainClass(universal)

	layout := chooseLoaderLayout(
		nil,
		false,
		unixArgs,
		winArgs,
		unixArgsValid,
		winArgsValid,
		universalValid || serverReadable || patchedReadable,
		server,
		serverRunnable,
		universal,
		universalRunnable,
	)
	if len(launchEntryPoints(layout)) == 0 {
		return Installation{}, false
	}

	installation := loaderInstallation(
		NewNeoForgeIdentity(loaderVersion, gameVersion),
		layout,
		[]loaderMember{
			{optional(universal, universalValid), RoleLibrary},
			{optional(server, serverReadable), RolePayload},
			{optional(patched, patchedReadable), RolePayload},
			{optional(unixArgs, hasUnixArgs && !unixArgsValid), RoleConfiguration},
			{optional(winArgs, hasWinArgs && !winArgsValid), RoleConfiguration},
		},
	)
	addMatchingMinecraftPayload(s, &installation, gameVersion)
	addMinecraftServerLibraryPayload(s, &installation, gameVersion)
	return installation, true
}

// neoForgePatchedServerArtifact resolves the patched Minecraft server jar
// that current NeoForge installers place under their own Maven coordinate.
func neoForgePatchedServerArtifact(
	s *scan,
	loaderVersion versionpkg.Version,
) (*artifact, bool) {
	version := string(loaderVersion)
	path := filepath.Join(
		s.root,
		filepath.FromSlash(neoForgePatchedServerRoot),
		version,
		"minecraft-server-patched-"+version+".jar",
	)
	file, ok := s.File(path)
	if !ok || file.IsDirectory() {
		return nil, false
	}
	return file, true
}

// verifyNeoForgeServerArtifact reports whether a server jar is positively a
// NeoForge artifact for this layout. A vanilla server jar placed in a
// Maven-shaped NeoForge directory must not become a NeoForge runtime merely
// because its name and Main-Class are present.
func verifyNeoForgeServerArtifact(
	file *artifact,
	loaderVersion versionpkg.Version,
) bool {
	_, valid := neoForgeArchiveEvidence(file, loaderVersion, false)
	return valid
}

// neoForgeUniversalEvidence validates a NeoForge universal jar and returns the
// Minecraft version the archive records locally, when it records one.
func neoForgeUniversalEvidence(
	file *artifact,
	loaderVersion versionpkg.Version,
) (versionpkg.Version, bool) {
	return neoForgeArchiveEvidence(file, loaderVersion, true)
}

// neoForgeArchiveEvidence reads the loader declaration a NeoForge archive
// carries. classpathProof accepts the loader classpath marker that only a
// universal jar carries.
func neoForgeArchiveEvidence(
	file *artifact,
	loaderVersion versionpkg.Version,
	classpathProof bool,
) (versionpkg.Version, bool) {
	archive, err := file.Archive()
	if err != nil {
		return versionpkg.Unknown, false
	}
	if installerArtifact(archive) {
		return versionpkg.Unknown, false
	}
	if data, ok, err := readArchiveEntry(
		archive,
		neoForgeVersionPropertiesPath,
	); err == nil && ok {
		properties := parseProperties(data)
		if versionpkg.Version(properties["neoforge_version"]) != loaderVersion {
			return versionpkg.Unknown, false
		}
		return neoForgeMinecraftVersion(properties["minecraft_version"]), true
	}
	if data, ok, err := readArchiveEntry(
		archive,
		neoForgeModsTomlPath,
	); err == nil && ok {
		if modVersion, found := parseTomlModVersion(data, "neoforge"); found {
			return versionpkg.Unknown, versionpkg.Version(modVersion) == loaderVersion
		}
	}
	if manifest, ok := readArchiveManifest(archive); ok &&
		manifestDeclaresSystemMod(manifest, "neoforge") {
		return versionpkg.Unknown, true
	}
	if classpathProof {
		return versionpkg.Unknown, verifyNeoForgeUniversalManifest(
			archive,
			loaderVersion,
		)
	}
	return versionpkg.Unknown, false
}

func neoForgeMinecraftVersion(value string) versionpkg.Version {
	candidate := versionpkg.Version(strings.TrimSpace(value))
	if concreteVersion(candidate) &&
		isMinecraftReleaseVersion(string(candidate)) {
		return candidate
	}
	return versionpkg.Unknown
}

// neoForgeServerEvidence validates a NeoForge server jar and reads the
// Minecraft version from its embedded version spec when present.
func neoForgeServerEvidence(
	file *artifact,
) (versionpkg.Version, bool) {
	archive, err := file.Archive()
	if err != nil {
		return versionpkg.Unknown, false
	}
	if installerArtifact(archive) {
		return versionpkg.Unknown, false
	}
	data, ok, err := readArchiveEntry(archive, mojangVersionJSONEntry)
	if err != nil || !ok {
		return versionpkg.Unknown, true
	}
	spec, err := readVersionJSON(data)
	if err != nil || spec.installer {
		return versionpkg.Unknown, true
	}
	gameVersion := spec.version()
	if !concreteVersion(gameVersion) ||
		!isMinecraftReleaseVersion(string(gameVersion)) {
		return versionpkg.Unknown, true
	}
	return gameVersion, true
}

// neoForgeArgsGameVersion reads the Minecraft version from the generated
// argument sidecar, which is authoritative for the installed layout.
func neoForgeArgsGameVersion(
	s *scan,
	versionDir string,
	loaderVersion versionpkg.Version,
	hasUnixArgs bool,
	hasWinArgs bool,
) versionpkg.Version {
	names := make([]string, 0, 2)
	if hasUnixArgs {
		names = append(names, "unix_args.txt")
	}
	if hasWinArgs {
		names = append(names, "win_args.txt")
	}
	for _, name := range names {
		file, ok := artifactAt(s, versionDir, name)
		if !ok {
			continue
		}
		data, err := file.Read()
		if err != nil {
			continue
		}
		argsLoader, argsGame := parseLoaderArgs(data)
		if concreteVersion(argsLoader) && argsLoader != loaderVersion {
			continue
		}
		if concreteVersion(argsGame) &&
			isMinecraftReleaseVersion(string(argsGame)) {
			return argsGame
		}
	}
	return versionpkg.Unknown
}

// neoForgeInstallerGameVersion reads the Minecraft version from the installer
// metadata kept beside the installed layout. The installer is provisioning
// metadata, not a runtime; its version spec still names the exact game
// release the loader targets.
func neoForgeInstallerGameVersion(
	s *scan,
	loaderVersion versionpkg.Version,
) versionpkg.Version {
	installerPath := filepath.Join(
		s.root,
		"neoforge-"+string(loaderVersion)+"-installer.jar",
	)
	installer, ok := s.File(installerPath)
	if !ok || installer.IsDirectory() {
		return versionpkg.Unknown
	}
	archive, err := installer.Archive()
	if err != nil {
		return versionpkg.Unknown
	}
	data, ok, err := readArchiveEntry(archive, "version.json")
	if err != nil || !ok {
		return versionpkg.Unknown
	}

	var spec struct {
		InheritsFrom string `json:"inheritsFrom"`
		Arguments    struct {
			Game []string `json:"game"`
		} `json:"arguments"`
	}
	if err := json.Unmarshal(data, &spec); err != nil {
		return versionpkg.Unknown
	}
	argsLoader, argsGame := parseLoaderArgs(
		[]byte(strings.Join(spec.Arguments.Game, " ")),
	)
	if concreteVersion(argsLoader) && argsLoader != loaderVersion {
		return versionpkg.Unknown
	}
	if concreteVersion(argsGame) &&
		isMinecraftReleaseVersion(string(argsGame)) {
		return argsGame
	}
	inherited := versionpkg.Version(strings.TrimSpace(spec.InheritsFrom))
	if concreteVersion(inherited) &&
		isMinecraftReleaseVersion(string(inherited)) {
		return inherited
	}
	return versionpkg.Unknown
}

// parseTomlModVersion returns the version declared by one [[mods]] block in a
// NeoForge mods TOML file.
func parseTomlModVersion(data []byte, modID string) (string, bool) {
	currentID := ""
	currentVersion := ""
	flush := func() (string, bool) {
		matched := currentID == modID && currentVersion != ""
		version := currentVersion
		currentID = ""
		currentVersion = ""
		return version, matched
	}

	for line := range strings.SplitSeq(string(data), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "[[") {
			if version, matched := flush(); matched {
				return version, true
			}
			continue
		}
		key, value, found := strings.Cut(trimmed, "=")
		if !found {
			continue
		}
		switch strings.TrimSpace(key) {
		case "modId":
			currentID = strings.Trim(strings.TrimSpace(value), `"'`)
		case "version":
			currentVersion = strings.Trim(strings.TrimSpace(value), `"'`)
		}
	}
	return flush()
}

// verifyNeoForgeUniversalManifest checks the two manifest markers NeoForge
// universal jars carry: the system-mod declaration and the loader classpath
// entry.
func verifyNeoForgeUniversalManifest(
	reader *zip.Reader,
	loaderVersion versionpkg.Version,
) bool {
	manifest, ok := readArchiveManifest(reader)
	if !ok {
		return false
	}
	if manifestDeclaresSystemMod(manifest, "neoforge") {
		return true
	}
	classpathEntry := "libraries/net/neoforged/neoforge/" +
		string(loaderVersion) + "/"
	for _, section := range manifest {
		if strings.Contains(section["class-path"], classpathEntry) {
			return true
		}
	}
	return false
}
