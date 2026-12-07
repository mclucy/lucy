package install

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/mclucy/lucy/artifact"
	"github.com/mclucy/lucy/artifactstore"
	"github.com/mclucy/lucy/cache"
	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/config"
	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/filetrack"
	"github.com/mclucy/lucy/internal/workspacewrite"
	"github.com/mclucy/lucy/javaruntime"
	"github.com/mclucy/lucy/linkmode"
	"github.com/mclucy/lucy/log"
	"github.com/mclucy/lucy/resolve"
	"github.com/mclucy/lucy/serverregistry"
	"github.com/mclucy/lucy/upstream"
)

type Source interface {
	Candidates(
		ctx context.Context,
		registry catalog.Provider,
		project, minecraft string,
		ecosystem catalog.Ecosystem,
	) ([]upstream.Candidate, error)
	Metadata(ctx context.Context, endpoint string, target any) error
	ResolveServerProduct(
		ctx context.Context,
		request upstream.ServerProductRequest,
		acquire artifact.Materializer,
	) (upstream.ServerProductResolution, error)
}

// Dependencies are the collaborators one installation service uses.
type Dependencies struct {
	Source      Source
	Network     *cache.Client
	Tracker     *filetrack.Service
	Python      *PythonHost
	Registry    *serverregistry.Registry
	Logger      *log.Logger
	GitHubProxy string
	Link        linkmode.Mode
	// Artifacts returns the shared artifact store. The installer never opens
	// its own store, so one machine scope shares every object it publishes.
	Artifacts func() (*artifactstore.Store, error)
	// Settings opens the workspace configuration layered over the machine
	// settings. Nil selects automatic Java with no configured home.
	Settings func(root string) (*config.Service, error)
	// JavaRoots names directories whose child directories are Java homes,
	// such as a managed runtime directory outside the platform data
	// directory. Runtime discovery includes them.
	JavaRoots []string
}

// Service owns one installation pipeline: configured routing, the artifact
// cache, tracked-file provisioning, the Python host, and the diagnostic
// logger. Every entry point receives its root and request explicitly.
type Service struct {
	source      Source
	network     *cache.Client
	tracker     *filetrack.Service
	python      *PythonHost
	registry    *serverregistry.Registry
	logger      *log.Logger
	githubProxy string
	link        linkmode.Mode
	artifacts   func() (*artifactstore.Store, error)
	settings    func(root string) (*config.Service, error)
	javaRoots   []string
}

// NewService constructs the installation service from its explicit
// dependencies.
func NewService(deps Dependencies) *Service {
	return &Service{
		source:      deps.Source,
		network:     deps.Network,
		tracker:     deps.Tracker,
		python:      deps.Python,
		registry:    deps.Registry,
		logger:      deps.Logger,
		githubProxy: deps.GitHubProxy,
		link:        deps.Link,
		artifacts:   deps.Artifacts,
		settings:    deps.Settings,
		javaRoots:   deps.JavaRoots,
	}
}

// ArtifactStore returns the store shared by every operation of this machine
// scope.
func (s *Service) ArtifactStore() (*artifactstore.Store, error) {
	if s.artifacts == nil {
		return nil, errors.New("artifact store is unavailable")
	}
	return s.artifacts()
}

// AcquireArtifactLease marks one in-flight operation so an artifact collection
// sweep preserves the bytes it may still use.
func (s *Service) AcquireArtifactLease() (*artifactstore.Lease, error) {
	store, err := s.ArtifactStore()
	if err != nil {
		return nil, err
	}
	return store.AcquireLease()
}

// Sync runs one installation operation. Converge and Apply acquire the
// workspace writer lock; Resolve and Adopt require the caller to hold it;
// Preview writes nothing.
func (s *Service) Sync(ctx context.Context, root string, mode Mode) (*Result, error) {
	switch operation := mode.(type) {
	case Resolve:
		return s.resolveMode(ctx, root, operation)
	case Converge:
		return s.convergeMode(ctx, root, operation)
	case Preview:
		return s.previewMode(operation)
	case Apply:
		return s.applyMode(ctx, root, operation)
	case Adopt:
		return s.adoptMode(root, operation)
	}
	return nil, fmt.Errorf("unsupported installation mode %T", mode)
}

// registerServer records the workspace before any artifact enters the store.
// A successful installation therefore always has a registry entry whose lock
// the artifact store's retention sweep can read. Registration failure fails
// the installation instead of reporting success that the sweep cannot trace.
func (s *Service) registerServer(root string, result *Result) error {
	if s.registry == nil {
		return errors.New("server registry is unavailable; cannot record this installation for artifact retention")
	}
	duplicates, err := s.registry.RegisterInstallation(root)
	if err != nil {
		return fmt.Errorf("register server before installation: %w", err)
	}
	if result != nil {
		for _, duplicate := range duplicates {
			result.Warnings = append(result.Warnings, fmt.Sprintf(
				"server name %q is already used by %s; --server cannot choose between them",
				duplicate.Name,
				duplicate.Path,
			))
		}
	}
	return nil
}

// resolveMode builds the lock document that answers the manifest without
// staging or committing the server tree. It records the declared packages
// alone, because the workspace the manifest describes already holds a working
// set that catalogue dependencies must not extend. Artifact bytes still enter
// the artifact store because the lock pins their hashes.
func (s *Service) resolveMode(ctx context.Context, root string, m Resolve) (*Result, error) {
	m.Trace.reportPackageCount(m.Previous)
	result := newResult()
	result.Outcome = Resolved{Reason: "lock resolved"}
	absolute, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	if m.Manifest == nil {
		return nil, fmt.Errorf("manifest required to resolve a lock")
	}
	if err := workspacewrite.SafePath(absolute, ".lucy"); err != nil {
		return nil, err
	}
	fingerprint, err := m.Manifest.Fingerprint()
	if err != nil {
		return nil, err
	}
	if m.Previous != nil &&
		m.Previous.ManifestFingerprint == fingerprint &&
		adoptionMatchesLock(m.Adopted, m.Previous) {
		// Reuse must still leave the accepted local bytes replayable. Only
		// adopted packages and runtime files whose trusted digest proves the
		// requested artifact are imported; a missing artifact is not fetched
		// merely because the lock was reused.
		if err := replayAdoptedArtifacts(ctx, absolute, m.Adopted, s.ArtifactStore); err != nil {
			return nil, err
		}
		store := s.newDownloadStore(m.Acquisition, absolute, m.LocalRuntime, result)
		proven, changed, err := store.importServer(ctx, m.Previous.Server)
		if err != nil {
			return nil, err
		}
		s.logger.Debug("lock resolution reused current lock", "reason", "manifest unchanged")
		result.Outcome = Replayed{Reason: "manifest unchanged; lock reused"}
		// The observed runtime may prove a SHA-256 the reused lock does not
		// pin. Returning an enriched copy publishes that digest without
		// dropping an existing pin; an unchanged lock keeps its exact bytes.
		result.Resolved = withProvenServer(m.Previous, proven, changed)
		return result, nil
	}
	store := s.newDownloadStore(m.Acquisition, absolute, m.LocalRuntime, result)
	resolved, err := s.resolveInstall(
		ctx,
		absolute,
		m.Manifest,
		m.Previous,
		fingerprint,
		m.Basis,
		resolve.DependenciesDeclaredOnly,
		m.Adopted,
		store,
		result,
	)
	if err != nil {
		return nil, err
	}
	if err := resolved.Validate(); err != nil {
		return nil, err
	}
	result.Resolved = resolved
	return result, nil
}

// convergeMode converges the workspace to its manifest and lock. A missing
// manifest or lock is allowed only when the other document can drive the
// operation.
func (s *Service) convergeMode(ctx context.Context, root string, m Converge) (*Result, error) {
	result := newResult()
	diagnostics, err := s.syncInstall(ctx, root, m, result)
	result.Diagnostics = diagnostics
	return result, err
}

// previewMode reports the facts a decision would commit without writing.
func (s *Service) previewMode(m Preview) (*Result, error) {
	if m.Manifest == nil || m.Resolved == nil {
		return nil, fmt.Errorf("manifest and resolved lock are required")
	}
	if len(m.Base.documents) == 0 {
		return nil, fmt.Errorf("plan requires the workspace capture it answers")
	}
	fingerprint, err := m.Manifest.Fingerprint()
	if err != nil {
		return nil, err
	}
	if m.Resolved.ManifestFingerprint != fingerprint {
		return nil, fmt.Errorf("resolved lock answers a different manifest")
	}
	if err := m.Resolved.Validate(); err != nil {
		return nil, err
	}
	result := m.Facts
	if result == nil {
		result = newResult()
		result.applyChanges(m.Previous, m.Resolved, m.Manifest)
	}
	if result.Outcome == nil {
		result.Outcome = Resolved{}
	}
	result.PublishedManifest = m.PublishManifest
	result.PublishedLock = m.PublishLock
	return result, nil
}

// applyMode stages and commits a previewed decision. It rechecks the workspace
// state before staging, so a decision cannot overwrite a concurrent manifest
// or lock edit.
func (s *Service) applyMode(ctx context.Context, root string, m Apply) (result *Result, resultErr error) {
	if m.Resolved == nil {
		return nil, fmt.Errorf("installation plan is required")
	}
	if m.Manifest != nil {
		fingerprint, err := m.Manifest.Fingerprint()
		if err != nil {
			return nil, err
		}
		if m.Resolved.ManifestFingerprint != fingerprint {
			return nil, fmt.Errorf("resolved lock answers a different manifest")
		}
	}
	absolute, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	root = absolute
	lease, err := s.AcquireArtifactLease()
	if err != nil {
		return nil, err
	}
	defer func() { resultErr = errors.Join(resultErr, lease.Close()) }()
	if err := workspacewrite.SafePath(root, ".lucy"); err != nil {
		return nil, err
	}
	writer, err := workspacewrite.Lock(root, s.logger)
	if err != nil {
		return nil, err
	}
	defer func() { resultErr = errors.Join(resultErr, writer.Close()) }()
	baseManifest, baseLock, documents, err := preflightLocked(
		root,
		m.Manifest,
		m.Previous,
		m.PublishManifest,
		"",
		"",
		s.logger,
	)
	if err != nil {
		return nil, err
	}
	if err := m.checkBase(baseManifest, baseLock, documents); err != nil {
		return nil, err
	}
	if !m.PublishLock {
		// The commit always writes the lock beside the receipt, so a plan
		// that rewrites the lock cannot keep it off disk.
		resolvedFingerprint, err := m.Resolved.Fingerprint()
		if err != nil {
			return nil, err
		}
		baseFingerprint := ""
		if baseLock != nil {
			if baseFingerprint, err = baseLock.Fingerprint(); err != nil {
				return nil, err
			}
		}
		if resolvedFingerprint != baseFingerprint {
			return nil, fmt.Errorf(
				"resolved lock differs from the workspace lock, but the plan does not publish it",
			)
		}
	}
	if err := s.registerServer(root, m.Facts); err != nil {
		return nil, err
	}
	result = newResult()
	if m.Facts != nil {
		*result = *m.Facts
	} else {
		result.applyChanges(m.Previous, m.Resolved, m.Manifest)
	}
	// The preview states what its plan intends to publish. Only the commit
	// can report what it published.
	result.PublishedManifest = false
	result.PublishedLock = false
	store := s.newDownloadStore(m.Acquisition, root, nil, result)
	plan := commitPlan{
		manifest:        m.Manifest,
		resolved:        m.Resolved,
		documents:       documents,
		store:           store,
		acquisition:     m.Acquisition,
		overwrite:       m.Overwrite,
		publishManifest: m.PublishManifest,
		publishLock:     m.PublishLock,
	}
	diagnostics, err := s.stageInstall(ctx, root, plan, result)
	result.Diagnostics = diagnostics
	return result, err
}

// adoptMode claims ownership of files the workspace already holds. The caller
// must hold the workspace writer lock.
func (s *Service) adoptMode(root string, m Adopt) (*Result, error) {
	result := newResult()
	result.Outcome = Adopted{}
	warnings, err := adoptExistingWorkspace(root, m)
	for _, warning := range warnings {
		if warning != nil {
			result.Warnings = append(result.Warnings, warning.Error())
		}
	}
	return result, err
}

// Materializer returns a verified artifact materializer and the fetch summary
// it updates. Callers must hold the workspace writer lock while resolving.
func (s *Service) Materializer(acquisition Acquisition) (artifact.Materializer, *FetchSummary) {
	summary := &FetchSummary{}
	store := &downloadStore{
		offline:     acquisition.Offline,
		trace:       acquisition.Trace,
		fetch:       summary,
		network:     s.network,
		logger:      s.logger,
		githubProxy: s.githubProxy,
		injected:    acquisition.Materialize,
		artifacts:   s.artifacts,
	}
	return store.materialize, summary
}

// CheckJava reports whether an installed Java runtime satisfies the lock.
func (s *Service) CheckJava(
	ctx context.Context,
	root string,
	locked *document.Lock,
) (javaruntime.Check, error) {
	configured, err := s.configuredJava(root)
	if err != nil {
		return nil, err
	}
	return javaruntime.Select(
		ctx,
		configured,
		javaruntime.RequirementOf(locked, s.logger),
		s.logger,
		s.javaHomes()...,
	)
}
