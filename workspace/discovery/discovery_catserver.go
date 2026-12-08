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

func inspectCatServerInstallation(p *probe) []Installation {
	manifest := p.manifest()
	if manifestMainValue(manifest, "implementation-title") != "CatServer" ||
		manifestMainValue(manifest, "main-class") !=
			"catserver.server.CatServerLaunch" {
		return nil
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
	if !concreteVersion(gameVersion) {
		return nil
	}
	return []Installation{
		NewInstallation(
			NewHybridIdentity("catserver", version, gameVersion),
			p.primary.Path(),
		),
	}
}
