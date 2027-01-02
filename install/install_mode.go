package install

import (
	"context"

	"github.com/mclucy/lucy/artifact"
	"github.com/mclucy/lucy/bootstrap"
	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/javaruntime"
	"github.com/mclucy/lucy/log"
	"github.com/mclucy/lucy/resolve"
)

// Acquisition names how an operation obtains artifact bytes. An injected
// materializer supplies bytes instead of the configured cache and network;
// the operation still recomputes every digest.
type Acquisition struct {
	Offline     bool
	Trace       *Trace
	Materialize artifact.Materializer
}

// Basis is the workspace state an installation operation starts from. A nil
// manifest or lock means the workspace does not carry that document.
type Basis struct {
	Manifest *document.Manifest
	Previous *document.Lock
	Acquisition
	// Overwrite replaces files already present at package destinations.
	Overwrite bool
	// Strictness decides how resolution treats module problems.
	Strictness resolve.Strictness
	// ExpectedManifest and ExpectedLock pin the fingerprints the caller
	// selected from. Preflight checks them after journal recovery, so a
	// concurrent or recovered edit fails instead of being overwritten.
	ExpectedManifest string
	ExpectedLock     string
}

// Locking decides whether an operation may resolve a stale lock.
type Locking uint8

const (
	// ResolveAllowed resolves when the lock does not answer the manifest.
	ResolveAllowed Locking = iota
	// LockedRefused fails instead of resolving new versions.
	LockedRefused
)

// DependencySet selects which catalogue dependencies join a resolution.
type DependencySet uint8

const (
	// RequiredDependencies installs declared packages and their required
	// dependencies.
	RequiredDependencies DependencySet = iota
	// OptionalDependencies also installs optional dependencies.
	OptionalDependencies
	// DeclaredDependencies records only the manifest's packages.
	DeclaredDependencies
)

// ResolveMode names the resolution dependency mode.
func (d DependencySet) ResolveMode() resolve.DependencyMode {
	switch d {
	case RequiredDependencies:
	case OptionalDependencies:
		return resolve.DependenciesOptional
	case DeclaredDependencies:
		return resolve.DependenciesDeclaredOnly
	}
	return resolve.DependenciesRequired
}

// Registration decides whether a committed workspace becomes a registered
// server for the artifact store's retention sweep. Staged trees stay
// unregistered because they are not servers yet.
type Registration uint8

const (
	RegisterWorkspace Registration = iota
	Unregistered
)

// Mode names one installation operation and the inputs it needs.
//
//sumtype:decl
type Mode interface{ isMode() }

// Resolve produces the lock that answers a manifest without staging or
// committing the runtime. The caller must hold the workspace writer lock.
type Resolve struct {
	Basis
	// Adopted lists releases the workspace already holds. Resolution selects
	// them for their reference without a catalogue query.
	Adopted []AdoptedRelease
	// LocalRuntime lists observed runtime files. Resolution reuses a file only
	// when the requested artifact's trusted digest proves it is the same bytes.
	LocalRuntime []AdoptedRuntimeFile
}

// Converge reconciles the workspace with its manifest: replay or resolve the
// lock, stage the runtime, and commit.
type Converge struct {
	Basis
	// Preconditions pins the exact documents a manifest edit was based on.
	// Resolution fingerprints alone omit the workspace name and scripts.
	Preconditions WorkspaceDocuments
	// Dependencies names the catalogue dependencies the lock records.
	Dependencies DependencySet
	// Locking refuses resolution when the lock is stale.
	Locking Locking
	// Registration records the workspace for artifact retention.
	Registration Registration
	// PublishManifest writes the edited manifest with the lock.
	PublishManifest bool
	// RefreshBootstrap runs the bootstrap method again instead of reusing the
	// current runtime or a snapshot.
	RefreshBootstrap bool
	// RequirementChange reports that the caller edited declared requirements,
	// so a lock without a matching fingerprint is expected rather than stale.
	RequirementChange bool
	Adopted           []AdoptedRelease
	LocalRuntime      []AdoptedRuntimeFile
	// ProvisionJava runs when the selected runtime misses the requirement and
	// returns the installed home.
	ProvisionJava func(context.Context, javaruntime.Requirement, javaruntime.Check) (string, error)
}

// Preview reports the changes a resolved decision would commit. It carries
// facts another resolver produced, such as resolution warnings and manifest
// rewrites.
type Preview struct {
	// Base pins the documents the decision answers.
	Base     WorkspaceDocuments
	Manifest *document.Manifest
	Previous *document.Lock
	Resolved *document.Lock
	// PublishManifest and PublishLock name the documents the commit writes.
	PublishManifest bool
	PublishLock     bool
	// Facts carries facts the resolver observed outside this package.
	Facts *Result
}

// Apply stages and commits a previewed decision. The decision is rechecked
// against the workspace before staging, so it cannot overwrite a concurrent
// manifest or lock edit.
type Apply struct {
	Preview
	Acquisition
	Overwrite bool
}

// Adopt claims ownership of files an existing workspace already holds. The
// caller must hold the workspace writer lock and must have captured
// Preconditions after journal recovery.
type Adopt struct {
	Preconditions WorkspaceDocuments
	Manifest      *document.Manifest
	Lock          *document.Lock
	Packages      []AdoptedPackage
	// Runtime names the evidence adoption compares runtime files against.
	Runtime AdoptionEvidence
	// PublishLock publishes the resolved lock with the adoption. Callers that
	// reused an existing lock byte-for-byte leave it false.
	PublishLock bool
	// ManifestSnapshot encodes a fresh manifest. ManifestMerge merges into the
	// bytes already on disk; nil replaces them.
	ManifestSnapshot func() ([]byte, error)
	ManifestMerge    func([]byte) ([]byte, error)
	Logger           *log.Logger
}

func (Resolve) isMode()  {}
func (Converge) isMode() {}
func (Preview) isMode()  {}
func (Apply) isMode()    {}
func (Adopt) isMode()    {}

// AdoptionEvidence names the runtime files adoption may claim.
//
//sumtype:decl
type AdoptionEvidence interface{ isAdoptionEvidence() }

// ClaimedImage compares the workspace against a runtime image and claims the
// files that match it, using the observed files as extra baselines.
type ClaimedImage struct {
	Outputs []bootstrap.Output
	Files   []AdoptedRuntimeFile
}

// PinnedFiles claims only the runtime files the lock pins by digest.
type PinnedFiles struct {
	Files []AdoptedRuntimeFile
}

func (ClaimedImage) isAdoptionEvidence() {}
func (PinnedFiles) isAdoptionEvidence()  {}

// image returns the runtime image of an adoption mode, or nil for pins.
func (a Adopt) image() []bootstrap.Output {
	switch runtime := a.Runtime.(type) {
	case ClaimedImage:
		return runtime.Outputs
	case PinnedFiles:
		return nil
	}
	return nil
}

// runtimeFiles returns the observed runtime baselines of an adoption mode.
func (a Adopt) runtimeFiles() []AdoptedRuntimeFile {
	switch runtime := a.Runtime.(type) {
	case ClaimedImage:
		return runtime.Files
	case PinnedFiles:
		return runtime.Files
	}
	return nil
}
