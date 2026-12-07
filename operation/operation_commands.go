package operation

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/mclucy/lucy/artifact"
	"github.com/mclucy/lucy/catalog"
	documentpkg "github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/input"
	"github.com/mclucy/lucy/install"
	"github.com/mclucy/lucy/resolve"
	"github.com/mclucy/lucy/version"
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
// ecosystems the declared product loads enter the set. Without a probe, the
// declared product decides.
func servedEcosystems(
	d *documentpkg.Manifest,
	observed *workspace.Workspace,
	requested catalog.Ecosystem,
) []catalog.Ecosystem {
	if requested != catalog.EcosystemUnspecified {
		return []catalog.Ecosystem{requested}
	}
	target := resolve.Target{Product: d.Server.Core.Product}
	if observed != nil {
		var served []catalog.Ecosystem
		for _, offer := range observed.ServedEcosystems() {
			if resolved := resolve.SupportsPackages(target, offer.Ecosystem); !resolved {
				continue
			}
			if slices.Contains(served, offer.Ecosystem) {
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

// servedEcosystem answers the single ecosystem a command must write into. A
// manifest whose declared server loads packages answers without a request.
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
	served map[catalog.Ecosystem]struct{},
	minecraft string,
) (catalog.Ecosystem, bool) {
	for _, ecosystem := range slices.Sorted(maps.Keys(served)) {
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

func commandReference(old *documentpkg.Lock, raw string, ecosystem catalog.Ecosystem) (string, version.Version, error) {
	request, err := input.Parse(raw)
	if err != nil {
		return "", "", err
	}
	provider, name := request.Provider, string(request.Name)
	if provider == catalog.ProviderUnspecified {
		if old != nil {
			ref, err := old.LookupReference(name)
			if err != nil {
				return "", "", err
			}
			if ref != "" {
				provider, name, err = documentpkg.ParseReference(ref)
				if err != nil {
					return "", "", err
				}
			}
		}
		if provider == catalog.ProviderUnspecified {
			provider = catalog.ProviderModrinth
			if ecosystem == catalog.EcosystemMCDR {
				provider = catalog.ProviderMCDR
			}
		}
	}
	ref := provider.String() + ":" + name
	if _, _, err := documentpkg.ParseReference(ref); err != nil {
		return "", "", err
	}
	return ref, request.Version, nil
}

func (s *Service) Add(ctx context.Context, root string, args []string, ecosystem catalog.Ecosystem, mode install.Converge) (*install.Result, error) {
	err := s.withWorkspace(root, func(w *workspaceSession) error {
		d, old, err := w.documents()
		if err != nil {
			return err
		}
		ecosystem, err := servedEcosystem(d, ecosystem)
		if err != nil {
			return err
		}
		mode.Basis.Manifest = d
		mode.Basis.Previous = old
		if err := pinWorkspaceDocuments(&mode.Basis, d, old); err != nil {
			return err
		}
		mode.RequirementChange = true
		for _, raw := range args {
			ref, selector, err := commandReference(old, raw, ecosystem)
			if err != nil {
				return err
			}
			provider, _, err := documentpkg.ParseReference(ref)
			if err != nil {
				return err
			}
			// The manifest stores MCDR packages in a separate block. A package
			// provider that does not serve the selected environment would be
			// written where resolution can never select it.
			if (provider == catalog.ProviderMCDR) != (ecosystem == catalog.EcosystemMCDR) {
				return fmt.Errorf(
					"provider %s cannot supply %s packages",
					provider,
					ecosystem,
				)
			}
			packages := d.Server.Packages[ecosystem]
			if ecosystem == catalog.EcosystemMCDR {
				if d.MCDR == nil {
					return fmt.Errorf("manifest has no MCDR runtime")
				}
				packages = d.MCDR.Packages
			}
			if existing, ok := packages[ref]; ok {
				// A bare add enables an existing declaration without discarding
				// its version pin or file pattern. Explicit selectors still edit it.
				explicit := strings.Contains(raw, "@")
				if (existing.State == documentpkg.RequirementEnabled) && (!explicit || selector == existing.Selector) {
					continue
				}
				if explicit {
					existing.Selector = selector
				}
				existing.State = documentpkg.RequirementEnabled
				packages[ref] = existing
			} else {
				if packages == nil {
					packages = make(map[string]documentpkg.Requirement)
					if ecosystem == catalog.EcosystemMCDR {
						d.MCDR.Packages = packages
					} else {
						d.Server.Packages[ecosystem] = packages
					}
				}
				packages[ref] = documentpkg.Requirement{Selector: selector}
			}
			mode.PublishManifest = true
		}
		return w.release()
	})
	if err != nil {
		return nil, err
	}
	return s.install.Sync(ctx, root, mode)
}

func (s *Service) Remove(ctx context.Context, root string, args []string, ecosystem catalog.Ecosystem, mode install.Converge) (*install.Result, error) {
	err := s.withWorkspace(root, func(w *workspaceSession) error {
		d, old, err := w.documents()
		if err != nil {
			return err
		}
		ecosystem, err := servedEcosystem(d, ecosystem)
		if err != nil {
			return err
		}
		mode.Basis.Manifest = d
		mode.Basis.Previous = old
		if err := pinWorkspaceDocuments(&mode.Basis, d, old); err != nil {
			return err
		}
		mode.RequirementChange = true
		for _, raw := range args {
			ref, _, err := commandReference(old, raw, ecosystem)
			if err != nil {
				return err
			}
			packages := d.Server.Packages[ecosystem]
			if ecosystem == catalog.EcosystemMCDR {
				if d.MCDR == nil {
					return fmt.Errorf("manifest has no MCDR runtime")
				}
				packages = d.MCDR.Packages
			}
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

func selectedEcosystem(d *documentpkg.Manifest, requested catalog.Ecosystem) catalog.Ecosystem {
	if requested != catalog.EcosystemUnspecified {
		return requested
	}
	target := resolve.Target{Product: d.Server.Core.Product}
	if runtime, ok := target.PackageRuntime(); ok {
		return runtime
	}
	if d.Server.Core.Repository != "" {
		return catalog.EcosystemPaper
	}
	if d.MCDR != nil {
		return catalog.EcosystemMCDR
	}
	return catalog.EcosystemUnspecified
}

// servedEcosystemSet returns the package ecosystems that the declared server
// can load. A probed runtime also reports bridged ecosystems, such as Fabric
// through Sinytra Connector. Only ecosystems the declared product loads enter
// the set. Without a probe, the declared product decides.
func servedEcosystemSet(d *documentpkg.Manifest, observed *workspace.Workspace) map[catalog.Ecosystem]struct{} {
	target := resolve.Target{Product: d.Server.Core.Product}
	served := map[catalog.Ecosystem]struct{}{}
	if observed != nil {
		for _, offer := range observed.ServedEcosystems() {
			if resolve.SupportsPackages(target, offer.Ecosystem) {
				served[offer.Ecosystem] = struct{}{}
			}
		}
	}
	if len(served) == 0 {
		if ecosystem := selectedEcosystem(d, catalog.EcosystemUnspecified); ecosystem != catalog.EcosystemUnspecified {
			served[ecosystem] = struct{}{}
		}
	}
	return served
}
