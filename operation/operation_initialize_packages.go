package operation

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/mclucy/lucy/artifact"
	"github.com/mclucy/lucy/catalog"
	documentpkg "github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/install"
	"github.com/mclucy/lucy/resolve"
	serverpkg "github.com/mclucy/lucy/server"
	"github.com/mclucy/lucy/upstream"
	"github.com/mclucy/lucy/workspace"
)

// packageAdopter recognizes installed packages against the servers and
// ecosystems this workspace already loads. The file is the ownership unit:
// observation reports one entry per descriptor, so several entries can name
// one file, and adoption claims that path once. A manifest requirement names
// one project, so two different files that identify the same project cannot
// both be managed: the key would record only the last file while the receipt
// and fingerprint claim both. Conflicting projects stay unmanaged.
type packageAdopter struct {
	service  *Service
	root     string
	manifest *documentpkg.Manifest
	observed *workspace.Workspace
	served   []catalog.Ecosystem
	lookups  []upstream.HashLookup

	accepted  []acceptedPackage
	index     map[string]int
	conflicts map[string]bool

	target       resolve.Target
	moduleClaims moduleClaims
}

// acceptedPackage is one installed file adoption manages. The embedded
// release is the resolver input; PackageID and Mode complete the receipt
// entry. A conflict invalidates this record so the file contributes neither
// a receipt entry nor a resolver candidate. The record keeps its index while
// invalid, so the module claims of accepted files stay addressable.
type acceptedPackage struct {
	install.AdoptedRelease
	PackageID string
	Mode      uint32
	valid     bool
}

type moduleClaims map[resolve.ModuleIdentity]moduleClaim

// moduleClaim names the recorded package that answers one module identity.
type moduleClaim struct {
	index  int
	module *catalog.DescriptorModule
}

// A collision displaces a whole file, even if several identities overlap.
type moduleCollision struct {
	identity resolve.ModuleIdentity
	index    int
}

// adoptionProposal is one file's probe result. Probing reads the file and its
// upstream identity without mutating the adopter, so probes can run in
// parallel and apply in a deterministic order.
type adoptionProposal struct {
	pkg       workspace.DiscoveredPackage
	analysis  *artifact.Analysis
	ecosystem catalog.Ecosystem
	key       string
	reference string
	packageID string
	sha256    string
	mode      uint32
	candidate upstream.Candidate
	matched   bool
	modules   []catalog.DescriptorModule
	fatal     error
	warnings  []*importWarning
	// mapped marks a file whose local evidence is collected and which joins
	// the shared hash lookup.
	mapped bool
}

// adoptInstalledPackages adds requirements for the packages discovery
// identified and returns the ownership claims installation must record,
// together with the releases to select and the probes for the adoption report.
// Reuse earlier lookup outcomes so each file enters the provider chain once.
func (s *Service) adoptInstalledPackages(
	ctx context.Context,
	root string,
	manifest *documentpkg.Manifest,
	observed *workspace.Workspace,
	known map[string]upstream.Lookup,
) (
	packages []install.AdoptedPackage,
	releases []install.AdoptedRelease,
	proposals []adoptionProposal,
	err error,
) {
	mcdrVersion := ""
	if manifest.MCDR != nil {
		mcdrVersion = string(manifest.MCDR.Version)
	}
	adopter := &packageAdopter{
		service:   s,
		root:      root,
		manifest:  manifest,
		observed:  observed,
		served:    servedEcosystems(manifest, observed, catalog.EcosystemUnspecified),
		lookups:   s.source.HashLookups(),
		index:     map[string]int{},
		conflicts: map[string]bool{},
		target: resolve.Target{
			Product:     manifest.Server.Core.Product,
			Minecraft:   manifest.Server.Minecraft,
			CoreVersion: manifest.Server.Core.ProductVersion,
			MCDRVersion: mcdrVersion,
		},
		moduleClaims: moduleClaims{},
	}
	unique := uniquePackages(observed.Packages, adopter.served)
	proposals = make([]adoptionProposal, len(unique))
	parallelPackageProbes(ctx, len(unique), func(i int) {
		proposals[i] = adopter.prepare(unique[i])
	})
	if err := ctx.Err(); err != nil {
		return nil, nil, nil, err
	}
	// Unreadable local evidence invalidates the whole adoption, so this
	// check precedes every provider lookup.
	for _, proposal := range proposals {
		if proposal.fatal != nil {
			return nil, nil, nil, proposal.fatal
		}
	}
	resolutions := adopter.lookupReleases(ctx, proposals, known)
	if err := ctx.Err(); err != nil {
		return nil, nil, nil, err
	}
	parallelPackageProbes(ctx, len(proposals), func(i int) {
		adopter.complete(ctx, &proposals[i], resolutions[i])
	})
	if err := ctx.Err(); err != nil {
		return nil, nil, nil, err
	}
	for i := range proposals {
		if err := proposals[i].fatal; err != nil {
			return nil, nil, nil, err
		}
	}
	for _, proposal := range proposals {
		adopter.apply(proposal)
	}
	for _, path := range observed.UnidentifiedPackageFiles {
		if lookupErrors := lookupFailures(known[path]); len(lookupErrors) != 0 {
			adopter.warn(importWarningNone, "", "%v", incompleteHashLookupWarning("package", path, lookupErrors))
		}
	}
	// Derive the receipt entries and the resolver input from the accepted
	// records in one pass; an invalidated record contributes to neither.
	packages = make([]install.AdoptedPackage, 0, len(adopter.accepted))
	releases = make([]install.AdoptedRelease, 0, len(adopter.accepted))
	for _, accepted := range adopter.accepted {
		if !accepted.valid {
			continue
		}
		packages = append(packages, install.AdoptedPackage{
			Path:           accepted.Path,
			PackageID:      accepted.PackageID,
			ExpectedSHA256: accepted.SHA256,
			ExpectedMode:   accepted.Mode,
		})
		releases = append(releases, accepted.AdoptedRelease)
	}
	s.logger.Debug(
		"recognized existing packages",
		"count", len(packages),
		"present", len(observed.Packages),
	)
	return packages, releases, proposals, nil
}

// uniquePackages keeps one entry per file, preferring an ecosystem the server
// serves. Observation reports one entry per descriptor, so a jar carrying
// descriptors for several loaders would otherwise be claimed several times.
func uniquePackages(
	discovered []workspace.DiscoveredPackage,
	served []catalog.Ecosystem,
) []workspace.DiscoveredPackage {
	positions := make(map[string]int, len(discovered))
	unique := make([]workspace.DiscoveredPackage, 0, len(discovered))
	for _, p := range discovered {
		if p.Path == "" || !artifact.SupportsPath(p.Path) {
			continue
		}
		path := filepath.Clean(p.Path)
		position, seen := positions[path]
		if !seen {
			positions[path] = len(unique)
			unique = append(unique, p)
			continue
		}
		if slices.Contains(served, unique[position].ID.Ecosystem) {
			continue
		}
		if slices.Contains(served, p.ID.Ecosystem) {
			unique[position] = p
		}
	}
	return unique
}

// packageProbeLimit bounds concurrent package I/O during initialization and
// import. Probes read local descriptors and collect digests; one shared lookup
// then batches provider requests, so an unbounded fan-out over a large modpack
// cannot rate-limit them.
const packageProbeLimit = 8

func parallelPackageProbes(ctx context.Context, count int, run func(int)) {
	var next atomic.Int64
	var wg sync.WaitGroup
	for range min(count, packageProbeLimit) {
		wg.Go(func() {
			for ctx.Err() == nil {
				i := int(next.Add(1) - 1)
				if i >= count {
					return
				}
				run(i)
			}
		})
	}
	wg.Wait()
}

// prepare collects the local evidence a hash lookup needs. A file whose digest
// or metadata cannot be read fails adoption before any provider is queried, and
// a file MCDR owns or no mapper covers is never sent to the mappers.
func (a *packageAdopter) prepare(p workspace.DiscoveredPackage) adoptionProposal {
	proposal := adoptionProposal{pkg: p, analysis: a.observed.PackageAnalysis(p.Path)}
	if p.ID.Ecosystem == catalog.EcosystemMCDR || len(a.lookups) == 0 {
		return proposal
	}
	sha256, err := proposal.analysis.SHA256()
	if err != nil {
		proposal.fatal = fmt.Errorf("digest package %s: %w", p.Path, err)
		return proposal
	}
	info, err := os.Lstat(p.Path)
	if err != nil {
		proposal.fatal = fmt.Errorf("inspect package %s: %w", p.Path, err)
		return proposal
	}
	proposal.mapped = true
	proposal.sha256 = sha256
	proposal.mode = uint32(info.Mode().Perm())
	return proposal
}

// lookupReleases resolves the prepared files identification has not already
// resolved. A path an earlier pass resolved, including a clean miss or a
// provider failure, is reused as is, so each file enters the provider chain at
// most once. The remaining files share one batched lookup.
func (a *packageAdopter) lookupReleases(
	ctx context.Context,
	proposals []adoptionProposal,
	known map[string]upstream.Lookup,
) []upstream.Lookup {
	outcomes := make([]upstream.Lookup, len(proposals))
	for i := range outcomes {
		outcomes[i] = upstream.Miss{}
	}
	fingerprints := make([]upstream.ArtifactFingerprint, 0, len(proposals))
	positions := make([]int, 0, len(proposals))
	for i := range proposals {
		if !proposals[i].mapped {
			// MCDR uses its own catalogue to match releases, but can retain
			// failures from an earlier lookup without querying hash lookups.
			if failures := lookupFailures(known[proposals[i].pkg.Path]); len(failures) > 0 {
				outcomes[i] = upstream.Failed{Errors: failures}
			}
			continue
		}
		if outcome, ok := known[proposals[i].pkg.Path]; ok {
			outcomes[i] = outcome
			continue
		}
		positions = append(positions, i)
		fingerprints = append(fingerprints, proposals[i].analysis)
	}
	if len(fingerprints) == 0 {
		return outcomes
	}
	found := upstream.LookupArtifacts(ctx, fingerprints, a.lookups, nil)
	for j, position := range positions {
		outcomes[position] = found[j]
	}
	return outcomes
}

// complete turns one resolution into either an adopted release or the
// descriptor report that explains why the file stays unmanaged. A provider
// failure never excludes the file: another provider may still identify it, and
// otherwise the file is reported once.
func (a *packageAdopter) complete(
	ctx context.Context,
	proposal *adoptionProposal,
	outcome upstream.Lookup,
) {
	switch lookup := outcome.(type) {
	case upstream.Resolved:
		// A provider that identifies the file already answers its project,
		// version, and release, so descriptor inspection cannot add ownership.
		a.adoptMapped(ctx, proposal, lookup)
	case upstream.Miss:
		a.probeDescriptor(ctx, proposal, nil)
	case upstream.Failed:
		for _, providerErr := range lookup.Errors {
			a.service.logger.Debug(
				"artifact hash lookup failed",
				"path", proposal.pkg.Path,
				"provider", providerErr.Provider,
				"error", providerErr.Err,
			)
		}
		a.probeDescriptor(ctx, proposal, lookup.Errors)
	}
}

// lookupFailures reports the provider failures recorded for one artifact.
func lookupFailures(outcome upstream.Lookup) []upstream.ProviderError {
	failed, ok := outcome.(upstream.Failed)
	if !ok {
		return nil
	}
	return failed.Errors
}

// probeDescriptor classifies a file no provider identified. Adoption needs a
// release, so this path only explains why the file stays unmanaged.
func (a *packageAdopter) probeDescriptor(
	ctx context.Context,
	proposal *adoptionProposal,
	lookupErrors []upstream.ProviderError,
) {
	p := proposal.pkg
	ecosystem := p.ID.Ecosystem
	if ecosystem != catalog.EcosystemMCDR {
		if !slices.Contains(a.served, ecosystem) {
			var adopted bool
			ecosystem, adopted = servedEcosystemForFile(
				ctx, proposal.analysis, a.served, string(a.manifest.Server.Minecraft),
			)
			if !adopted {
				proposal.warnings = append(proposal.warnings, a.warning(
					importWarningNone, p.Path,
					"package %s is not managed by Lucy: the server does not load %s",
					p.Path, p.ID.Ecosystem,
				))
				return
			}
		}
	}
	proposal.ecosystem = ecosystem
	loader := a.target.DescriptorLoader(ecosystem)
	view, err := proposal.analysis.Descriptor(ctx, loader, string(a.manifest.Server.Minecraft))
	if err != nil {
		proposal.warnings = append(proposal.warnings, a.warning(
			importWarningNone, p.Path,
			"package %s is not managed by Lucy: could not read its descriptor: %v",
			p.Path, err,
		))
		return
	}
	if view.ClientOnly {
		proposal.warnings = append(proposal.warnings, a.warning(
			importWarningNone, p.Path,
			"package %s is not managed by Lucy: it is client-only for %s",
			p.Path, loader,
		))
		return
	}
	if len(view.Modules) == 0 {
		proposal.warnings = append(proposal.warnings, a.warning(
			importWarningNoServerModule, p.Path,
			"package %s is not managed by Lucy: its descriptor declares no server-side module",
			p.Path,
		))
		return
	}
	proposal.modules = view.Modules
	if ecosystem == catalog.EcosystemMCDR {
		a.probeMCDR(ctx, proposal, lookupErrors)
		return
	}
	if len(lookupErrors) != 0 {
		proposal.warnings = append(proposal.warnings, a.warning(
			importWarningNone, p.Path, "%v",
			incompleteHashLookupWarning("package", p.Path, lookupErrors),
		))
		return
	}
	proposal.warnings = append(proposal.warnings, a.warning(
		importWarningNoProvider, p.Path,
		"package %s is not managed by Lucy: no configured provider identifies its hash",
		p.Path,
	))
}

func (a *packageAdopter) probeMCDR(
	ctx context.Context,
	proposal *adoptionProposal,
	lookupErrors []upstream.ProviderError,
) {
	p := proposal.pkg
	moduleID := proposal.modules[0].ID
	if a.manifest.MCDR == nil {
		proposal.modules = nil
		proposal.warnings = append(proposal.warnings, a.warning(
			importWarningNone, p.Path,
			"plugin %s is not managed by Lucy: MCDReforged is not configured",
			p.Path,
		))
		return
	}
	pluginDirectory := filepath.Join(a.root, a.manifest.MCDR.Directory, "plugins")
	if filepath.Clean(filepath.Dir(p.Path)) != filepath.Clean(pluginDirectory) {
		proposal.modules = nil
		proposal.warnings = append(proposal.warnings, a.warning(
			importWarningNone, p.Path,
			"plugin %s is not managed by Lucy: MCDReforged loads it outside its plugins directory",
			filepath.Base(p.Path),
		))
		return
	}
	candidates, err := a.service.source.Candidates(
		ctx, catalog.ProviderMCDR, moduleID,
		string(a.manifest.Server.Minecraft), catalog.EcosystemMCDR,
	)
	if err != nil {
		proposal.warnings = append(proposal.warnings, a.warning(
			importWarningNone, p.Path,
			"plugin %s is not managed by Lucy: MCDReforged catalogue lookup failed: %v",
			p.Path, err,
		))
		return
	}
	sha256, err := proposal.analysis.SHA256()
	if err != nil {
		proposal.fatal = fmt.Errorf("digest package %s: %w", p.Path, err)
		return
	}
	for _, candidate := range candidates {
		if !strings.EqualFold(candidate.Hashes["sha256"], sha256) {
			continue
		}
		info, err := os.Lstat(p.Path)
		if err != nil {
			proposal.fatal = fmt.Errorf("inspect package %s: %w", p.Path, err)
			return
		}
		packageID := "mcdr:" + candidate.ProjectID
		proposal.key = packageKey(catalog.EcosystemMCDR, packageID)
		proposal.packageID = packageID
		proposal.reference = packageID
		proposal.sha256 = sha256
		proposal.mode = uint32(info.Mode().Perm())
		proposal.candidate = candidate
		proposal.matched = true
		return
	}
	if len(lookupErrors) != 0 {
		proposal.warnings = append(proposal.warnings, a.warning(
			importWarningNone, p.Path, "%v",
			incompleteHashLookupWarning("plugin", p.Path, lookupErrors),
		))
		return
	}
	proposal.warnings = append(proposal.warnings, a.warning(
		importWarningNone, p.Path,
		"plugin %s is not managed by Lucy: no listed release matches its bytes",
		p.Path,
	))
}

func incompleteHashLookupWarning(kind, path string, failures []upstream.ProviderError) error {
	reasons := make([]string, len(failures))
	for i, failure := range failures {
		reasons[i] = failure.Error()
	}
	return fmt.Errorf("%s %s is not managed by Lucy: the provider hash lookup did not finish: %s", kind, path, strings.Join(reasons, "; "))
}

// The hash match supplies the release. A loader label mismatch is advisory
// when the installed file declares a server-visible module.
func (a *packageAdopter) adoptMapped(
	ctx context.Context,
	proposal *adoptionProposal,
	resolution upstream.Resolved,
) {
	p := proposal.pkg
	release := resolution.Release
	provider := resolution.Provider
	ecosystem, local := a.descriptorEcosystem(ctx, p, proposal.analysis)
	if !local {
		served, ok := a.releaseEcosystem(p, release)
		if !ok {
			a.loaderMismatch(proposal, provider, release, a.serverEcosystem())
			return
		}
		ecosystem = served
	}
	loader := a.target.DescriptorLoader(ecosystem)
	view, err := proposal.analysis.Descriptor(ctx, loader, string(a.manifest.Server.Minecraft))
	loaderMismatch := !release.SupportsLoader(ecosystem)
	if err != nil {
		proposal.warnings = append(proposal.warnings, a.warning(
			importWarningNone, p.Path,
			"package %s is not managed by Lucy: could not read its descriptor: %v",
			p.Path, err,
		))
		return
	}
	if view.ClientOnly {
		proposal.warnings = append(proposal.warnings, a.warning(
			importWarningNone, p.Path,
			"package %s is not managed by Lucy: it is client-only for %s",
			p.Path, loader,
		))
		return
	}
	if loaderMismatch {
		a.loaderMismatch(proposal, provider, release, ecosystem)
		if !view.Known {
			return
		}
	}
	if len(view.Modules) == 0 {
		// A descriptor without a server module is not evidence the server
		// can load the file; resolution cannot satisfy the locked build.
		proposal.warnings = append(proposal.warnings, a.warning(
			importWarningNone, p.Path,
			"package %s is not managed by Lucy: its descriptor declares no server-side module",
			p.Path,
		))
		return
	}
	proposal.ecosystem = ecosystem
	proposal.modules = view.Modules
	if release.Candidate.ProjectID == "" {
		proposal.warnings = append(proposal.warnings, a.warning(
			importWarningNone, p.Path,
			"package %s matched %s but its release has no project ID",
			p.Path, provider,
		))
		return
	}
	if release.Candidate.URL == "" {
		// A lock needs a source for replay when its store object is missing.
		proposal.warnings = append(proposal.warnings, a.warning(
			importWarningNone, p.Path,
			"package %s matched %s but its release has no download URL",
			p.Path, provider,
		))
		return
	}
	candidate := release.Candidate
	if !release.Supports(string(a.manifest.Server.Minecraft), ecosystem) {
		if !loaderMismatch {
			proposal.warnings = append(proposal.warnings, a.warning(
				importWarningNone, p.Path,
				"package %s: %s lists release %s for another server; adopting the installed file",
				p.Path, provider, release.Ref.Version,
			))
		}
		candidate.Knowledge |= upstream.KnowledgeCompatibilityUnknown
	}
	providerName := string(provider)
	proposal.reference = providerName + ":" + release.Ref.Name.String()
	proposal.packageID = providerName + ":" + candidate.ProjectID
	proposal.key = packageKey(ecosystem, proposal.packageID)
	proposal.candidate = candidate
	proposal.matched = true
}

// descriptorEcosystem reports the served loader whose descriptor the file
// carries. The file's own descriptor ecosystem wins; a file the server has no
// descriptor for (a bridged Fabric jar) is tried with each served loader.
func (a *packageAdopter) descriptorEcosystem(
	ctx context.Context,
	p workspace.DiscoveredPackage,
	analysis *artifact.Analysis,
) (catalog.Ecosystem, bool) {
	if slices.Contains(a.served, p.ID.Ecosystem) &&
		p.ID.Ecosystem != catalog.EcosystemMCDR {
		return p.ID.Ecosystem, true
	}
	return servedEcosystemForFile(
		ctx, analysis, a.served, string(a.manifest.Server.Minecraft),
	)
}

// serverEcosystem names the loader a warning should attribute the server to.
func (a *packageAdopter) serverEcosystem() catalog.Ecosystem {
	product := catalog.Ecosystem(a.manifest.Server.Core.Product)
	if product != catalog.EcosystemUnspecified && product != catalog.EcosystemMinecraft {
		return product
	}
	for _, ecosystem := range a.served {
		if ecosystem != catalog.EcosystemMCDR {
			return ecosystem
		}
	}
	if product != catalog.EcosystemUnspecified {
		return product
	}
	return catalog.EcosystemMinecraft
}

// loaderMismatch reports a release whose loader labels do not include the
// loader the server runs. The message is reporting only: a local descriptor
// that proves the file loads still lets adoption manage it.
func (a *packageAdopter) loaderMismatch(
	proposal *adoptionProposal,
	provider catalog.Provider,
	release upstream.Release,
	ecosystem catalog.Ecosystem,
) {
	proposal.warnings = append(proposal.warnings, a.warning(
		importWarningLoaderMismatch,
		proposal.pkg.Path,
		"package %s matched %s but its release targets %s while the server runs %s",
		proposal.pkg.Path, provider, strings.Join(release.Loaders, ", "), ecosystem,
	))
}

// releaseEcosystem selects the served ecosystem a release belongs to. The
// file's descriptor ecosystem wins when the server serves it; otherwise the
// release's loader labels decide. A release with no recognized loader labels
// belongs to any served ecosystem.
func (a *packageAdopter) releaseEcosystem(
	p workspace.DiscoveredPackage,
	release upstream.Release,
) (catalog.Ecosystem, bool) {
	if slices.Contains(a.served, p.ID.Ecosystem) && release.SupportsLoader(p.ID.Ecosystem) {
		return p.ID.Ecosystem, true
	}
	for _, ecosystem := range a.served {
		if ecosystem != catalog.EcosystemMCDR && release.SupportsLoader(ecosystem) {
			return ecosystem, true
		}
	}
	return catalog.EcosystemUnspecified, false
}

func (a *packageAdopter) apply(proposal adoptionProposal) {
	for _, warning := range proposal.warnings {
		a.observed.Warnings = append(a.observed.Warnings, warning)
		a.service.logger.Debug("package adoption warning", "message", warning.message)
	}
	if !proposal.matched {
		return
	}
	if a.conflicts[proposal.key] {
		a.warn(
			importWarningNone, "",
			"package %s is not managed by Lucy: several installed files identify the same project",
			proposal.pkg.Path,
		)
		return
	}
	if _, exists := a.index[proposal.key]; exists {
		prior := a.markConflict(proposal.key)
		a.warn(
			importWarningNone, "",
			"package %s is not managed by Lucy: installed jars %s and %s identify the same project",
			proposal.reference, prior, proposal.pkg.Path,
		)
		return
	}
	if len(proposal.modules) > 0 && a.resolveModuleCollisions(proposal) {
		return
	}
	requirement := documentpkg.Requirement{Selector: proposal.candidate.Version}
	if proposal.ecosystem == catalog.EcosystemMCDR {
		a.manifest.MCDR.Packages[proposal.reference] = requirement
	} else {
		a.requirePackageMap(proposal.ecosystem)[proposal.reference] = requirement
	}
	a.record(proposal)
}

// proposalEnvironment scopes a proposal's module identities like the
// resolver's packages.
func proposalEnvironment(proposal adoptionProposal) serverpkg.Environment {
	if proposal.ecosystem == catalog.EcosystemMCDR {
		return serverpkg.EnvironmentMCDR
	}
	return serverpkg.EnvironmentServer
}

// Adoption and the installed graph use the same file precedence, but the
// latter also includes files that no provider identified. A file must win
// every native identity before it can displace any earlier file. The loader
// selects bundled modules separately.
func (claims moduleClaims) selectFile(
	target resolve.Target,
	proposal *adoptionProposal,
	index int,
) ([]moduleCollision, bool) {
	environment := proposalEnvironment(*proposal)
	displaced := []moduleCollision{}
	for i := range proposal.modules {
		module := &proposal.modules[i]
		if module.NestedPath != "" {
			continue
		}
		for _, identity := range target.ModuleIdentityKeys(environment, module.Ecosystem, *module) {
			prior, claimed := claims[identity]
			if !claimed {
				continue
			}
			collision := moduleCollision{identity: identity, index: prior.index}
			if resolve.ModuleOrder(*prior.module, *module) >= 0 {
				return []moduleCollision{collision}, false
			}
			if !slices.ContainsFunc(displaced, func(c moduleCollision) bool { return c.index == prior.index }) {
				displaced = append(displaced, collision)
			}
		}
	}
	for i := range proposal.modules {
		module := &proposal.modules[i]
		if module.NestedPath != "" {
			continue
		}
		for _, identity := range target.ModuleIdentityKeys(environment, module.Ecosystem, *module) {
			claims[identity] = moduleClaim{index: index, module: module}
		}
	}
	return displaced, true
}

// resolveModuleCollisions keeps one file for each module identity. It reports
// whether the proposal loses an identity and must stay unmanaged.
func (a *packageAdopter) resolveModuleCollisions(proposal adoptionProposal) bool {
	collisions, selected := a.moduleClaims.selectFile(a.target, &proposal, len(a.accepted))
	for _, collision := range collisions {
		prior := a.accepted[collision.index].Path
		loser, winner := proposal.pkg.Path, prior
		if selected {
			a.unclaim(collision.index)
			loser, winner = prior, proposal.pkg.Path
		}
		a.warnModuleCollision(
			loser, winner, collision.identity, proposal.ecosystem,
		)
	}
	return !selected
}

// warnModuleCollision reports one file left unmanaged because another file
// provides the same module identity.
func (a *packageAdopter) warnModuleCollision(
	loserPath string,
	winnerPath string,
	identity resolve.ModuleIdentity,
	ecosystem catalog.Ecosystem,
) {
	impact := fmt.Sprintf("%s rejects duplicate module IDs", ecosystem)
	if ecosystem == catalog.EcosystemMCDR {
		impact = "MCDReforged loads both plugins under the same ID"
	}
	a.warn(
		importWarningNone, "",
		"package %s is not managed by Lucy: it declares %s module %q, which %s already provides; %s. To keep it instead, remove %s and run `lucy add <file>`.",
		loserPath, ecosystem, identity.ID, winnerPath, impact, winnerPath,
	)
}

// unclaim invalidates a recorded package and removes its project index,
// module claims, and requirement.
func (a *packageAdopter) unclaim(index int) {
	if index < 0 || index >= len(a.accepted) {
		return
	}
	accepted := &a.accepted[index]
	if !accepted.valid {
		return
	}
	accepted.valid = false
	delete(a.index, packageKey(accepted.Ecosystem, accepted.PackageID))
	if accepted.Ecosystem == catalog.EcosystemMCDR {
		delete(a.manifest.MCDR.Packages, accepted.Reference)
	} else {
		delete(a.manifest.Server.Packages[accepted.Ecosystem], accepted.Reference)
	}
	a.moduleClaims.drop(index)
}

func (claims moduleClaims) drop(index int) {
	maps.DeleteFunc(claims, func(_ resolve.ModuleIdentity, claim moduleClaim) bool {
		return claim.index == index
	})
}

// markConflict invalidates a project key, removes its earlier claim, and
// returns the path that claim had recorded.
func (a *packageAdopter) markConflict(key string) string {
	a.conflicts[key] = true
	index, exists := a.index[key]
	if !exists {
		return ""
	}
	prior := a.accepted[index].Path
	a.unclaim(index)
	return prior
}

func (a *packageAdopter) record(proposal adoptionProposal) {
	index := len(a.accepted)
	a.index[proposal.key] = index
	a.accepted = append(a.accepted, acceptedPackage{
		AdoptedRelease: install.AdoptedRelease{
			Reference: proposal.reference,
			Ecosystem: proposal.ecosystem,
			Candidate: proposal.candidate,
			Path:      proposal.pkg.Path,
			SHA256:    proposal.sha256,
			Analysis:  proposal.analysis,
		},
		PackageID: proposal.packageID,
		Mode:      proposal.mode,
		valid:     true,
	})
}

func (a *packageAdopter) requirePackageMap(
	ecosystem catalog.Ecosystem,
) map[string]documentpkg.Requirement {
	if a.manifest.Server.Packages[ecosystem] == nil {
		a.manifest.Server.Packages[ecosystem] = map[string]documentpkg.Requirement{}
	}
	return a.manifest.Server.Packages[ecosystem]
}

func packageKey(ecosystem catalog.Ecosystem, packageID string) string {
	return string(ecosystem) + "\x00" + packageID
}

func installedPackages(
	root string,
	observed *workspace.Workspace,
	proposals []adoptionProposal,
	target resolve.Target,
) []documentpkg.Package {
	claims := make(moduleClaims, len(proposals))
	installed := make([]documentpkg.Package, 0, len(proposals))
	for i := range proposals {
		proposal := &proposals[i]
		if len(proposal.modules) == 0 {
			continue
		}
		filename := displayPath(root, proposal.pkg.Path)
		collisions, selected := claims.selectFile(target, proposal, len(installed))
		for _, collision := range collisions {
			prior := &installed[collision.index]
			observed.Warnings = append(observed.Warnings, fmt.Errorf(
				"check installed modules: duplicate native module %s in %s and %s",
				collision.identity.ID, filename, prior.Filename,
			))
			if selected {
				claims.drop(collision.index)
				prior.Modules = nil
			}
		}
		if !selected {
			continue
		}
		installed = append(installed, documentpkg.Package{
			Environment: proposalEnvironment(*proposal),
			Ecosystem:   proposal.ecosystem,
			Filename:    filename,
			Provider:    proposal.candidate.Provider,
			ProjectID:   proposal.candidate.ProjectID,
			Modules:     proposal.modules,
		})
	}
	// Keep claim indexes stable until all files have been compared.
	return slices.DeleteFunc(installed, func(p documentpkg.Package) bool { return len(p.Modules) == 0 })
}

// The resolver uses the published filename, which can differ from the
// installed path. Files without a project identity must stay distinct.
type adoptionProblemKey struct {
	requester resolve.ModuleIdentity
	provider  catalog.Provider
	project   string
	filename  string
	message   string
}

func adoptionProblem(target resolve.Target, problem resolve.ModuleProblem) adoptionProblemKey {
	key := adoptionProblemKey{
		requester: target.ModuleIdentity(problem.Environment, problem.Ecosystem, problem.RequiredBy),
		provider:  problem.Provider,
		project:   problem.ProjectID,
		message:   problem.Message,
	}
	if problem.ProjectID == "" {
		key.filename = problem.Filename
	}
	return key
}

// Evaluate with the resolved core and loader, even when a replay supplied no warnings.
func reportAdoptionWarnings(
	root string,
	observed *workspace.Workspace,
	proposals []adoptionProposal,
	resolution *install.Result,
) {
	target := targetFromLock(resolution.Resolved)
	installed := installedPackages(
		root, observed, proposals, target,
	)
	_, problems, err := resolve.EvaluateModules(installed, target)
	if err != nil {
		// An ambiguous installed graph cannot establish that a module is absent.
		observed.Warnings = append(observed.Warnings, fmt.Errorf("check installed modules: %w", err))
		observed.Warnings = append(observed.Warnings, resolution.Warnings...)
		return
	}
	reported := make(map[resolve.ModuleIdentity][]*missingModuleWarning)
	reportedProblems := map[adoptionProblemKey]bool{}
	for _, problem := range problems {
		if len(problem.Missing) == 0 || problem.Selected != "" {
			observed.Warnings = append(observed.Warnings, problem)
			if len(resolution.Warnings) != 0 {
				reportedProblems[adoptionProblem(target, problem)] = true
			}
			continue
		}
		key, ids := missingIdentities(target, problem)
		group := findMissingGroup(reported[key], ids)
		if group == nil {
			group = &missingModuleWarning{ids: ids}
			reported[key] = append(reported[key], group)
			observed.Warnings = append(observed.Warnings, group)
		}
		if !slices.Contains(group.paths, problem.Filename) {
			group.paths = append(group.paths, problem.Filename)
		}
		group.problems = append(group.problems, problem)
	}
	for _, warning := range resolution.Warnings {
		if problem, ok := errors.AsType[resolve.ModuleProblem](warning); ok {
			if len(problem.Missing) != 0 && problem.Selected == "" {
				key, ids := missingIdentities(target, problem)
				if findMissingGroup(reported[key], ids) != nil {
					continue
				}
			} else if reportedProblems[adoptionProblem(target, problem)] {
				continue
			}
		}
		observed.Warnings = append(observed.Warnings, warning)
	}
}

// Alternatives form one requirement. A separate requirement for just one
// of them must not hide the others.
func missingIdentities(target resolve.Target, problem resolve.ModuleProblem) (resolve.ModuleIdentity, []string) {
	key := target.ModuleIdentity(problem.Environment, problem.Ecosystem, problem.Missing[0])
	if len(problem.Missing) == 1 && key.ID == problem.Missing[0] {
		return key, problem.Missing
	}
	ids := make([]string, len(problem.Missing))
	ids[0] = key.ID
	for i, id := range problem.Missing[1:] {
		ids[i+1] = target.ModuleIdentity(problem.Environment, problem.Ecosystem, id).ID
	}
	slices.Sort(ids)
	key.ID = ids[0]
	return key, slices.Compact(ids)
}

func findMissingGroup(groups []*missingModuleWarning, ids []string) *missingModuleWarning {
	for _, group := range groups {
		if slices.Equal(group.ids, ids) {
			return group
		}
	}
	return nil
}

type missingModuleWarning struct {
	ids      []string
	paths    []string
	problems []error
}

func (w *missingModuleWarning) Unwrap() []error { return w.problems }

func (w *missingModuleWarning) Error() string {
	noun, verb := "files", "require"
	if len(w.paths) == 1 {
		noun, verb = "file", "requires"
	}
	return fmt.Sprintf(
		"%d installed %s %s module %s, but no installed file provides it (%s)",
		len(w.paths), noun, verb, strings.Join(w.ids, " or "), strings.Join(w.paths[:min(len(w.paths), 3)], ", "),
	)
}

// firstExamples keeps at most limit distinct paths for a summarized warning.
func firstExamples(paths []string, limit int) []string {
	examples := make([]string, 0, limit)
	for _, path := range paths {
		if slices.Contains(examples, path) {
			continue
		}
		if len(examples) == limit {
			break
		}
		examples = append(examples, path)
	}
	return examples
}

// displayPath reports a path relative to the workspace, so warnings never leak
// the staging directory.
func displayPath(root, path string) string {
	if path == "" {
		return ""
	}
	relative, err := filepath.Rel(root, path)
	if err != nil {
		return filepath.ToSlash(path)
	}
	return filepath.ToSlash(relative)
}

// warning builds a warning whose message and example path are relative to the
// workspace. It does not record the warning, so a parallel probe can hand it to
// the sequential apply pass.
func (a *packageAdopter) warning(kind importWarningKind, path, format string, args ...any) *importWarning {
	message := fmt.Sprintf(format, args...)
	if a.root != "" {
		message = strings.ReplaceAll(message, a.root+string(filepath.Separator), "")
	}
	return &importWarning{kind: kind, path: displayPath(a.root, path), message: message}
}

// warn records one adoption warning on the observed workspace.
func (a *packageAdopter) warn(kind importWarningKind, path, format string, args ...any) {
	warning := a.warning(kind, path, format, args...)
	a.observed.Warnings = append(a.observed.Warnings, warning)
	a.service.logger.Debug("package adoption warning", "message", warning.message)
}
