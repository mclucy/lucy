package discovery

import (
	"strings"

	versionpkg "github.com/mclucy/lucy/version"
)

// discoverCatServer recognizes CatServer hybrid jars and keeps the Minecraft
// version the manifest declares.
func discoverCatServer(s *scan) ([]Installation, []Finding) {
	return discoverProductCandidates(s, inspectCatServerInstallation)
}

func inspectCatServerInstallation(
	s *scan,
	primary *artifact,
) ([]Installation, error) {
	manifest, ok, err := readProductManifest(s, primary)
	if err != nil || !ok {
		return nil, err
	}
	if manifestMainValue(manifest, "implementation-title") != "CatServer" ||
		manifestMainValue(manifest, "main-class") !=
			"catserver.server.CatServerLaunch" {
		return nil, nil
	}

	version := versionpkg.Version(
		manifestMainValue(manifest, "implementation-version"),
	)
	gameVersion := versionpkg.Unknown
	if strings.Contains(string(version), "-") {
		gameVersion = minecraftVersionPrefix(
			string(version),
			"git-CatServer-",
		)
	}
	if !hasConcreteVersion(gameVersion) {
		return nil, nil
	}

	identity := NewHybridIdentity("catserver", version, gameVersion)
	installation := NewInstallation(identity, primary.Path())
	return []Installation{installation}, nil
}
