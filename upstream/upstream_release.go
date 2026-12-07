package upstream

import (
	"slices"

	"github.com/mclucy/lucy/catalog"
)

// Side is a project's support label for one side of a Minecraft installation.
// Providers report it when they publish one; SideUnknown means no answer.
type Side uint8

const (
	SideUnknown Side = iota
	SideRequired
	SideOptional
	SideUnsupported
)

// ProjectServerSide is a provider's answer about one project.
type ProjectServerSide struct {
	ServerSide Side
	ClientSide Side
	Title      string
}

// IsClientOnly reports whether the project stays off a dedicated server.
func (p ProjectServerSide) IsClientOnly() bool {
	return clientOnly(p.ServerSide, p.ClientSide)
}

// clientOnly reports whether side labels keep a project off a dedicated
// server. A server-unsupported project is client-only. So is a client-required
// project that is merely server-optional: a dedicated server has no use for it.
// A project that is optional on both sides is a shared library.
func clientOnly(server, client Side) bool {
	return server == SideUnsupported ||
		(server == SideOptional && client == SideRequired)
}

// Release is one published artifact as its provider records it. Ref names the
// project and version; Candidate describes the same file for resolution.
// Compatibility labels are advisory: installed bytes prove the server holds the
// artifact, so a release whose labels miss the target stays installable.
type Release struct {
	Ref               catalog.VersionedRef
	Candidate         Candidate
	MinecraftVersions []string
	Loaders           []string
	ServerSide        Side
	ClientSide        Side
}

// ClientOnly reports whether the release belongs on a dedicated server.
func (r Release) ClientOnly() bool {
	return clientOnly(r.ServerSide, r.ClientSide)
}

// Supports reports whether the release labels itself for minecraft and loader.
// An empty minecraft or unspecified loader asks nothing. Labels that name no
// ecosystem this build models answer nothing either.
func (r Release) Supports(minecraft string, loader catalog.Ecosystem) bool {
	if minecraft != "" && len(r.MinecraftVersions) > 0 &&
		!slices.Contains(r.MinecraftVersions, minecraft) {
		return false
	}
	return r.SupportsLoader(loader)
}

// SupportsLoader reports whether the release names a loader that loader runs.
// An unspecified loader asks nothing. Labels that name no modeled ecosystem
// answer nothing either.
func (r Release) SupportsLoader(loader catalog.Ecosystem) bool {
	if loader == catalog.EcosystemUnspecified {
		return true
	}
	recognized := false
	for _, label := range r.Loaders {
		ecosystem := catalog.Ecosystem(label)
		if !knownEcosystem(ecosystem) {
			continue
		}
		recognized = true
		if loader.Satisfy(ecosystem) {
			return true
		}
	}
	return !recognized
}

func knownEcosystem(ecosystem catalog.Ecosystem) bool {
	switch ecosystem {
	case catalog.EcosystemFabric,
		catalog.EcosystemQuilt,
		catalog.EcosystemForge,
		catalog.EcosystemNeoForge,
		catalog.EcosystemBukkit,
		catalog.EcosystemPaper,
		catalog.EcosystemSponge,
		catalog.EcosystemBungeeCord,
		catalog.EcosystemVelocity,
		catalog.EcosystemMCDR:
		return true
	case catalog.EcosystemUnspecified, catalog.EcosystemMinecraft:
	}
	return false
}
