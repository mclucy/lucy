package resolve

import (
	"context"
	"slices"

	"github.com/mclucy/lucy/artifact"
	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/log"
	serverpkg "github.com/mclucy/lucy/server"
	"github.com/mclucy/lucy/upstream"

	versionpkg "github.com/mclucy/lucy/version"
)

type (
	requestOrigin uint8
	releaseHint   struct{ releaseID string }
	projectKey    struct {
		environment serverpkg.Environment
		ecosystem   catalog.Ecosystem
		provider    catalog.Provider
		project     string
	}
	projectRequest struct {
		key projectKey
		// lookup is the written reference until a provider establishes key.project.
		lookup       catalog.Name
		display      string
		origin       requestOrigin
		requirements []document.RequirementBinding
		// Optional requests and acquisition hints exist only for this parent.
		parent projectKey
		// A hint must satisfy a missing requirement of the effective parent.
		missing []ModuleProblem
		// A locked variant can answer a request that would otherwise
		// require the release's primary file.
		previous *document.Package
		// releaseHints order candidates but do not reject another build.
		releaseHints []releaseHint
	}
)

func (r projectRequest) listingKey() projectKey {
	key := r.key
	if r.lookup != "" {
		key.project = r.lookup.String()
	}
	return key
}

const (
	originManifest requestOrigin = iota
	originDependency
)

func (o requestOrigin) String() string {
	switch o {
	case originManifest:
		return "manifest"
	case originDependency:
		return "dependency"
	default:
		return "unknown"
	}
}

// Target identifies the server runtime whose compatibility rules package
// resolution enforces.
type Target struct {
	Product     serverpkg.Product
	Minecraft   versionpkg.Version
	CoreVersion versionpkg.Version
	MCDRVersion string
	// JavaMajor is nonzero only when the runtime's Java version cannot change.
	JavaMajor int
	// CoreModules are the descriptor modules the server core artifact ships.
	// Fabric's loader bundles mods as nested jars, so these satisfy package
	// requirements that no package provides.
	CoreModules []catalog.DescriptorModule
}

// ModuleIdentity names one scoped module identity.
type ModuleIdentity struct {
	Environment serverpkg.Environment
	Namespace   catalog.Ecosystem
	ID          string
}

// PackageRuntime returns the ecosystem whose loader loads server packages on
// target. Lucy resolves every Paper-family, Bukkit-family, or unlisted product
// as a Paperclip server, so each of them runs Paper. The second result is false
// for a target that loads no server packages through Lucy.
func (t Target) PackageRuntime() (catalog.Ecosystem, bool) {
	if t.Product == serverpkg.ProductUnknown {
		return catalog.EcosystemUnspecified, false
	}
	if _, known := serverpkg.ParseProduct(t.Product.String()); !known {
		return catalog.EcosystemPaper, true
	}
	switch ecosystem := t.Product.Ecosystem(); ecosystem {
	case catalog.EcosystemFabric,
		catalog.EcosystemQuilt,
		catalog.EcosystemForge,
		catalog.EcosystemNeoForge:
		return ecosystem, true
	case catalog.EcosystemPaper, catalog.EcosystemBukkit:
		return catalog.EcosystemPaper, true
	case catalog.EcosystemUnspecified:
		// Registered forks without a native ecosystem are Paperclip servers.
		return catalog.EcosystemPaper, true
	case catalog.EcosystemMinecraft, catalog.EcosystemBungeeCord,
		catalog.EcosystemVelocity, catalog.EcosystemSponge, catalog.EcosystemMCDR:
	}
	return catalog.EcosystemUnspecified, false
}

// SupportsPackages reports whether the target loads server packages from
// ecosystem.
func SupportsPackages(target Target, ecosystem catalog.Ecosystem) bool {
	runtime, ok := target.PackageRuntime()
	return ok && slices.Contains(runtime.Loads(), ecosystem)
}

// moduleNamespace returns the ecosystem that scopes module identities of
// descriptor ecosystem d on target.
func (t Target) moduleNamespace(d catalog.Ecosystem) catalog.Ecosystem {
	runtime, _ := t.PackageRuntime()
	return runtime.ModuleNamespace(d)
}

// DescriptorLoader returns the loader whose descriptor precedence reads an
// artifact of a package in ecosystem. A runtime that loads the ecosystem
// reads the artifact as its own loader would.
func (t Target) DescriptorLoader(ecosystem catalog.Ecosystem) catalog.Ecosystem {
	if runtime, ok := t.PackageRuntime(); ok &&
		slices.Contains(runtime.Loads(), ecosystem) {
		return runtime
	}
	return ecosystem
}

// CandidateSource lists the published builds of one project. Callers inject
// the routing capability that serves their configured providers; resolution
// never selects a provider on its own.
type CandidateSource func(
	ctx context.Context,
	registry catalog.Provider,
	project, minecraft string,
	ecosystem catalog.Ecosystem,
) ([]upstream.Candidate, error)

// PinPolicy controls when a previous artifact remains selectable.
type PinPolicy uint8

const (
	// PinIgnore requires a catalogue listing. Previous still identifies the project and file variant.
	PinIgnore PinPolicy = iota
	// PinPreserve keeps an unpublished pin selectable on an unchanged target.
	PinPreserve
	// PinPrefer tries compatible pins before listing. Optional dependency discovery always lists.
	PinPrefer
)

// Strictness controls which graph validation problems may become warnings.
type Strictness uint8

const (
	StrictnessStrict Strictness = iota
	// StrictnessAcceptPackageConflicts accepts package module problems, but not runtime module problems.
	StrictnessAcceptPackageConflicts
	// StrictnessAcceptBroken prefers a clean graph but can report module problems as warnings.
	StrictnessAcceptBroken
)

// DependencyMode controls acquisition. Every mode validates the descriptor graph.
type DependencyMode uint8

const (
	DependenciesDeclaredOnly DependencyMode = iota // Only declared packages.
	DependenciesRequired                           // Acquire missing required modules.
	DependenciesOptional                           // Also request optional projects.
)

// PackagesRequest describes one package resolution. Trace, Logger, and Context
// default to their zero values, which report nothing and never cancel. A
// resolution that needs candidates fails when Candidates is nil.
type PackagesRequest struct {
	Context  context.Context
	Manifest *document.Manifest
	Previous []document.Package
	// PreviousTarget is the runtime Previous was resolved for. A zero value
	// reuses no recorded analysis.
	PreviousTarget Target
	PinPolicy      PinPolicy
	Target         Target
	// Candidates lists the builds a direct or dependency requirement may
	// select. A resolution that settles from pins does not need a listing.
	Candidates CandidateSource
	// Materialize must leave its input unchanged and return verified local bytes.
	Materialize  artifact.Materializer
	Strictness   Strictness
	Dependencies DependencyMode
	// Cache shares artifact analysis across related searches. A nil cache
	// limits reuse to this invocation.
	Cache *AnalysisCache
	// Listings shares candidate listings across related searches. A listing
	// answers the same builds whatever selectors a search applies, so one
	// command may reuse it for every resolution of the same project, runtime,
	// and ecosystem. A nil Listings limits reuse to this invocation.
	Listings *CandidateCache
	// Logger records resolution diagnostics. A nil Logger records nothing.
	Logger *log.Logger
	Trace  Trace
}
