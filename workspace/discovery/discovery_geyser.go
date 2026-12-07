package discovery

import (
	"path/filepath"
	"regexp"
	"strings"

	versionpkg "github.com/mclucy/lucy/version"
)

const geyserStandaloneBootstrapClass = "org/geysermc/geyser/platform/standalone/GeyserStandaloneBootstrap.class"

var geyserStandaloneVersionPattern = regexp.MustCompile(
	`geyser-standalone-(\d+\.\d+\.\d+(?:-[a-zA-Z0-9.]+)?)\.jar`,
)

// discoverGeyser recognizes the standalone Geyser proxy jar. The embedded
// bootstrap class is a hard gate: a manifest alone is not enough.
func discoverGeyser(s *scan) ([]Installation, []Finding) {
	return discoverProductCandidates(s, inspectGeyserInstallation)
}

func inspectGeyserInstallation(p *probe) []Installation {
	manifest := p.manifest()
	if manifestMainValue(manifest, "main-class") !=
		"org.geysermc.geyser.platform.standalone.GeyserStandaloneBootstrap" {
		return nil
	}
	if !p.has(geyserStandaloneBootstrapClass) {
		return nil
	}

	version := versionpkg.Version(
		manifestMainValue(manifest, "implementation-version"),
	)
	if !concreteVersion(version) {
		version = parseGeyserStandaloneVersionFromPath(p.primary.Path())
	}
	return []Installation{
		NewInstallation(NewCoreIdentity("geyser", version), p.primary.Path()),
	}
}

func parseGeyserStandaloneVersionFromPath(filePath string) versionpkg.Version {
	match := geyserStandaloneVersionPattern.FindStringSubmatch(
		strings.ToLower(filepath.Base(filePath)),
	)
	if match == nil {
		return versionpkg.Unknown
	}
	return versionpkg.Version(match[1])
}
