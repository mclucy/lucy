package discovery

import (
	"path/filepath"
	"regexp"
	"strings"

	"github.com/mclucy/lucy/catalog"
	versionpkg "github.com/mclucy/lucy/version"
)

var (
	spongeVanillaVersionPattern = regexp.MustCompile(
		`^(\d+\.\d+(?:\.\d+)?)-(\d+(?:\.\d+)+)$`,
	)
	spongeHybridVersionPattern = regexp.MustCompile(
		`^(\d+\.\d+(?:\.\d+)?)-(\d+(?:\.\d+)+)-(\d+(?:\.\d+)+)$`,
	)
	spongeUniversalJarPattern = regexp.MustCompile(
		`(?i)^sponge(?:vanilla|forge|neo)-.+\.jar$`,
	)
)

type spongeFlavor int

const (
	spongeFlavorUnknown spongeFlavor = iota
	spongeFlavorVanilla
	spongeFlavorForge
	spongeFlavorNeo
)

// discoverSponge recognizes SpongeVanilla/SpongeForge/SpongeNeo universal
// jars. The specification title decides the flavor; the implementation title
// only fills in when no specification title is present.
func discoverSponge(s *scan) ([]Installation, []Finding) {
	return discoverProductCandidates(s, inspectSpongeInstallation)
}

func inspectSpongeInstallation(p *probe) []Installation {
	if !spongeUniversalJarPattern.MatchString(
		strings.ToLower(filepath.Base(p.primary.Path())),
	) {
		return nil
	}
	signals := parseSpongeManifest(p.manifest())
	if !signals.valid() {
		return nil
	}
	return []Installation{
		NewInstallation(buildSpongeIdentity(signals), p.primary.Path()),
	}
}

type spongeManifestSignals struct {
	title         string
	vendor        string
	version       string
	flavor        spongeFlavor
	gameVersion   versionpkg.Version
	loaderVersion versionpkg.Version
	spongeVersion versionpkg.Version
}

func (s spongeManifestSignals) valid() bool {
	if !strings.EqualFold(strings.TrimSpace(s.vendor), "SpongePowered") {
		return false
	}
	if s.flavor == spongeFlavorUnknown {
		return false
	}
	if !concreteVersion(s.gameVersion) {
		return false
	}
	if !concreteVersion(s.spongeVersion) {
		return false
	}
	if s.flavor != spongeFlavorVanilla && !concreteVersion(s.loaderVersion) {
		return false
	}

	return true
}

func parseSpongeManifest(
	manifest []map[string]string,
) spongeManifestSignals {
	signals := spongeManifestSignals{
		title:  manifestMainValue(manifest, "specification-title"),
		vendor: manifestMainValue(manifest, "specification-vendor"),
	}
	if signals.title == "" {
		signals.title = manifestMainValue(manifest, "implementation-title")
	}
	if signals.vendor == "" {
		signals.vendor = manifestMainValue(manifest, "implementation-vendor")
	}
	signals.version = manifestMainValue(manifest, "implementation-version")

	signals.flavor, signals.gameVersion, signals.loaderVersion, signals.spongeVersion = parseSpongeImplementationVersion(
		signals.title,
		signals.version,
	)

	return signals
}

func parseSpongeImplementationVersion(
	title string,
	version string,
) (
	flavor spongeFlavor,
	gameVersion versionpkg.Version,
	loaderVersion versionpkg.Version,
	spongeVersion versionpkg.Version,
) {
	version = strings.TrimSpace(version)
	switch strings.TrimSpace(title) {
	case "SpongeVanilla":
		match := spongeVanillaVersionPattern.FindStringSubmatch(version)
		if match == nil {
			return spongeFlavorUnknown, versionpkg.Unknown, versionpkg.Unknown, versionpkg.Unknown
		}
		return spongeFlavorVanilla,
			versionpkg.Version(match[1]),
			versionpkg.Unknown,
			versionpkg.Version(match[2])
	case "SpongeForge":
		match := spongeHybridVersionPattern.FindStringSubmatch(version)
		if match == nil {
			return spongeFlavorUnknown, versionpkg.Unknown, versionpkg.Unknown, versionpkg.Unknown
		}
		return spongeFlavorForge,
			versionpkg.Version(match[1]),
			versionpkg.Version(match[2]),
			versionpkg.Version(match[3])
	case "SpongeNeo":
		match := spongeHybridVersionPattern.FindStringSubmatch(version)
		if match == nil {
			return spongeFlavorUnknown, versionpkg.Unknown, versionpkg.Unknown, versionpkg.Unknown
		}
		return spongeFlavorNeo,
			versionpkg.Version(match[1]),
			versionpkg.Version(match[2]),
			versionpkg.Version(match[3])
	default:
		return spongeFlavorUnknown, versionpkg.Unknown, versionpkg.Unknown, versionpkg.Unknown
	}
}

func buildSpongeIdentity(signals spongeManifestSignals) Identity {
	primaryName := "spongevanilla"
	loaders := make([]catalog.VersionedRef, 0, 1)
	switch signals.flavor {
	case spongeFlavorForge:
		primaryName = "spongeforge"
		loaders = append(loaders, catalog.VersionedRef{
			Ecosystem: catalog.EcosystemForge,
			Name:      "forge",
			Version:   signals.loaderVersion,
		})
	case spongeFlavorNeo:
		primaryName = "spongeneo"
		loaders = append(loaders, catalog.VersionedRef{
			Ecosystem: catalog.EcosystemNeoForge,
			Name:      "neoforge",
			Version:   signals.loaderVersion,
		})
	case spongeFlavorUnknown, spongeFlavorVanilla:
	}
	return NewHybridIdentity(
		primaryName,
		signals.spongeVersion,
		signals.gameVersion,
		loaders...,
	)
}
