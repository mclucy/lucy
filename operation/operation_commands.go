package operation

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/mclucy/lucy/artifact"
	"github.com/mclucy/lucy/catalog"
	documentpkg "github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/input"
	"github.com/mclucy/lucy/install"
	"github.com/mclucy/lucy/resolve"
	"github.com/mclucy/lucy/workspace"
	"github.com/mclucy/lucy/workspace/discovery"
)

// InitOptions describes adoption of the server already present in a
// directory.
type InitOptions struct {
	Name        string
	MCDRVersion string
	Force       bool
	// Expectation narrows the observed installations by product and version
	// for this initialization only; it is never persisted.
	Expectation *discovery.Expectation
	// PromptRuntime asks which installation to use when observation finds
	// several equally valid runtimes. Nil keeps the strict failure.
	PromptRuntime func(discovery.Result) (*discovery.Installation, error)
	// Trace receives progress for the lock resolution initialization runs.
	Trace *install.Trace
	// Materialize supplies artifact bytes for adoption planning. Nil uses the
	// configured cache and network.
	Materialize artifact.Materializer
}

// InitResult is the structured outcome of one initialization. The document
// is the written manifest; warnings and discovery carry the observations
// that the command boundary presents.
type InitResult struct {
	Document        *documentpkg.Manifest
	Lock            *documentpkg.Lock
	PublishedLock   bool
	PublishedConfig bool
	Warnings        []error
	Discovery       discovery.Result
}

// pinWorkspaceDocuments fills the state an operation selected from when the
// caller did not already pin it. The installation re-locks the workspace, so a
// recovery or concurrent edit in between fails instead of being overwritten.
func pinWorkspaceDocuments(basis *install.Basis, d *documentpkg.Manifest, old *documentpkg.Lock) error {
	if d != nil && basis.ExpectedManifest == "" {
		fingerprint, err := d.Fingerprint()
		if err != nil {
			return err
		}
		basis.ExpectedManifest = fingerprint
	}
	if old == nil || basis.ExpectedLock != "" {
		return nil
	}
	fingerprint, err := old.Fingerprint()
	if err != nil {
		return err
	}
	basis.ExpectedLock = fingerprint
	return nil
}

// servedEcosystems returns the package ecosystems the declared server can load,
// sorted. requested, when not unspecified, is the only answer. A probed runtime
// reports bridged ecosystems, such as Fabric through Sinytra Connector; only
// ecosystems the declared product loads enter the set.
func servedEcosystems(
	d *documentpkg.Manifest,
	observed *workspace.Workspace,
	requested catalog.Ecosystem,
) []catalog.Ecosystem {
	if d == nil {
		return nil
	}
	if requested != catalog.EcosystemUnspecified {
		return []catalog.Ecosystem{requested}
	}
	target := resolve.Target{Product: d.Server.Core.Product}
	if observed != nil {
		var served []catalog.Ecosystem
		for _, offer := range observed.ServedEcosystems() {
			if !resolve.SupportsPackages(target, offer.Ecosystem) ||
				slices.Contains(served, offer.Ecosystem) {
				continue
			}
			served = append(served, offer.Ecosystem)
		}
		if len(served) > 0 {
			slices.Sort(served)
			return served
		}
	}
	if runtime, ok := target.PackageRuntime(); ok {
		return []catalog.Ecosystem{runtime}
	}
	if d.Server.Core.Repository != "" {
		return []catalog.Ecosystem{catalog.EcosystemPaper}
	}
	if d.MCDR != nil {
		return []catalog.Ecosystem{catalog.EcosystemMCDR}
	}
	return nil
}

// servedEcosystem answers the single ecosystem a command must write into.
func servedEcosystem(
	d *documentpkg.Manifest,
	requested catalog.Ecosystem,
) (catalog.Ecosystem, error) {
	served := servedEcosystems(d, nil, requested)
	if len(served) == 0 {
		return catalog.EcosystemUnspecified, fmt.Errorf(
			"specify a package ecosystem supported by the declared server",
		)
	}
	return served[0], nil
}

// servedEcosystemForFile reports the served loader whose descriptor reader
// recognizes the file. Each reader applies its loader's descriptor precedence,
// so a returned module proves that loader loads the file.
func servedEcosystemForFile(
	ctx context.Context,
	analysis *artifact.Analysis,
	served []catalog.Ecosystem,
	minecraft string,
) (catalog.Ecosystem, bool) {
	for _, ecosystem := range served {
		if ecosystem == catalog.EcosystemMCDR {
			continue
		}
		view, err := analysis.Descriptor(ctx, ecosystem, minecraft)
		if err != nil {
			continue
		}
		if len(view.Modules) > 0 {
			return ecosystem, true
		}
	}
	return catalog.EcosystemUnspecified, false
}

// commandReference qualifies a bare name only when the workspace identifies
// one provider. Only add may resolve a name the workspace does not know.
func commandReference(
	old *documentpkg.Lock,
	packages map[string]documentpkg.Requirement,
	raw string,
	ecosystem catalog.Ecosystem,
) (catalog.VersionedRef, error) {
	request, err := input.Parse(raw)
	if err != nil {
		return catalog.VersionedRef{}, err
	}
	if request.Provider != catalog.ProviderUnspecified {
		if !request.Provider.IsPackageRegistry() {
			return catalog.VersionedRef{}, fmt.Errorf("unsupported package provider %q", request.Provider)
		}
		return request, nil
	}
	if old != nil {
		ref, err := old.LookupReference(request.Name.String(), ecosystem)
		if err != nil {
			return catalog.VersionedRef{}, err
		}
		request.Provider = ref.Provider
	}
	// Disabled and newly declared requirements may not have a lock binding.
	for key := range packages {
		if _, name, _ := strings.Cut(key, ":"); name != request.Name.String() {
			continue
		}
		provider, name, err := documentpkg.ParseReference(key)
		if err != nil {
			return catalog.VersionedRef{}, err
		}
		if request.Provider != catalog.ProviderUnspecified && request.Provider != provider {
			return catalog.VersionedRef{}, fmt.Errorf(
				"ambiguous package name %q in %s; specify provider:project", name, ecosystem,
			)
		}
		request.Provider = provider
	}
	return request, nil
}

// prepareRequirementChange reads the recovered documents, resolves the served
// ecosystem, and pins the observation for the installation that follows.
func prepareRequirementChange(
	w *workspaceSession,
	requested catalog.Ecosystem,
	mode *install.Converge,
) (*documentpkg.Manifest, *documentpkg.Lock, catalog.Ecosystem, error) {
	d, err := w.manifestRequired()
	if err != nil {
		return nil, nil, "", err
	}
	old, err := w.previousDocument()
	if err != nil {
		return nil, nil, "", err
	}
	ecosystem, err := servedEcosystem(d, requested)
	if err != nil {
		return nil, nil, "", err
	}
	mode.Basis.Manifest = d
	mode.Basis.Previous = old
	if err := pinWorkspaceDocuments(&mode.Basis, d, old); err != nil {
		return nil, nil, "", err
	}
	mode.RequirementChange = true
	return d, old, ecosystem, nil
}

// manifestPackages returns the requirement map for ecosystem, creating it on
// demand. The manifest stores MCDR packages in a separate block.
func manifestPackages(
	d *documentpkg.Manifest,
	ecosystem catalog.Ecosystem,
	create bool,
) (map[string]documentpkg.Requirement, error) {
	if ecosystem == catalog.EcosystemMCDR {
		if d.MCDR == nil {
			return nil, fmt.Errorf("manifest has no MCDR runtime")
		}
		if create && d.MCDR.Packages == nil {
			d.MCDR.Packages = map[string]documentpkg.Requirement{}
		}
		return d.MCDR.Packages, nil
	}
	packages := d.Server.Packages[ecosystem]
	if create && packages == nil {
		packages = map[string]documentpkg.Requirement{}
		d.Server.Packages[ecosystem] = packages
	}
	return packages, nil
}

func (s *Service) Add(
	ctx context.Context,
	root string,
	args []string,
	ecosystem catalog.Ecosystem,
	mode install.Converge,
) (*install.Result, error) {
	err := s.withWorkspace(root, func(w *workspaceSession) error {
		d, old, ecosystem, err := prepareRequirementChange(w, ecosystem, &mode)
		if err != nil {
			return err
		}
		if err := w.release(); err != nil {
			return err
		}
		packages, err := manifestPackages(d, ecosystem, true)
		if err != nil {
			return err
		}
		for _, raw := range args {
			request, err := commandReference(
				old,
				packages,
				raw,
				ecosystem,
			)
			if err != nil {
				return err
			}
			if request.Provider == catalog.ProviderUnspecified {
				if mode.Locking == install.LockedRefused {
					return fmt.Errorf("lucy-lock.yaml does not pin %s; install it without --locked first", request.Name)
				}
				if mode.Offline {
					return fmt.Errorf("cannot look up %s with --offline; install it online first", request.Name)
				}
				request.Provider, err = s.source.ResolveProjectProvider(ctx, ecosystem, request.Name)
				if err != nil {
					return err
				}
			}
			// A package provider that does not serve the selected environment
			// would be written where resolution can never select it.
			if (request.Provider == catalog.ProviderMCDR) != (ecosystem == catalog.EcosystemMCDR) {
				return fmt.Errorf(
					"provider %s cannot supply %s packages",
					request.Provider,
					ecosystem,
				)
			}
			ref, selector := request.StringBase(), request.Version
			if existing, ok := packages[ref]; ok {
				// A bare add enables an existing declaration without discarding
				// its version pin or file pattern. Explicit selectors still edit it.
				explicit := strings.Contains(raw, "@")
				if existing.State == documentpkg.RequirementEnabled && (!explicit || selector == existing.Selector) {
					continue
				}
				if explicit {
					existing.Selector = selector
				}
				existing.State = documentpkg.RequirementEnabled
				packages[ref] = existing
			} else {
				packages[ref] = documentpkg.Requirement{Selector: selector}
			}
			mode.PublishManifest = true
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s.install.Sync(ctx, root, mode)
}

func (s *Service) Remove(
	ctx context.Context,
	root string,
	args []string,
	ecosystem catalog.Ecosystem,
	mode install.Converge,
) (*install.Result, error) {
	err := s.withWorkspace(root, func(w *workspaceSession) error {
		d, old, ecosystem, err := prepareRequirementChange(w, ecosystem, &mode)
		if err != nil {
			return err
		}
		packages, err := manifestPackages(d, ecosystem, false)
		if err != nil {
			return err
		}
		for _, raw := range args {
			request, err := commandReference(
				old,
				packages,
				raw,
				ecosystem,
			)
			if err != nil {
				return err
			}
			ref := request.StringBase()
			if _, ok := packages[ref]; !ok {
				return fmt.Errorf("direct requirement %s not found in %s", ref, ecosystem)
			}
			delete(packages, ref)
		}
		mode.PublishManifest = true
		return w.release()
	})
	if err != nil {
		return nil, err
	}
	return s.install.Sync(ctx, root, mode)
}
