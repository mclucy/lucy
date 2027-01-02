package operation

import (
	"context"
	"errors"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/install"
	"github.com/mclucy/lucy/log"
	serverpkg "github.com/mclucy/lucy/server"
	"github.com/mclucy/lucy/serverregistry"
	"github.com/mclucy/lucy/upstream"
	"github.com/mclucy/lucy/version"
)

// Source is the configured routing capability that workspace operations
// consume: project and build lookup, artifact release identification,
// and server pack resolution.
type Source interface {
	ResolveProjectProvider(
		ctx context.Context,
		ecosystem catalog.Ecosystem,
		name catalog.Name,
	) (catalog.Provider, error)
	Candidates(
		ctx context.Context,
		registry catalog.Provider,
		project, minecraft string,
		ecosystem catalog.Ecosystem,
	) ([]upstream.Candidate, error)
	HashLookups() []upstream.HashLookup
	IdentifyBuild(
		ctx context.Context,
		product serverpkg.Product,
		minecraft version.Version,
		hashes map[string]string,
	) (version.Version, error)
	ResolveArtifactsByHash(
		ctx context.Context,
		artifacts []upstream.ArtifactFingerprint,
	) []upstream.Lookup
	ResolveImportPack(
		ctx context.Context,
		provider catalog.Provider,
		project, version string,
	) (upstream.ImportPack, error)
}

// Service executes workspace operations with dependencies supplied by its
// caller: installation, routing, registry, and diagnostics.
type Service struct {
	install  *install.Service
	source   Source
	registry *serverregistry.Registry
	logger   *log.Logger
}

// NewService constructs the operation service. registry may be nil when the
// machine has no registry location; operations report that only when they
// actually need registration state.
func NewService(
	installer *install.Service,
	source Source,
	registry *serverregistry.Registry,
	logger *log.Logger,
) *Service {
	return &Service{
		install:  installer,
		source:   source,
		registry: registry,
		logger:   logger,
	}
}

// registerWorkspace records root for the artifact store's retention sweep.
// Operations that publish a lock must not report success when the entry is
// missing, because the sweep could otherwise reclaim that lock's artifacts.
func (s *Service) registerWorkspace(root string) ([]serverregistry.Entry, error) {
	if s.registry == nil {
		return nil, errors.New("server registry is unavailable; cannot record this workspace for artifact retention")
	}
	return s.registry.Register(root)
}
