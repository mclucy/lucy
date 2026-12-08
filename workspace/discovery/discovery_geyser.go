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

// Sources:
// - https://geysermc.org/wiki/geyser/setup/self/standalone
// - https://geysermc.org/wiki/geyser/setup/self/proxy-servers
// - https://geysermc.org/wiki/geyser/faq/
func inspectGeyserInstallation(
	s *scan,
	primary *artifact,
) ([]Installation, error) {
	manifest, ok, err := readProductManifest(s, primary)
	if err != nil || !ok {
		return nil, err
	}
	if manifestMainValue(manifest, "main-class") !=
		"org.geysermc.geyser.platform.standalone.GeyserStandaloneBootstrap" {
		return nil, nil
	}

	hasStandaloneBootstrap, err := productEntryExists(
		s,
		primary,
		geyserStandaloneBootstrapClass,
	)
	if err != nil {
		return nil, err
	}
	if !hasStandaloneBootstrap {
		return nil, nil
	}

	version := versionpkg.Version(
		manifestMainValue(manifest, "implementation-version"),
	)
	if !hasConcreteVersion(version) {
		version = parseGeyserStandaloneVersionFromPath(primary.Path())
	}

	identity := NewCoreIdentity("geyser", version)
	installation := NewInstallation(identity, primary.Path())
	return []Installation{installation}, nil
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
