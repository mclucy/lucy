package upstream

import (
	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/server"
	"github.com/mclucy/lucy/version"
)

// BuildStability records the release status a provider exposes for a core build.
type BuildStability string

const (
	BuildStable     BuildStability = "stable"
	BuildPrerelease BuildStability = "prerelease"
	BuildUnknown    BuildStability = "unknown"
)

// ServerProductBuild is a concrete ProductVersion for server creation.
type ServerProductBuild struct {
	Version   version.Version
	Stability BuildStability
}

// ServerProductBuilds lists the published choices for one Minecraft release.
// Recommended is the stable choice. Default is the choice for an omitted
// ProductVersion and may be unstable. Each is empty when unavailable.
type ServerProductBuilds struct {
	// RequiresSelector distinguishes an empty catalog from vanilla Minecraft,
	// where the game release alone identifies the core.
	RequiresSelector bool
	// Builds lists selectable versions newest first, independent of Recommended and Default.
	Builds      []ServerProductBuild
	Recommended version.Version
	Default     version.Version
}

// ServerProductRequest describes a server product resolution request.
type ServerProductRequest struct {
	Minecraft      version.Version
	Product        server.Product
	ProductVersion version.Version
	Repository     string
	FilePattern    string
}

// ServerProductResolution records the artifact selected for a server product
// and the bootstrap inputs needed to run it.
type ServerProductResolution struct {
	Minecraft      version.Version
	Product        server.Product
	ProductVersion version.Version
	Artifact       catalog.Artifact
	Bootstrap      server.BootstrapMethod
	Inputs         []catalog.Artifact
	// JavaAdvisory is the Java major version Mojang's launcher ships for the
	// Minecraft version. Lucy treats it as an advisory minimum.
	JavaAdvisory int
}
