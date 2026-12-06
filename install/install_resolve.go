package install

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/resolve"
	"github.com/mclucy/lucy/server"
	"github.com/mclucy/lucy/upstream"
	"github.com/mclucy/lucy/upstream/routing"
)

// resolveInstall resolves d into a new lock document. The caller decides when
// a lock may be reused, so this function always resolves. The artifact store
// receives every artifact whose hash the lock records.
func (s *Service) resolveInstall(
	ctx context.Context,
	root string,
	d *document.Manifest,
	old *document.Lock,
	fingerprint string,
	opts *Options,
	store *downloadStore,
	result *Result,
) (*document.Lock, error) {
	if d == nil {
		return nil, fmt.Errorf("manifest required to resolve a lock")
	}
	if opts.Offline {
		return nil, fmt.Errorf("offline resolution requires a current lock; metadata selection is unavailable")
	}
	s.logger.Info(
		"resolving installation",
		"minecraft", d.Server.Minecraft,
		"product", d.Server.Core.Product,
		"core", d.Server.Core.ProductVersion,
		"mcdr", d.MCDR != nil,
	)
	coreReq := upstream.ServerProductRequest{
		Minecraft:      d.Server.Minecraft,
		Product:        d.Server.Core.Product,
		ProductVersion: d.Server.Core.ProductVersion,
		Repository:     d.Server.Core.Repository,
		FilePattern:    d.Server.Core.FilePattern,
	}
	localRuntime := newLocalRuntimeSource(root, opts.LocalRuntime)
	acquire := localRuntime.acquire(store.materialize)
	var core upstream.ServerProductResolution
	canReuse := false
	if old != nil {
		reusable, err := s.coreReusable(ctx, d, old, opts.Offline)
		if err != nil {
			return nil, err
		}
		canReuse = reusable
	}
	if canReuse {
		s.logger.Debug(
			"reusing locked core resolution",
			"reason", "manifest core still matches lock",
			"minecraft", old.Server.Minecraft,
			"product", old.Server.Product,
			"core-version", old.Server.CoreVersion,
		)
		core = upstream.ServerProductResolution{
			Minecraft:      old.Server.Minecraft,
			Product:        old.Server.Product,
			ProductVersion: old.Server.CoreVersion,
			Artifact:       old.Server.Artifact,
			Bootstrap:      old.Server.Bootstrap,
			Inputs:         old.Server.Inputs,
			JavaAdvisory:   old.Server.Java.Advisory,
		}
	} else {
		opts.Trace.phaseStarted("server")
		start := time.Now()
		var err error
		core, err = s.source.ResolveServerProduct(ctx, coreReq, acquire)
		if err != nil {
			return nil, err
		}
		elapsed := time.Since(start)
		result.addPhase("server", elapsed)
		opts.Trace.phaseDone(PhaseInfo{
			Name:      "server",
			Elapsed:   elapsed,
			Product:   core.Product,
			Version:   core.ProductVersion,
			Minecraft: core.Minecraft,
		})
	}
	resolved := &document.Lock{
		SchemaVersion:       document.LockSchemaVersion,
		ManifestFingerprint: fingerprint,
		Server: document.LockedServer{
			Minecraft:   core.Minecraft,
			Directory:   d.Server.Directory,
			Product:     core.Product,
			CoreVersion: core.ProductVersion,
			Artifact:    core.Artifact,
			Bootstrap:   core.Bootstrap,
			Inputs:      core.Inputs,
			Java:        document.NewLockedJava(core.JavaAdvisory, d.Server.Java),
		},
		Packages: []document.Package{},
		Files:    slices.Clone(d.Files),
	}
	mcdrVersion := ""
	if d.MCDR != nil {
		request := d.MCDR.Version
		if old != nil && old.MCDR != nil && isFloating(request) {
			request = old.MCDR.Version
		}
		resolvedVersion, err := s.resolveMCDRVersion(ctx, request, old, opts.Offline)
		if err != nil {
			return nil, err
		}
		resolved.MCDR = &document.LockedMCDR{
			Directory: d.MCDR.Directory,
			Version:   resolvedVersion,
		}
		mcdrVersion = string(resolvedVersion)
	}
	opts.Trace.phaseStarted("packages")
	start := time.Now()
	coreModules, moduleErr := routing.CoreModules(
		ctx,
		resolved.Server.Product,
		resolved.Server.Artifact,
		acquire,
	)
	if moduleErr != nil {
		s.logger.Warn(fmt.Errorf("read server core modules: %w", moduleErr))
	} else {
		resolved.Server.Artifact.Modules = coreModules
	}
	// A metadata resolver can pin the core and its inputs without acquiring
	// them. Import any of those bytes the observed runtime proves anyway, so
	// the lock stays replayable from the store and later staging needs no
	// download. A reused core keeps every pin the old lock recorded and gains
	// the SHA-256 the import proved, so an offline replay can address the
	// store object.
	proven, _, err := localRuntime.importServer(ctx, resolved.Server)
	if err != nil {
		return nil, err
	}
	resolved.Server = proven
	var previousPackages []document.Package
	if old != nil {
		previousPackages = old.Packages
		if len(opts.Adopted) > 0 {
			previousPackages = slices.DeleteFunc(slices.Clone(previousPackages), func(pkg document.Package) bool {
				return supersededByAdoption(pkg, opts.Adopted)
			})
		}
	}
	pinPolicy := resolve.PinIgnore
	if old != nil &&
		old.Server.Minecraft == resolved.Server.Minecraft &&
		old.Server.Product == resolved.Server.Product &&
		old.Server.CoreVersion == resolved.Server.CoreVersion {
		pinPolicy = resolve.PinPreserve
		if !opts.ForceResolve && len(opts.Adopted) == 0 && !opts.WithOptional {
			pinPolicy = resolve.PinPrefer
		}
	}
	dependencies := resolve.DependenciesRequired
	switch {
	case opts.declaredOnly:
		dependencies = resolve.DependenciesDeclaredOnly
	case opts.WithOptional:
		dependencies = resolve.DependenciesOptional
	}
	packageRequest := resolve.PackagesRequest{
		Context:   ctx,
		Manifest:  d,
		Previous:  previousPackages,
		PinPolicy: pinPolicy,
		Target: resolve.Target{
			Product:     resolved.Server.Product,
			Minecraft:   resolved.Server.Minecraft,
			CoreVersion: resolved.Server.CoreVersion,
			MCDRVersion: mcdrVersion,
			CoreModules: resolved.Server.Artifact.Modules,
		},
		Materialize:  store.materialize,
		Strictness:   opts.Strictness,
		Dependencies: dependencies,
		Logger:       s.logger,
		Trace:        opts.Trace.resolveTrace(),
	}
	if old != nil {
		packageRequest.PreviousTarget = resolve.Target{
			Product:     old.Server.Product,
			Minecraft:   old.Server.Minecraft,
			CoreVersion: old.Server.CoreVersion,
		}
	}
	if len(opts.Adopted) > 0 {
		cache, err := prepareAdoptedArtifacts(ctx, root, opts.Adopted, packageRequest.Target)
		if err != nil {
			return nil, err
		}
		packageRequest.Cache = cache
	}
	if s.source != nil || len(opts.Adopted) > 0 {
		packageRequest.Candidates = func(
			ctx context.Context,
			registry catalog.Provider,
			project, minecraft string,
			ecosystem catalog.Ecosystem,
		) ([]upstream.Candidate, error) {
			candidate, ok := adoptedCandidate(
				opts.Adopted,
				registry,
				project,
				ecosystem,
			)
			if ok {
				return []upstream.Candidate{candidate}, nil
			}
			if s.source != nil {
				return s.source.Candidates(ctx, registry, project, minecraft, ecosystem)
			}
			return nil, nil
		}
	}
	packages, moduleWarnings, err := resolve.Packages(packageRequest)
	if err != nil {
		return nil, err
	}
	elapsed := time.Since(start)
	result.addPhase("packages", elapsed)
	opts.Trace.phaseDone(PhaseInfo{
		Name:    "packages",
		Elapsed: elapsed,
		Count:   len(packages),
		Total:   countDeclared(d),
	})
	result.Warnings = append(result.Warnings, moduleWarnings...)
	resolved.Packages = packages
	if opts.WithOptional {
		for _, p := range packages {
			for _, request := range p.Requirements {
				if p.Environment == server.EnvironmentMCDR {
					d.MCDR.Packages[request.Reference] = document.Requirement{
						Selector:    request.Selector,
						FilePattern: request.FilePattern,
						State:       requirementState(request.Enabled),
					}
				} else {
					if d.Server.Packages[p.Ecosystem] == nil {
						d.Server.Packages[p.Ecosystem] = map[string]document.Requirement{}
					}
					d.Server.Packages[p.Ecosystem][request.Reference] = document.Requirement{
						Selector:    request.Selector,
						FilePattern: request.FilePattern,
						State:       requirementState(request.Enabled),
					}
				}
			}
		}
		resolved.ManifestFingerprint, err = d.Fingerprint()
		if err != nil {
			return nil, err
		}
		opts.PublishManifest = true
	}
	return resolved, nil
}

// requirementState converts a recorded enabled flag to a declaration state.
func requirementState(enabled bool) document.RequirementState {
	if enabled {
		return document.RequirementEnabled
	}
	return document.RequirementDisabled
}
