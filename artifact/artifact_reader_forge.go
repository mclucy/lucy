package artifact

import (
	"archive/zip"
	"cmp"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/input"
	"github.com/mclucy/lucy/internal/fileschema"
	"github.com/mclucy/lucy/internal/fsutil"
	"github.com/mclucy/lucy/version"
)

const forgeModsTomlPath = "META-INF/mods.toml"

// decodedModsToml is the parsed shared Forge and NeoForge descriptor.
type decodedModsToml struct {
	Identifier fileschema.FileModLoaderIdentifier
	Path       string
}

// readModsToml parses one mods.toml entry. It returns nil when the entry is
// absent.
func readModsToml(
	zipRdr *zip.Reader,
	name string,
	inputs *descriptorInputs,
) (*decodedModsToml, error) {
	return descriptorInput(inputs, name, func() (*decodedModsToml, error) {
		raw, err := readZipEntryBytes(zipRdr, name)
		if err != nil || raw == nil {
			return nil, err
		}
		identifier, err := fileschema.ParseFileModLoaderIdentifier(raw)
		if err != nil {
			return nil, err
		}
		return &decodedModsToml{Identifier: identifier, Path: name}, nil
	})
}

// fmlDescriptor names the differences between the Forge and NeoForge readers
// that share one FML declaration format.
type fmlDescriptor struct {
	ecosystem catalog.Ecosystem
	loaderID  string
	services  []string
	read      func(*zip.Reader, string, *descriptorInputs) (*decodedModsToml, error)
}

var (
	forgeDescriptorSpec = fmlDescriptor{
		ecosystem: catalog.EcosystemForge,
		loaderID:  "forge",
		services: []string{
			"META-INF/services/cpw.mods.modlauncher.api.ITransformationService",
			"META-INF/services/net.minecraftforge.forgespi.locating.IModLocator",
			"META-INF/services/net.minecraftforge.forgespi.locating.IDependencyLocator",
			"META-INF/services/net.minecraftforge.fml.loading.ImmediateWindowProvider",
		},
		read: func(zipRdr *zip.Reader, _ string, inputs *descriptorInputs) (*decodedModsToml, error) {
			return readModsToml(zipRdr, forgeModsTomlPath, inputs)
		},
	}
	neoforgeDescriptorSpec = fmlDescriptor{
		ecosystem: catalog.EcosystemNeoForge,
		loaderID:  "neoforge",
		services: []string{
			"META-INF/services/cpw.mods.modlauncher.api.ITransformationService",
			"META-INF/services/net.neoforged.neoforgespi.locating.IModLocator",
			"META-INF/services/net.neoforged.neoforgespi.locating.IDependencyLocator",
			"META-INF/services/net.neoforged.neoforgespi.locating.IModFileCandidateLocator",
			"META-INF/services/net.neoforged.fml.loading.ImmediateWindowProvider",
		},
		read: readNeoforgeDescriptor,
	}
)

// decodeForgeDescriptor reads META-INF/mods.toml and every archive Forge adds
// from it. Forge ignores neoforge.mods.toml, so a jar carrying both descriptors
// stays a Forge mod.
func decodeForgeDescriptor(
	zipRdr *zip.Reader,
	request descriptorRead,
) (*decodedDescriptor, error) {
	return decodeFMLDescriptor(zipRdr, request, forgeDescriptorSpec)
}

// decodeNeoForgeDescriptor reads the NeoForge descriptor and its JarJar
// containers.
func decodeNeoForgeDescriptor(
	zipRdr *zip.Reader,
	request descriptorRead,
) (*decodedDescriptor, error) {
	return decodeFMLDescriptor(zipRdr, request, neoforgeDescriptorSpec)
}

// decodeFMLDescriptor reads one FML loader's declaration and the archives it
// bundles. A library or language-provider jar may have no descriptor; its
// JarJar children still carry modules. A jar with an
// Embedded-Dependencies-Mod attribute contributes that archive, as Connector's
// locator does. FML loads a jar that supplies a service into its service layer
// and excludes it from the mods-folder scan, so the jar itself is not a mod.
func decodeFMLDescriptor(
	zipRdr *zip.Reader,
	request descriptorRead,
	spec fmlDescriptor,
) (*decodedDescriptor, error) {
	descriptor, err := spec.read(zipRdr, request.minecraft, request.inputs)
	if err != nil {
		return nil, err
	}
	jarjarMeta, err := readJarjarMetadata(zipRdr)
	if err != nil {
		return nil, err
	}
	nested := jarjarNestedPaths(jarjarMeta)
	attributes, err := readManifestAttributes(
		zipRdr,
		fsutil.MaxNestedZipEntryBytes,
	)
	if err != nil {
		return nil, err
	}
	service := suppliesService(zipRdr, spec.services)
	if service {
		if embedded := manifestAttribute(attributes, "Embedded-Dependencies-Mod"); embedded != "" {
			nested = append(nested, embedded)
		}
	}
	if descriptor == nil {
		if !forgeLoadsWithoutDescriptor(manifestAttribute(attributes, "FMLModType")) && !service {
			return nil, nil
		}
		if !service && len(nested) == 0 {
			return nil, nil
		}
		return &decodedDescriptor{Nested: nested}, nil
	}

	var embeddedModIDs map[string]bool
	var embeddedDependencies []catalog.Dependency
	if request.view == packageDescriptors {
		embeddedModIDs = jarjarEmbeddedModIDs(
			zipRdr,
			jarjarMeta,
			func(nested *zip.Reader) (*decodedModsToml, error) {
				return spec.read(nested, request.minecraft, nil)
			},
		)
		embeddedDependencies, err = jarjarEmbeddedDependencies(jarjarMeta)
		if err != nil {
			return nil, err
		}
	}
	decoded, err := forgeDecodedDescriptor(
		descriptor,
		attributes,
		request.member,
		spec,
		request.view,
		embeddedModIDs,
		embeddedDependencies,
	)
	if err != nil {
		return nil, err
	}
	decoded.Nested = nested
	return decoded, nil
}

// forgeLoadsWithoutDescriptor reports whether FML keeps a jar that has no
// mods.toml. Every mod file type except MOD is accepted without one.
func forgeLoadsWithoutDescriptor(modType string) bool {
	switch modType {
	case "LIBRARY", "GAMELIBRARY", "LANGPROVIDER":
		return true
	default:
		return false
	}
}

func suppliesService(zipRdr *zip.Reader, services []string) bool {
	for _, file := range zipRdr.File {
		for _, service := range services {
			if file.Name == service {
				return true
			}
		}
	}
	return false
}

// forgeDecodedDescriptor converts the shared FML declaration. A package read
// adds metadata and reader-only dependencies.
func forgeDecodedDescriptor(
	descriptor *decodedModsToml,
	attributes map[string]string,
	member string,
	spec fmlDescriptor,
	view descriptorView,
	embeddedModIDs map[string]bool,
	extras []catalog.Dependency,
) (*decodedDescriptor, error) {
	modules := make([]decodedModule, 0, len(descriptor.Identifier.Mods))
	for _, mod := range descriptor.Identifier.Mods {
		value := version.Version(mod.Version)
		if value == "${file.jarVersion}" {
			value = cmp.Or(
				version.Version(manifestAttribute(attributes, "Implementation-Version")),
				version.Unknown,
			)
		}
		module := catalog.DescriptorModule{
			ID:             mod.ModID,
			Version:        value,
			Ecosystem:      spec.ecosystem,
			VersionDialect: version.DialectMaven,
			NestedPath:     member,
			DescriptorPath: descriptor.Path,
			ClientSideOnly: descriptor.Identifier.ClientSideOnly || mod.ClientSideOnly,
		}
		dependencies, packageDependencies, err := forgeDependencies(
			descriptor.Identifier,
			mod.ModID,
			spec.ecosystem,
			view,
			embeddedModIDs,
		)
		if err != nil {
			return nil, err
		}
		module.Dependencies = dependencies
		var decoded decodedModule = moduleOnly{Module: module}
		if view == packageDescriptors {
			decoded = packageView{
				Module: module,
				Metadata: catalog.Metadata{
					Title:       mod.DisplayName,
					Description: mod.Description,
					Authors:     trimmedPersons(mod.Authors),
					License:     descriptor.Identifier.License,
					URLs: []catalog.URL{
						{Name: "URL", Type: catalog.URLHome, URL: mod.DisplayURL},
						{
							Name: "Issue Tracker",
							Type: catalog.URLIssues,
							URL:  descriptor.Identifier.IssueTrackerURL,
						},
					},
				},
				Dependencies: append(packageDependencies, extras...),
				Skip:         spec.loaderID == mod.ModID,
			}
		}
		modules = append(modules, decoded)
	}
	return &decodedDescriptor{Modules: modules}, nil
}

func forgeDependencies(
	identifier fileschema.FileModLoaderIdentifier,
	modID string,
	ecosystem catalog.Ecosystem,
	view descriptorView,
	embeddedModIDs map[string]bool,
) ([]catalog.DescriptorDependency, []catalog.Dependency, error) {
	deps := identifier.Dependencies[modID]
	moduleDependencies := make([]catalog.DescriptorDependency, 0, len(deps))
	packageDependencies := make([]catalog.Dependency, 0, len(deps))
	for _, dep := range deps {
		isClientOnly := clientSideOnly(dep.Side)
		role := catalog.ParseDependencyRole(dep.Type)
		if role == catalog.DependencyUnknown {
			role = catalog.DependencyOptional
			if dep.Mandatory {
				role = catalog.DependencyRequired
			}
		}
		if !isClientOnly {
			moduleDependencies = append(moduleDependencies, catalog.DescriptorDependency{
				ID:         dep.ModID,
				Constraint: dep.VersionRange,
				Role:       role,
				Ordering:   dep.Ordering,
			})
		}
		if view != packageDescriptors {
			continue
		}
		mandatory := dep.Mandatory
		if ecosystem == catalog.EcosystemNeoForge {
			mandatory = dep.Type == "required" || dep.Mandatory
			if dep.Type == "incompatible" ||
				isClientOnly ||
				isLoaderDependencyID(dep.ModID) {
				continue
			}
		}
		constraint, err := version.ParseConstraint(dep.VersionRange, version.DialectMaven)
		if err != nil {
			return nil, nil, err
		}
		if _, embedded := embeddedModIDs[dep.ModID]; embedded &&
			role != catalog.DependencyConflict &&
			role != catalog.DependencyIncompatible {
			role = catalog.DependencyEmbedded
		}
		if role == catalog.DependencyConflict || role == catalog.DependencyIncompatible {
			constraint = constraint.Negate()
		}
		packageDependencies = append(packageDependencies, catalog.Dependency{
			Ref: catalog.VersionedRef{
				Ref: catalog.Ref{
					Name:     input.ToProjectName(dep.ModID),
					Provider: catalog.ProviderUnknown,
				},
				Ecosystem: ecosystem,
			},
			Constraint: constraint,
			Role:       role,
			Mandatory:  mandatory,
		})
	}
	return moduleDependencies, packageDependencies, nil
}

func isLoaderDependencyID(id string) bool {
	switch id {
	case "neoforge", "forge", "minecraft", "java":
		return true
	default:
		return false
	}
}
