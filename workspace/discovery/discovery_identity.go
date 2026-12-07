package discovery

import (
	"iter"
	"path/filepath"
	"slices"
	"strings"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/server"
	versionpkg "github.com/mclucy/lucy/version"
)

// FileRole describes how a member participates in an installation.
type FileRole string

const (
	RoleUnknown       FileRole = ""
	RoleEntryPoint    FileRole = "entry_point"
	RolePayload       FileRole = "payload"
	RoleLibrary       FileRole = "library"
	RoleConfiguration FileRole = "configuration"
)

// Ownership describes whether a member is tracked by the local installation
// receipt and whether its content still matches the recorded hash.
type Ownership string

const (
	OwnershipUnknown    Ownership = ""
	OwnershipUnmanaged  Ownership = "unmanaged"
	OwnershipManaged    Ownership = "managed"
	OwnershipModified   Ownership = "modified"
	OwnershipUnreadable Ownership = "unreadable"
)

// File is one member of an installation. It is data, not an open handle.
// Path is absolute and canonical.
type File struct {
	Path      string
	Role      FileRole
	Ownership Ownership
}

// Identity is the observed runtime identity of an installation. Build it
// through a constructor; the zero value is invalid. The primary runtime names
// the executable product, Minecraft is its game version, and the loader
// components carry the additional runtimes that detectors proved.
type Identity struct {
	primary   catalog.VersionedRef
	minecraft versionpkg.Version
	loaders   []catalog.VersionedRef
}

// NewVanillaIdentity is an unmodified Minecraft server core.
func NewVanillaIdentity(minecraft versionpkg.Version) Identity {
	return Identity{
		primary: catalog.VersionedRef{
			Ecosystem: catalog.EcosystemMinecraft,
			Name:      "minecraft",
			Version:   normalizedVersion(minecraft),
		},
		minecraft: normalizedVersion(minecraft),
	}
}

// NewPaperIdentity is a CraftBukkit-derived server. Fork is the normalized
// lineage spelling; Build is the core build number. A known product outside
// the Bukkit family returns the invalid zero identity.
func NewPaperIdentity(
	fork string,
	minecraft versionpkg.Version,
	build versionpkg.Version,
) Identity {
	fork = strings.ToLower(strings.TrimSpace(fork))
	if !paperFamilyFork(fork) {
		return Identity{}
	}
	return Identity{
		primary: catalog.VersionedRef{
			Ecosystem: paperForkEcosystem(fork),
			Name:      catalog.Name(fork),
			Version:   normalizedVersion(build),
		},
		minecraft: normalizedVersion(minecraft),
	}
}

// paperFamilyFork reports whether fork names a CraftBukkit-derived product, or
// an unknown spelling that a caller may still attribute to Paper.
func paperFamilyFork(fork string) bool {
	product, known := server.ParseProduct(fork)
	if !known {
		return true
	}
	switch product {
	case server.ProductCraftBukkit,
		server.ProductSpigot,
		server.ProductPaper,
		server.ProductPurpur,
		server.ProductFolia,
		server.ProductLeaves,
		server.ProductReaper,
		server.ProductLeaf,
		server.ProductDivine,
		server.ProductPufferfish,
		server.ProductYouer:
		return true
	case server.ProductUnknown,
		server.ProductMinecraft,
		server.ProductFabric,
		server.ProductQuilt,
		server.ProductForge,
		server.ProductNeoForge,
		server.ProductMCDReforged,
		server.ProductArclight,
		server.ProductArclightForge,
		server.ProductArclightNeoForge,
		server.ProductArclightFabric,
		server.ProductCatServer,
		server.ProductSpongeVanilla,
		server.ProductSpongeForge,
		server.ProductSpongeNeo,
		server.ProductBungeeCord,
		server.ProductVelocity,
		server.ProductWaterfall:
		return false
	}
	return false
}

// NewFabricIdentity is a Fabric loader runtime.
func NewFabricIdentity(loader, minecraft versionpkg.Version) Identity {
	return newLoaderIdentity(server.ProductFabric, loader, minecraft)
}

// NewQuiltIdentity is a Quilt loader runtime.
func NewQuiltIdentity(loader, minecraft versionpkg.Version) Identity {
	return newLoaderIdentity(server.ProductQuilt, loader, minecraft)
}

// NewForgeIdentity is a Forge loader runtime.
func NewForgeIdentity(loader, minecraft versionpkg.Version) Identity {
	return newLoaderIdentity(server.ProductForge, loader, minecraft)
}

// NewNeoForgeIdentity is a NeoForge loader runtime.
func NewNeoForgeIdentity(loader, minecraft versionpkg.Version) Identity {
	return newLoaderIdentity(server.ProductNeoForge, loader, minecraft)
}

// NewHybridIdentity is a server that embeds one or more loaders. Loaders
// carries the non-Minecraft loader components observed in its metadata.
func NewHybridIdentity(
	product string,
	version versionpkg.Version,
	minecraft versionpkg.Version,
	loaders ...catalog.VersionedRef,
) Identity {
	product = strings.ToLower(strings.TrimSpace(product))
	ecosystem := catalog.EcosystemUnspecified
	if parsed, ok := server.ParseProduct(product); ok {
		if parsed == server.ProductMinecraft {
			// A Minecraft primary is a vanilla core, not a hybrid runtime.
			return Identity{}
		}
		ecosystem = parsed.Ecosystem()
	}
	return Identity{
		primary: catalog.VersionedRef{
			Ecosystem: ecosystem,
			Name:      catalog.Name(product),
			Version:   normalizedVersion(version),
		},
		minecraft: normalizedVersion(minecraft),
		loaders:   canonicalLoaders(loaders),
	}
}

// NewProxyIdentity is a network proxy.
func NewProxyIdentity(product string, version versionpkg.Version) Identity {
	product = strings.ToLower(strings.TrimSpace(product))
	parsed, ok := server.ParseProduct(product)
	if !ok {
		return Identity{}
	}
	ecosystem := parsed.Ecosystem()
	switch ecosystem {
	case catalog.EcosystemBungeeCord, catalog.EcosystemVelocity:
	default:
		return Identity{}
	}
	return Identity{
		primary: catalog.VersionedRef{
			Ecosystem: ecosystem,
			Name:      catalog.Name(product),
			Version:   normalizedVersion(version),
		},
	}
}

// NewCoreIdentity is a server core observed by product name only, such as
// Geyser standalone.
func NewCoreIdentity(product string, version versionpkg.Version) Identity {
	product = strings.ToLower(strings.TrimSpace(product))
	ecosystem := catalog.EcosystemUnspecified
	if parsed, ok := server.ParseProduct(product); ok {
		ecosystem = parsed.Ecosystem()
	}
	return Identity{
		primary: catalog.VersionedRef{
			Ecosystem: ecosystem,
			Name:      catalog.Name(product),
			Version:   normalizedVersion(version),
		},
	}
}

func newLoaderIdentity(
	product server.Product,
	loader versionpkg.Version,
	minecraft versionpkg.Version,
) Identity {
	identity := Identity{
		primary: catalog.VersionedRef{
			Ecosystem: product.Ecosystem(),
			Name:      catalog.Name(product),
			Version:   normalizedVersion(loader),
		},
		minecraft: normalizedVersion(minecraft),
	}
	if component := product.LoaderComponent(); component != "" {
		identity.loaders = canonicalLoaders([]catalog.VersionedRef{{
			Ecosystem: product.Ecosystem(),
			Name:      component,
			Version:   identity.primary.Version,
		}})
	}
	return identity
}

// PrimaryRef returns the executable primary runtime.
func (i Identity) PrimaryRef() catalog.VersionedRef {
	return i.primary
}

// Components returns the Minecraft component followed by the loader
// components. Configuration sidecars do not create components.
func (i Identity) Components() []catalog.VersionedRef {
	components := make([]catalog.VersionedRef, 0, 1+len(i.loaders))
	if i.minecraft != "" {
		components = append(components, catalog.VersionedRef{
			Ecosystem: catalog.EcosystemMinecraft,
			Name:      "minecraft",
			Version:   i.minecraft,
		})
	}
	return append(components, i.loaders...)
}

// IsValid reports whether the identity has a canonical primary and only
// canonical, non-contradictory loaders. Unknown versions remain valid.
func (i Identity) IsValid() bool {
	if !canonicalRef(i.primary) {
		return false
	}
	seen := map[string]versionpkg.Version{componentKey(i.primary): i.primary.Version}
	for _, loader := range i.loaders {
		if !canonicalRef(loader) {
			return false
		}
		key := componentKey(loader)
		if previous, known := seen[key]; known &&
			concreteVersion(previous) &&
			concreteVersion(loader.Version) &&
			previous != loader.Version {
			return false
		}
		seen[key] = loader.Version
	}
	return true
}

// IsConcrete reports whether every version the identity carries is an exact
// observed version. Only concrete identities may prove equality for merging.
func (i Identity) IsConcrete() bool {
	if !i.IsValid() || !concreteVersion(i.primary.Version) {
		return false
	}
	if i.minecraft != "" && !concreteVersion(i.minecraft) {
		return false
	}
	for _, loader := range i.loaders {
		if !concreteVersion(loader.Version) {
			return false
		}
	}
	return true
}

// Equal compares the canonical complete structure of two identities.
func (i Identity) Equal(other Identity) bool {
	return identityKey(i) == identityKey(other)
}

// Product returns the executable server product named by the primary runtime.
func (i Identity) Product() server.Product {
	match, ok := server.NormalizeProduct(i.primary)
	if !ok {
		return server.ProductUnknown
	}
	return match.Product
}

// MinecraftVersion returns the concrete Minecraft version carried by the
// identity, or version.Unknown when no concrete version is known.
func (i Identity) MinecraftVersion() versionpkg.Version {
	if concreteVersion(i.minecraft) {
		return i.minecraft
	}
	if i.primary.Ecosystem == catalog.EcosystemMinecraft &&
		concreteVersion(i.primary.Version) {
		return i.primary.Version
	}
	return versionpkg.Unknown
}

// RuntimeComponents returns every runtime component with an observed version:
// the primary loader component, the loader components, and Minecraft.
func (i Identity) RuntimeComponents() []catalog.VersionedRef {
	components := i.Components()
	observed := make([]catalog.VersionedRef, 0, len(components))
	for _, component := range components {
		if component.Version == "" || component.Version == versionpkg.Unknown {
			continue
		}
		observed = append(observed, component)
	}
	components = observed
	if i.primary.Name == "minecraft" {
		components = ensureRuntimeComponent(components, catalog.VersionedRef{
			Ecosystem: catalog.EcosystemMinecraft,
			Name:      "minecraft",
			Version:   i.primary.Version,
		})
	} else if product, ok := server.ParseProduct(i.primary.Name.String()); ok {
		if component := product.LoaderComponent(); component != "" {
			components = ensureRuntimeComponent(components, catalog.VersionedRef{
				Ecosystem: product.Ecosystem(),
				Name:      component,
				Version:   i.primary.Version,
			})
		}
	}
	if !hasRuntimeComponent(
		components,
		catalog.EcosystemMinecraft,
		"minecraft",
	) {
		components = ensureRuntimeComponent(components, catalog.VersionedRef{
			Ecosystem: catalog.EcosystemMinecraft,
			Name:      "minecraft",
			Version:   i.MinecraftVersion(),
		})
	}
	return components
}

func ensureRuntimeComponent(
	components []catalog.VersionedRef,
	component catalog.VersionedRef,
) []catalog.VersionedRef {
	if component.Version == "" || component.Version == versionpkg.Unknown {
		return components
	}
	if hasRuntimeComponent(
		components,
		component.Ecosystem,
		component.Name.String(),
	) {
		return components
	}
	return append(components, component)
}

func hasRuntimeComponent(
	components []catalog.VersionedRef,
	ecosystem catalog.Ecosystem,
	name string,
) bool {
	for _, component := range components {
		if component.Ecosystem == ecosystem &&
			component.Name == catalog.Name(name) {
			return true
		}
	}
	return false
}

// Ecosystem reports the mod-loader ecosystem of the identity. It falls back to
// Minecraft when no loader component applies.
func (i Identity) Ecosystem() catalog.Ecosystem {
	if !i.IsValid() {
		return catalog.EcosystemUnspecified
	}
	ecosystem := server.LoaderEcosystem(i.primary.Name.String())
	if ecosystem != catalog.EcosystemUnspecified &&
		(i.primary.Ecosystem == ecosystem ||
			i.primary.Ecosystem == catalog.EcosystemUnspecified) {
		return ecosystem
	}
	for _, loader := range i.loaders {
		if _, ok := server.LoaderComponentName(
			loader.Ecosystem,
			loader.Name.String(),
		); ok {
			return loader.Ecosystem
		}
	}
	return catalog.EcosystemMinecraft
}

func paperForkEcosystem(fork string) catalog.Ecosystem {
	switch fork {
	case "bukkit", "craftbukkit", "spigot":
		return catalog.EcosystemBukkit
	case "youer":
		return catalog.EcosystemUnspecified
	default:
		return catalog.EcosystemPaper
	}
}

func canonicalRef(ref catalog.VersionedRef) bool {
	if ref.Name == "" || !ref.Ecosystem.Valid() {
		return false
	}
	return concreteVersion(ref.Version) || ref.Version == versionpkg.Unknown
}

func canonicalLoaders(
	loaders []catalog.VersionedRef,
) []catalog.VersionedRef {
	out := make([]catalog.VersionedRef, 0, len(loaders))
	seen := make(map[string]bool, len(loaders))
	concreteKeys := make(map[string]bool, len(loaders))
	unknownIndex := make(map[string]int, len(loaders))
	for _, raw := range loaders {
		loader, ok := canonicalLoader(raw)
		if !ok {
			continue
		}
		key := componentKey(loader)
		if concreteVersion(loader.Version) {
			id := key + "@" + loader.Version.String()
			if seen[id] {
				continue
			}
			if index, exists := unknownIndex[key]; exists {
				out[index] = loader
				delete(unknownIndex, key)
			} else {
				out = append(out, loader)
			}
			seen[id] = true
			concreteKeys[key] = true
			continue
		}
		if concreteKeys[key] {
			continue
		}
		if _, exists := unknownIndex[key]; exists {
			continue
		}
		unknownIndex[key] = len(out)
		out = append(out, loader)
	}
	slices.SortFunc(out, compareComponent)
	return out
}

func canonicalLoader(ref catalog.VersionedRef) (catalog.VersionedRef, bool) {
	name := catalog.Name(strings.ToLower(strings.TrimSpace(ref.Name.String())))
	ref.Version = normalizedVersion(ref.Version)
	if name == "" {
		return catalog.VersionedRef{}, false
	}
	if ref.Ecosystem == catalog.EcosystemMinecraft && name == "minecraft" {
		return catalog.VersionedRef{}, false
	}
	loader, ok := server.LoaderComponentName(ref.Ecosystem, name.String())
	if !ok {
		return catalog.VersionedRef{}, false
	}
	ref.Provider = catalog.ProviderUnspecified
	ref.Name = loader
	return ref, true
}

func normalizedVersion(value versionpkg.Version) versionpkg.Version {
	if concreteVersion(value) || value == versionpkg.Unknown {
		return value
	}
	return versionpkg.Unknown
}

func componentKey(ref catalog.VersionedRef) string {
	return ref.Ecosystem.String() + "/" + ref.Name.String()
}

func compareComponent(left, right catalog.VersionedRef) int {
	if result := strings.Compare(left.Ecosystem.String(), right.Ecosystem.String()); result != 0 {
		return result
	}
	if result := strings.Compare(left.Name.String(), right.Name.String()); result != 0 {
		return result
	}
	return strings.Compare(left.Version.String(), right.Version.String())
}

func concreteVersion(value versionpkg.Version) bool {
	switch value {
	case "", versionpkg.None, versionpkg.Unknown, versionpkg.Any,
		versionpkg.Stable, versionpkg.Beta:
		return false
	default:
		return true
	}
}

// Installation is one observed runtime together with every member the
// recognizer proved belongs to it. All entry points, payloads, libraries, and
// configuration sidecars live in the single Files collection. CorePath names
// the server core artifact when the recognizer proved one; it is evidence for
// identifying the installed build, not a selection target.
type Installation struct {
	Identity Identity
	CorePath string
	Files    []File
}

// NewInstallation creates an unmanaged entry-point installation.
func NewInstallation(identity Identity, entryPoint string) Installation {
	installation := Installation{Identity: identity}
	if entryPoint != "" {
		installation.AddFile(entryPoint, RoleEntryPoint)
	}
	return installation
}

// SetCore records the server core artifact the recognizer proved. The same
// file may also be an entry-point member.
func (i *Installation) SetCore(path string) {
	if i == nil || path == "" {
		return
	}
	i.CorePath = filepath.Clean(path)
}

// AddFile unions a member by path. A dependency member upgrades to an entry
// point when the same identity explicitly launches it; an existing entry point
// never downgrades.
func (i *Installation) AddFile(path string, role FileRole) {
	i.addFile(File{
		Path:      path,
		Role:      role,
		Ownership: OwnershipUnmanaged,
	})
}

// EntryPoints iterates the entry-point members of the single Files collection.
func (i *Installation) EntryPoints() iter.Seq[*File] {
	return func(yield func(*File) bool) {
		if i == nil {
			return
		}
		for index := range i.Files {
			if i.Files[index].Role != RoleEntryPoint {
				continue
			}
			if !yield(&i.Files[index]) {
				return
			}
		}
	}
}

func (i *Installation) addFile(file File) {
	if i == nil || file.Path == "" {
		return
	}
	file.Path = filepath.Clean(file.Path)
	if file.Ownership == OwnershipUnknown {
		file.Ownership = OwnershipUnmanaged
	}
	for index := range i.Files {
		existing := &i.Files[index]
		if existing.Path != file.Path {
			continue
		}
		if file.Role == RoleEntryPoint {
			existing.Role = RoleEntryPoint
		}
		existing.Ownership = strongerOwnership(existing.Ownership, file.Ownership)
		return
	}
	i.Files = append(i.Files, file)
}

func (i *Installation) removeFile(path string) {
	if i == nil {
		return
	}
	path = filepath.Clean(path)
	files := i.Files[:0]
	for _, file := range i.Files {
		if file.Path == path {
			continue
		}
		files = append(files, file)
	}
	clear(i.Files[len(files):])
	i.Files = files
}

func strongerOwnership(left, right Ownership) Ownership {
	rank := func(value Ownership) int {
		switch value {
		case OwnershipManaged:
			return 4
		case OwnershipModified:
			return 3
		case OwnershipUnreadable:
			return 2
		case OwnershipUnmanaged:
			return 1
		default:
			return 0
		}
	}
	if rank(left) >= rank(right) {
		return left
	}
	return right
}

// identityKey is the stable canonical key used for ordering and grouping.
func identityKey(identity Identity) string {
	parts := make([]string, 0, 2+len(identity.loaders))
	parts = append(
		parts,
		componentKey(identity.primary)+"@"+identity.primary.Version.String(),
	)
	if identity.minecraft != "" &&
		(identity.primary.Ecosystem != catalog.EcosystemMinecraft ||
			identity.primary.Name != "minecraft") {
		parts = append(
			parts,
			"minecraft/minecraft@"+identity.minecraft.String(),
		)
	}
	for _, loader := range identity.loaders {
		if redundantPrimaryComponent(identity.primary, loader) {
			continue
		}
		parts = append(parts, componentKey(loader)+"@"+loader.Version.String())
	}
	return strings.Join(parts, "|")
}

func redundantPrimaryComponent(
	primary catalog.VersionedRef,
	component catalog.VersionedRef,
) bool {
	if componentKey(primary) != componentKey(component) {
		return false
	}
	if component.Version == primary.Version {
		return true
	}
	return !concreteVersion(component.Version) && concreteVersion(primary.Version)
}

func compareIdentities(left, right Identity) int {
	return strings.Compare(identityKey(left), identityKey(right))
}
