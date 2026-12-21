package upstream

import (
	"context"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/server"
	"github.com/mclucy/lucy/version"
)

// BuildRecognizer pairs a product's digest requirement with the upstream
// matcher for a single Minecraft version. A nil Match means the product does
// not support identification. A matcher reports false for an unknown digest.
type BuildRecognizer struct {
	Algorithm string
	Match     func(ctx context.Context, minecraft version.Version, digest string) (version.Version, bool, error)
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
