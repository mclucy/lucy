package hangar

import (
	"strings"

	"github.com/mclucy/lucy/catalog"
)

// Hangar identifies plugin platforms by these names in both the downloads map
// and the platformDependencies map. Waterfall is the BungeeCord-compatible
// proxy platform; Velocity is a separate proxy API. Hangar hosts no Fabric,
// Forge, NeoForge, or vanilla artifacts.
const (
	hangarPlatformPaper     = "PAPER"
	hangarPlatformWaterfall = "WATERFALL"
	hangarPlatformVelocity  = "VELOCITY"
)

// hangarPreferredPlatforms orders platforms for a request that names none.
var hangarPreferredPlatforms = []string{
	hangarPlatformPaper,
	hangarPlatformWaterfall,
	hangarPlatformVelocity,
}

// hangarPlatformsByEcosystem maps a package ecosystem to the Hangar platforms
// that host it, in preference order. An absent ecosystem is not served.
var hangarPlatformsByEcosystem = map[catalog.Ecosystem][]string{
	catalog.EcosystemUnspecified: nil,
	catalog.EcosystemPaper:       {hangarPlatformPaper},
	catalog.EcosystemBukkit:      {hangarPlatformPaper},
	catalog.EcosystemBungeeCord:  {hangarPlatformWaterfall},
	catalog.EcosystemVelocity:    {hangarPlatformVelocity},
}

// hangarPlatformKeysFor maps a package ecosystem to Hangar platform identifiers
// in preference order. An empty slice with supported true means the request
// named no platform; supported false means Hangar cannot serve the ecosystem.
func hangarPlatformKeysFor(
	ecosystem catalog.Ecosystem,
) ([]string, bool) {
	normalized := catalog.Ecosystem(
		strings.ToLower(strings.TrimSpace(string(ecosystem))),
	)
	platforms, supported := hangarPlatformsByEcosystem[normalized]
	return platforms, supported
}

// hangarPlatformTracksMinecraft reports whether the platform's dependency list
// enumerates Minecraft versions. Velocity lists Velocity API versions instead.
func hangarPlatformTracksMinecraft(platformKey string) bool {
	switch strings.ToUpper(platformKey) {
	case hangarPlatformPaper, hangarPlatformWaterfall:
		return true
	}
	return false
}

// downloadForPlatformKey returns the platform's download only when it carries
// a usable URL and filename.
func (v *hangarVersion) downloadForPlatformKey(
	platformKey string,
) (hangarDownload, bool) {
	for key, download := range v.Downloads {
		if !strings.EqualFold(key, platformKey) {
			continue
		}
		if download.URL() == "" || download.metadataFilename() == "" {
			return hangarDownload{}, false
		}
		return download, true
	}
	return hangarDownload{}, false
}
