package cli

import (
	"path/filepath"
	"strings"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/depgraph"
	documentpkg "github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/internal/union"
	serverpkg "github.com/mclucy/lucy/server"
	versionpkg "github.com/mclucy/lucy/version"
	"github.com/mclucy/lucy/workspace"
	"github.com/mclucy/lucy/workspace/discovery"
)

const (
	statusDocumentSchema = 1
	statusDocumentKind   = "status"

	statusSourceLive  = "live"
	statusSourceLock  = "lock"
	statusSourceEmpty = "empty"

	statusActivityRunning = "running"
	statusActivityStopped = "stopped"
	statusActivityUnknown = "unknown"

	statusErrorLockMissing     = "status.lock_missing"
	statusErrorReadFailed      = "status.read_failed"
	statusErrorSelectionFailed = "status.selection_failed"
)

// statusDocument is the one wire format every status source produces. Entries
// are never folded here; the human renderer bounds its own view.
type statusDocument struct {
	Schema   int          `json:"schema"`
	Kind     string       `json:"kind"`
	Root     string       `json:"root"`
	Name     string       `json:"name"`
	Source   statusSource `json:"source"`
	Warnings []string     `json:"warnings"`
}

// statusSource names the evidence one status document reports.
//
//sumtype:decl
type statusSource interface{ isStatusSource() }

// statusLive reports a server observed on disk.
type statusLive struct {
	Server   statusServer      `json:"server"`
	Packages []statusPackage   `json:"packages"`
	Worlds   []workspace.World `json:"worlds,omitzero"`
	MCDR     statusMCDR        `json:"mcdr,omitzero"`
}

// statusLocked reports the facts lucy-lock.yaml persists.
type statusLocked struct {
	Server   statusServer    `json:"server"`
	Packages []statusPackage `json:"packages"`
	MCDR     statusMCDR      `json:"mcdr,omitzero"`
}

// statusEmpty reports a workspace where no server was found. Discovered
// packages, worlds and MCDReforged may still exist without a selected runtime.
type statusEmpty struct {
	Packages []statusPackage   `json:"packages"`
	Worlds   []workspace.World `json:"worlds,omitzero"`
	MCDR     statusMCDR        `json:"mcdr,omitzero"`
}

func (statusLive) isStatusSource()   {}
func (statusLocked) isStatusSource() {}
func (statusEmpty) isStatusSource()  {}

var statusSources = union.New([]union.Variant[statusSource]{
	{Kind: statusSourceLive, Zero: statusLive{}},
	{Kind: statusSourceLock, Zero: statusLocked{}},
	{Kind: statusSourceEmpty, Zero: statusEmpty{}},
}...)

type statusServer struct {
	Product              statusProduct     `json:"product"`
	Minecraft            string            `json:"minecraft"`
	Activity             string            `json:"activity"`
	Components           []statusComponent `json:"components"`
	CompatibleEcosystems []statusEcosystem `json:"compatible_ecosystems"`
	PackageDirectories   []string          `json:"package_directories"`
}

type statusProduct struct {
	Name      string `json:"name"`
	Version   string `json:"version"`
	Ecosystem string `json:"ecosystem"`
}

type statusComponent struct {
	Name      string `json:"name"`
	Version   string `json:"version"`
	Provider  string `json:"provider"`
	Ecosystem string `json:"ecosystem"`
}

type statusEcosystem struct {
	Ecosystem     string `json:"ecosystem"`
	Compatibility string `json:"compatibility"`
}

type statusPackage struct {
	Name        string `json:"name"`
	Version     string `json:"version"`
	Provider    string `json:"provider"`
	Ecosystem   string `json:"ecosystem"`
	Environment string `json:"environment"`
	Path        string `json:"path"`
}

type statusMCDR struct {
	Directory string `json:"directory"`
	Version   string `json:"version"`
}

// unpack projects the selected source onto the facts every renderer reads.
func (d statusDocument) unpack() (
	server *statusServer,
	packages []statusPackage,
	mcdr *statusMCDR,
	worlds []workspace.World,
) {
	var source statusMCDR
	switch value := d.Source.(type) {
	case statusLive:
		server, packages, source = &value.Server, value.Packages, value.MCDR
		worlds = value.Worlds
	case statusLocked:
		server, packages, source = &value.Server, value.Packages, value.MCDR
	case statusEmpty:
		packages, source = value.Packages, value.MCDR
		worlds = value.Worlds
	}
	if source != (statusMCDR{}) {
		mcdr = &source
	}
	return server, packages, mcdr, worlds
}

func (d statusDocument) server() *statusServer {
	server, _, _, _ := d.unpack()
	return server
}

func (d statusDocument) packages() []statusPackage {
	_, packages, _, _ := d.unpack()
	return packages
}

func (d statusDocument) mcdr() *statusMCDR {
	_, _, mcdr, _ := d.unpack()
	return mcdr
}

func newStatusDocument(root string) statusDocument {
	return statusDocument{
		Schema:   statusDocumentSchema,
		Kind:     statusDocumentKind,
		Root:     root,
		Warnings: []string{},
	}
}

// A missing or unreadable manifest leaves the name absent; status still
// reports the rest of the workspace.
func statusNameFromManifest(root string) string {
	manifest, err := documentpkg.ManifestFile(root).Read()
	if err != nil {
		return ""
	}
	return manifest.Name
}

func newLiveStatusDocument(
	observed *workspace.Workspace,
	root string,
	worlds []workspace.World,
) statusDocument {
	document := newStatusDocument(root)
	if observed == nil {
		document.Source = statusEmpty{Packages: statusPackages(root, nil)}
		return document
	}
	// Discovery returns server-relative paths. Status uses the workspace
	// root, which may be above a wrapper's working directory.
	if observed.ServerDir != root {
		for _, world := range worlds {
			for i, dir := range world.Directories {
				world.Directories[i] = statusRelativePath(root, filepath.Join(observed.ServerDir, dir))
			}
		}
	}
	selection := observed.Runtime()
	if selection == nil {
		document.Source = statusEmpty{
			Packages: statusPackagesFromObservation(observed.Packages, nil, root),
			Worlds:   worlds,
			MCDR:     statusMCDRObserved(observed, root),
		}
		return document
	}
	document.Source = statusLive{
		Server: statusServerObserved(
			observed,
			selection,
			root,
			worlds,
		),
		Packages: statusPackagesFromObservation(observed.Packages, selection, root),
		Worlds:   worlds,
		MCDR:     statusMCDRObserved(observed, root),
	}
	return document
}

func statusObservedActivity(observed *workspace.Workspace, worlds []workspace.World) string {
	for _, world := range worlds {
		if !world.Primary {
			continue
		}
		if world.Running {
			return statusActivityRunning
		}
		return statusActivityStopped
	}
	// A listing can fail even when the primary lock is readable.
	running, err := workspace.CheckRunningAt(observed.ServerDir)
	if err != nil {
		return statusActivityUnknown
	}
	if running {
		return statusActivityRunning
	}
	return statusActivityStopped
}

// statusServerObserved maps a live selection onto the wire server facts.
func statusServerObserved(
	observed *workspace.Workspace,
	selection *discovery.Selected,
	root string,
	worlds []workspace.World,
) statusServer {
	return statusServer{
		Product:              statusProductObserved(selection, observed.ApplicableLock()),
		Minecraft:            selection.MinecraftVersion().String(),
		Activity:             statusObservedActivity(observed, worlds),
		Components:           statusComponents(statusRuntimeComponents(selection)),
		CompatibleEcosystems: statusCompatibleEcosystems(observed.ServedEcosystems()),
		PackageDirectories:   statusRelativePaths(root, observed.PackageDirs()),
	}
}

// statusProductObserved reports the catalogued product identity rather than
// the observed artifact identity. A launcher that records its full filename as
// its version still reports the short product name. Paperclip carries no build
// number, and an installed core may be renamed, so an unproven version falls
// back to the build the lock adopted.
func statusProductObserved(
	selection *discovery.Selected,
	lock *documentpkg.Lock,
) statusProduct {
	if selection == nil || selection.Installation == nil {
		return statusProduct{}
	}
	identity := selection.Installation.Identity
	primary := identity.PrimaryRef()
	name := primary.Name.String()
	ecosystem := primary.Ecosystem
	if match, ok := serverpkg.NormalizeProduct(primary); ok {
		name = match.Product.String()
		if ecosystem == catalog.EcosystemUnspecified {
			ecosystem = match.Ecosystem
		}
	}
	if ecosystem == catalog.EcosystemUnspecified {
		ecosystem = identity.Ecosystem()
	}
	product := statusProduct{
		Name:      name,
		Version:   primary.Version.String(),
		Ecosystem: ecosystem.String(),
	}
	if product.Version != "" && product.Version != versionpkg.Unknown.String() {
		return product
	}
	// The lock states the build version only for the runtime its declaration
	// selected. An inferred or explicitly chosen installation answers for
	// itself, so an unproven version stays unknown there.
	if selection.Source == discovery.SourceDeclared && lock != nil &&
		lock.Server.CoreVersion != "" {
		product.Version = lock.Server.CoreVersion.String()
	}
	return product
}

// statusRuntimeComponents reports the versioned components the selected
// runtime declares, including Minecraft.
func statusRuntimeComponents(
	selection *discovery.Selected,
) []catalog.VersionedRef {
	if selection == nil || selection.Installation == nil {
		return nil
	}
	return selection.Installation.Identity.RuntimeComponents()
}

func statusComponents(
	components []catalog.VersionedRef,
) []statusComponent {
	result := make([]statusComponent, 0, len(components))
	for _, component := range components {
		provider := ""
		if component.Provider != catalog.ProviderUnspecified {
			provider = component.Provider.String()
		}
		result = append(result, statusComponent{
			Name:      component.Name.String(),
			Version:   component.Version.String(),
			Provider:  provider,
			Ecosystem: component.Ecosystem.String(),
		})
	}
	return result
}

func statusCompatibleEcosystems(
	offers []workspace.ServedEcosystem,
) []statusEcosystem {
	result := make([]statusEcosystem, 0, len(offers))
	for _, offer := range offers {
		result = append(result, statusEcosystem{
			Ecosystem:     offer.Ecosystem.String(),
			Compatibility: string(offer.Compatibility),
		})
	}
	return result
}

// statusPackageFacts are the source-neutral facts of one content package.
type statusPackageFacts struct {
	Ref         catalog.VersionedRef
	Environment serverpkg.Environment
	Path        string
}

// statusPackages maps source-neutral package facts onto the wire document.
func statusPackages(root string, facts []statusPackageFacts) []statusPackage {
	result := make([]statusPackage, 0, len(facts))
	for _, fact := range facts {
		result = append(result, statusPackage{
			Name:        fact.Ref.Name.String(),
			Version:     fact.Ref.Version.String(),
			Provider:    fact.Ref.Provider.String(),
			Ecosystem:   fact.Ref.Ecosystem.String(),
			Environment: string(fact.Environment),
			Path:        statusRelativePath(root, fact.Path),
		})
	}
	return result
}

// statusPackagesFromObservation projects installed content packages. Runtime
// components belong in the server document, and server products are not
// content packages, so both are excluded from the package list.
func statusPackagesFromObservation(
	packages []workspace.DiscoveredPackage,
	selection *discovery.Selected,
	root string,
) []statusPackage {
	facts := make([]statusPackageFacts, 0, len(packages))
	runtimeComponents := map[string]struct{}{}
	if selection != nil {
		for _, component := range statusRuntimeComponents(selection) {
			runtimeComponents[component.StringBase()] = struct{}{}
		}
	}
	for _, pkg := range packages {
		if _, isComponent := runtimeComponents[pkg.ID.StringBase()]; isComponent {
			continue
		}
		if serverpkg.IsProduct(pkg.ID) {
			continue
		}
		environment := serverpkg.EnvironmentServer
		if pkg.ID.Ecosystem == catalog.EcosystemMCDR {
			environment = serverpkg.EnvironmentMCDR
		}
		facts = append(facts, statusPackageFacts{
			Ref:         pkg.ID,
			Environment: environment,
			Path:        pkg.Path,
		})
	}
	return statusPackages(root, facts)
}

// statusMCDRObserved reports the wrapper the workspace exposes. MCDReforged is
// provisioned locally, so a missing global executable leaves the observation
// unknown; the lock carries the managed version and directory.
func statusMCDRObserved(
	observed *workspace.Workspace,
	root string,
) statusMCDR {
	mcdr := statusMCDR{}
	if observed != nil && observed.Wrappers != nil {
		mcdr = statusMCDR{
			Directory: statusRelativePath(root, root),
			Version:   observed.Wrappers.Version.String(),
		}
	}
	if mcdr.Version != "" && mcdr.Version != versionpkg.Unknown.String() {
		return mcdr
	}
	if observed == nil || observed.Wrappers == nil {
		return mcdr
	}
	lock := observed.ApplicableLock()
	if lock == nil || lock.MCDR == nil {
		return mcdr
	}
	return statusMCDR{
		Directory: statusRelativePath(root, lock.MCDR.Directory),
		Version:   lock.MCDR.Version.String(),
	}
}

func newLockStatusDocument(
	root string,
	lock *documentpkg.Lock,
) statusDocument {
	document := newStatusDocument(root)
	document.Source = statusLocked{
		Server: statusServer{
			Product: statusProduct{
				Name:      lock.Server.Product.String(),
				Version:   lock.Server.CoreVersion.String(),
				Ecosystem: statusLockProductEcosystem(lock).String(),
			},
			Minecraft:            lock.Server.Minecraft.String(),
			Activity:             statusActivityUnknown,
			Components:           statusComponents(statusLockComponents(lock)),
			CompatibleEcosystems: statusCompatibleEcosystems(statusLockCompatibleEcosystems(lock)),
			PackageDirectories:   statusLockPackageDirectories(root, lock),
		},
		Packages: statusPackagesFromLock(root, lock),
		MCDR:     statusMCDRFromLock(root, lock),
	}
	return document
}

// statusLockComponents reports the runtime components the lock proves. The
// lock records the core version and the Minecraft version, so loader cores
// contribute their loader component exactly as live selection does.
func statusLockComponents(lock *documentpkg.Lock) []catalog.VersionedRef {
	components := []catalog.VersionedRef{{
		Name:      "minecraft",
		Version:   lock.Server.Minecraft,
		Ecosystem: catalog.EcosystemMinecraft,
	}}
	component := lock.Server.Product.LoaderComponent()
	if component == "" || !statusConcreteVersion(lock.Server.CoreVersion) {
		return components
	}
	return append(components, catalog.VersionedRef{
		Name:      component,
		Version:   lock.Server.CoreVersion,
		Ecosystem: lock.Server.Product.Ecosystem(),
	})
}

func statusLockCompatibleEcosystems(
	lock *documentpkg.Lock,
) []workspace.ServedEcosystem {
	result := make([]workspace.ServedEcosystem, 0, 3)
	seen := make(map[catalog.Ecosystem]bool, 3)
	add := func(ecosystem catalog.Ecosystem, compatibility workspace.Compatibility) {
		if !ecosystem.Valid() ||
			ecosystem == catalog.EcosystemUnspecified ||
			ecosystem == catalog.EcosystemMinecraft ||
			seen[ecosystem] {
			return
		}
		seen[ecosystem] = true
		result = append(result, workspace.ServedEcosystem{
			Ecosystem:     ecosystem,
			Compatibility: compatibility,
		})
	}
	for _, offer := range statusLockNativeEcosystems(lock) {
		add(offer.Ecosystem, offer.Compatibility)
	}
	productEcosystem := statusLockProductEcosystem(lock)
	connectorBridge := statusLockHasConnectorBridge(lock)
	for i := range lock.Packages {
		pkg := &lock.Packages[i]
		if !pkg.Enabled() || pkg.Environment != serverpkg.EnvironmentServer {
			continue
		}
		compatibility := workspace.CompatFull
		if connectorBridge &&
			pkg.Ecosystem == catalog.EcosystemFabric &&
			(productEcosystem == catalog.EcosystemForge ||
				productEcosystem == catalog.EcosystemNeoForge) {
			compatibility = workspace.CompatDegraded
		}
		add(pkg.Ecosystem, compatibility)
	}
	if connectorBridge &&
		(productEcosystem == catalog.EcosystemForge ||
			productEcosystem == catalog.EcosystemNeoForge) {
		add(catalog.EcosystemFabric, workspace.CompatDegraded)
	}
	if seen[catalog.EcosystemPaper] {
		add(catalog.EcosystemBukkit, workspace.CompatFull)
	}
	return result
}

// statusPackagesFromLock projects the packages the lock persists.
func statusPackagesFromLock(
	root string,
	lock *documentpkg.Lock,
) []statusPackage {
	facts := make([]statusPackageFacts, 0, len(lock.Packages))
	for i := range lock.Packages {
		pkg := &lock.Packages[i]
		facts = append(facts, statusPackageFacts{
			Ref: catalog.VersionedRef{
				Ref: catalog.Ref{
					Name:     catalog.Name(statusLockPackageName(pkg)),
					Provider: pkg.Provider,
				},
				Version:   pkg.Version,
				Ecosystem: pkg.Ecosystem,
			},
			Environment: pkg.Environment,
			Path:        statusLockPackageDestination(lock, pkg),
		})
	}
	return statusPackages(root, facts)
}

func statusMCDRFromLock(
	root string,
	lock *documentpkg.Lock,
) statusMCDR {
	if lock.MCDR == nil {
		return statusMCDR{}
	}
	return statusMCDR{
		Directory: statusRelativePath(root, lock.MCDR.Directory),
		Version:   lock.MCDR.Version.String(),
	}
}

// statusLockHasConnectorBridge reports the same package roster the live
// workspace uses to offer degraded Fabric compatibility. Locked packages may
// name the project through a binding or only expose the module identity.
func statusLockHasConnectorBridge(lock *documentpkg.Lock) bool {
	for i := range lock.Packages {
		pkg := &lock.Packages[i]
		if !pkg.Enabled() || pkg.Environment != serverpkg.EnvironmentServer {
			continue
		}
		if pkg.Ecosystem != catalog.EcosystemForge &&
			pkg.Ecosystem != catalog.EcosystemNeoForge {
			continue
		}
		if statusIsConnectorName(statusLockPackageName(pkg)) {
			return true
		}
		for _, module := range pkg.Modules {
			if statusIsConnectorName(module.ID) {
				return true
			}
		}
	}
	return false
}

func statusIsConnectorName(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "sinytra-connector", "connector", "connectormod":
		return true
	default:
		return false
	}
}

// statusLockPackageDirectories lists the directories locked packages land in.
// A runtime whose ecosystem has a conventional content directory contributes
// that directory even when the lock selects no packages.
func statusLockPackageDirectories(
	root string,
	lock *documentpkg.Lock,
) []string {
	result := make([]string, 0, 4)
	seen := make(map[string]bool, 4)
	add := func(directory string) {
		if directory == "" {
			return
		}
		relative := statusRelativePath(root, directory)
		if relative == "" || seen[relative] {
			return
		}
		seen[relative] = true
		result = append(result, relative)
	}
	ecosystem := statusLockProductEcosystem(lock)
	if ecosystem.PackageDirectory() != "" {
		directory, err := lock.PackageDirectory(&documentpkg.Package{
			Environment: serverpkg.EnvironmentServer,
			Ecosystem:   ecosystem,
		})
		if err == nil {
			add(directory)
		}
	}
	for i := range lock.Packages {
		if destination := statusLockPackageDestination(lock, &lock.Packages[i]); destination != "" {
			add(filepath.Dir(destination))
		}
	}
	return result
}

func statusLockPackageDestination(
	lock *documentpkg.Lock,
	pkg *documentpkg.Package,
) string {
	if pkg.Environment != serverpkg.EnvironmentServer &&
		pkg.Environment != serverpkg.EnvironmentMCDR {
		return ""
	}
	destination, err := lock.PackageDestination(pkg)
	if err != nil {
		return ""
	}
	return destination
}

// statusLockPackageName prefers the project a lock binding names. The lock's
// ProjectID is the opaque provider identity and stays the fallback when no
// binding reference is readable.
func statusLockPackageName(pkg *documentpkg.Package) string {
	var fallback string
	for _, binding := range pkg.Requirements() {
		_, project, err := documentpkg.ParseReference(binding.Reference)
		if err != nil || project == "" {
			continue
		}
		if binding.State == documentpkg.RequirementEnabled {
			return project
		}
		if fallback == "" {
			fallback = project
		}
	}
	if fallback != "" {
		return fallback
	}
	if pkg.ProjectID != "" {
		return pkg.ProjectID
	}
	return strings.TrimSuffix(pkg.Filename, filepath.Ext(pkg.Filename))
}

func statusConcreteVersion(version versionpkg.Version) bool {
	return version != "" && !version.CanInfer() && !version.IsInvalid()
}

// Native product support must not narrow to the packages currently declared.
func statusLockNativeEcosystems(lock *documentpkg.Lock) []workspace.ServedEcosystem {
	components := make([]catalog.VersionedRef, 0)
	for _, input := range lock.Server.Inputs {
		for _, module := range input.Modules {
			components = append(components, catalog.VersionedRef{
				Ref:       catalog.Ref{Name: catalog.Name(module.ID)},
				Version:   module.Version,
				Ecosystem: module.Ecosystem,
			})
		}
	}
	product := catalog.VersionedRef{
		Ref:     catalog.Ref{Name: catalog.Name(lock.Server.Product.String())},
		Version: lock.Server.CoreVersion,
	}
	if match, ok := serverpkg.NormalizeProduct(product); ok {
		product.Ecosystem = match.Ecosystem
	}
	return workspace.ProductServedEcosystems(product, components)
}

func statusLockProductEcosystem(lock *documentpkg.Lock) catalog.Ecosystem {
	match, ok := serverpkg.NormalizeProduct(catalog.VersionedRef{
		Ref: catalog.Ref{Name: catalog.Name(lock.Server.Product.String())},
	})
	if ok && match.Ecosystem != catalog.EcosystemUnspecified {
		return match.Ecosystem
	}
	return depgraph.EcosystemFromLock(lock)
}

// statusRelativePath reports a path relative to the document root. Absolute
// paths outside the root stay relative so the document never mixes roots.
func statusRelativePath(root, path string) string {
	if path == "" {
		return ""
	}
	if !filepath.IsAbs(path) {
		return filepath.ToSlash(filepath.Clean(path))
	}
	relative, err := filepath.Rel(root, path)
	if err != nil {
		return filepath.ToSlash(path)
	}
	return filepath.ToSlash(relative)
}

func statusRelativePaths(root string, paths []string) []string {
	result := make([]string, 0, len(paths))
	for _, path := range paths {
		relative := statusRelativePath(root, path)
		if relative == "" {
			continue
		}
		result = append(result, relative)
	}
	return result
}
