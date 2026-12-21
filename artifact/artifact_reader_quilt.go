package artifact

import (
	"archive/zip"
	"fmt"
	"sort"
	"strings"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/internal/fsutil"
	"github.com/mclucy/lucy/version"
)

// decodeQuiltDescriptor reads quilt.mod.json and returns nil when the archive
// does not carry it.
func decodeQuiltDescriptor(
	zipRdr *zip.Reader,
	request descriptorRead,
) (*decodedDescriptor, error) {
	descriptor, err := descriptorInput(request.inputs, quiltModPath, func() (*quiltModFile, error) {
		return readQuiltDescriptor(zipRdr)
	})
	if err != nil || descriptor == nil {
		return nil, err
	}
	loader := &descriptor.Loader
	module, err := quiltModule(descriptor, request.member)
	if err != nil {
		return nil, err
	}
	var decoded decodedModule = moduleOnly{Module: module}
	if request.view == packageDescriptors {
		embeddedNames, err := quiltEmbeddedNames(zipRdr, loader)
		if err != nil {
			return nil, err
		}
		dependencies, err := packageDependenciesFromModule(
			module,
			catalog.EcosystemQuilt,
			quiltPackageRoles(module.Dependencies, embeddedNames),
		)
		if err != nil {
			return nil, err
		}
		decoded = packageView{
			Module:       module,
			Metadata:     quiltArtifactMetadata(loader.Metadata),
			Dependencies: dependencies,
		}
	}
	return &decodedDescriptor{
		Modules:    []decodedModule{decoded},
		Nested:     loader.Jars,
		SkipNested: module.ClientSideOnly,
	}, nil
}

func readQuiltDescriptor(zipRdr *zip.Reader) (*quiltModFile, error) {
	raw, err := readZipEntryBytes(zipRdr, quiltModPath)
	if err != nil || raw == nil {
		return nil, err
	}
	descriptor := &quiltModFile{}
	if err := unmarshalDescriptor(raw, descriptor); err != nil {
		return nil, err
	}
	return descriptor, validateQuiltDescriptor(descriptor)
}

// quiltModule converts one quilt_loader descriptor into the module the
// resolver indexes.
func quiltModule(
	descriptor *quiltModFile,
	member string,
) (catalog.DescriptorModule, error) {
	loader := &descriptor.Loader
	provides := make([]string, 0, 2*len(loader.Provides))
	var providedVersions map[string]version.Version
	for _, provided := range loader.Provides {
		for _, id := range quiltIdentityNames(loader.Group, provided.ID) {
			if id == "" {
				continue
			}
			provides = append(provides, id)
			if provided.Version != "" {
				if providedVersions == nil {
					providedVersions = map[string]version.Version{}
				}
				providedVersions[id] = provided.Version
			}
		}
	}
	dependencies, err := quiltDescriptorDependencies(loader)
	if err != nil {
		return catalog.DescriptorModule{}, err
	}
	return catalog.DescriptorModule{
		ID:               loader.ID,
		Version:          version.Version(loader.Version),
		Ecosystem:        catalog.EcosystemQuilt,
		VersionDialect:   version.DialectQuilt,
		NestedPath:       member,
		DescriptorPath:   quiltModPath,
		Group:            loader.Group,
		Provides:         provides,
		ProvidedVersions: providedVersions,
		ClientSideOnly:   clientSideOnly(descriptor.Minecraft.Environment),
		Dependencies:     dependencies,
	}, nil
}

// quiltDescriptorDependencies translates depends and breaks. A depends entry
// offers any-of alternatives, and a breaks entry applies every alternative.
func quiltDescriptorDependencies(
	loader *quiltLoader,
) ([]catalog.DescriptorDependency, error) {
	dependencies := make(
		[]catalog.DescriptorDependency,
		0,
		len(loader.Depends)+len(loader.Breaks),
	)
	for _, entry := range loader.Depends {
		converted, err := quiltEntryDependencies(entry, catalog.DependencyRequired)
		if err != nil {
			return nil, err
		}
		if len(converted) == 0 {
			continue
		}
		// An absent optional alternative satisfies the group, while an absent
		// required alternative does not.
		primary := converted[0]
		primary.AnyOf = append(primary.AnyOf, converted[1:]...)
		dependencies = append(dependencies, primary)
	}
	for _, entry := range loader.Breaks {
		converted, err := quiltEntryDependencies(entry, catalog.DependencyIncompatible)
		if err != nil {
			return nil, err
		}
		if len(converted) == 0 {
			continue
		}
		primary := converted[0]
		primary.AllOf = append(primary.AllOf, converted[1:]...)
		dependencies = append(dependencies, primary)
	}
	return dependencies, nil
}

func quiltEntryDependencies(
	entry quiltDependencyEntry,
	kind catalog.DependencyRole,
) ([]catalog.DescriptorDependency, error) {
	alternatives := entry.serverAlternatives()
	converted := make([]catalog.DescriptorDependency, 0, len(alternatives))
	for _, alternative := range alternatives {
		role := kind
		if alternative.Optional && kind == catalog.DependencyRequired {
			role = catalog.DependencyOptional
		}
		dependency, err := quiltVersionNode(alternative.Versions, alternative.ID, role)
		if err != nil {
			return nil, err
		}
		dependency.Unless, err = quiltDescriptorConditions(alternative.Unless)
		if err != nil {
			return nil, err
		}
		converted = append(converted, dependency)
	}
	return converted, nil
}

func quiltDescriptorConditions(
	entry *quiltDependencyEntry,
) ([]catalog.DescriptorDependency, error) {
	if entry == nil {
		return nil, nil
	}
	var conditions []catalog.DescriptorDependency
	for _, alternative := range entry.serverAlternatives() {
		condition, err := quiltVersionNode(
			alternative.Versions,
			alternative.ID,
			catalog.DependencyRequired,
		)
		if err != nil {
			return nil, err
		}
		condition.Unless, err = quiltDescriptorConditions(alternative.Unless)
		if err != nil {
			return nil, err
		}
		conditions = append(conditions, condition)
	}
	return conditions, nil
}

func quiltPackageRoles(
	dependencies []catalog.DescriptorDependency,
	embeddedNames map[string]struct{},
) map[string]catalog.DependencyRole {
	roles := make(map[string]catalog.DependencyRole, len(dependencies))
	for _, dependency := range dependencies {
		_, embedded := embeddedNames[dependency.ID]
		switch {
		case quiltDependencyServerID(dependency.ID):
			roles[dependency.ID] = catalog.DependencyServerProvided
		case embedded:
			roles[dependency.ID] = catalog.DependencyEmbedded
		}
	}
	return roles
}

// A Quilt provides entry inherits the module's group unless it specifies
// its own. Dependencies can require the exact group or omit it.
func quiltIdentityNames(group, id string) [2]string {
	if explicit, name, ok := strings.Cut(id, ":"); ok && explicit != "" {
		return [2]string{name, id}
	}
	if group == "" || id == "" {
		return [2]string{id}
	}
	return [2]string{id, group + ":" + id}
}

func quiltDependencyServerID(name string) bool {
	switch name {
	case "minecraft", "java", "quilt_loader":
		return true
	default:
		return false
	}
}

func quiltArtifactMetadata(metadata *quiltMetadata) catalog.Metadata {
	if metadata == nil {
		return catalog.Metadata{}
	}
	names := make([]string, 0, len(metadata.Contributors))
	for name := range metadata.Contributors {
		names = append(names, name)
	}
	sort.Strings(names)
	authors := make([]catalog.Person, 0, len(names))
	for _, name := range names {
		authors = append(authors, catalog.Person{
			Name: name,
			Role: quiltRole(metadata.Contributors[name]),
		})
	}
	return catalog.Metadata{
		Title:       metadata.Name,
		Description: metadata.Description,
		License:     string(metadata.License),
		Authors:     authors,
		URLs:        contactURLs(metadata.Contact),
	}
}

func quiltRole(value any) string {
	switch roles := value.(type) {
	case string:
		return roles
	case []any:
		parts := make([]string, 0, len(roles))
		for _, role := range roles {
			if text, ok := role.(string); ok && text != "" {
				parts = append(parts, text)
			}
		}
		return strings.Join(parts, ", ")
	default:
		return ""
	}
}

// quiltEmbeddedNames uses the nested Quilt descriptor in preference to Fabric.
func quiltEmbeddedNames(
	zipRdr *zip.Reader,
	loader *quiltLoader,
) (map[string]struct{}, error) {
	if len(loader.Jars) == 0 {
		return nil, nil
	}
	names := make(map[string]struct{}, len(loader.Jars))
	err := nestedArchives(
		zipRdr,
		loader.Jars,
		fsutil.MaxZipEntryBytes,
		func(jar string, nested *zip.Reader, err error) error {
			if err != nil {
				return err
			}
			if nested == nil {
				return fmt.Errorf("missing nested Quilt JAR %s", jar)
			}
			descriptor, err := readQuiltDescriptor(nested)
			if err != nil {
				return err
			}
			if descriptor == nil {
				return recordFabricEmbeddedNames(nested, names)
			}
			child := &descriptor.Loader
			record := func(id string) {
				for _, name := range quiltIdentityNames(child.Group, id) {
					if name != "" {
						names[name] = struct{}{}
					}
				}
			}
			record(child.ID)
			for _, provided := range child.Provides {
				record(provided.ID)
			}
			return nil
		},
	)
	return names, err
}
