package artifact

import (
	"archive/zip"
	"slices"
	"strings"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/internal/fileschema"
	"github.com/mclucy/lucy/internal/fn"
	"github.com/mclucy/lucy/internal/fsutil"
	"github.com/mclucy/lucy/version"
)

// decodeFabricDescriptor reads fabric.mod.json and returns nil when the
// archive does not carry it. A package read adds the metadata ReadInfo
// reports.
func decodeFabricDescriptor(
	zipRdr *zip.Reader,
	request descriptorRead,
) (*decodedDescriptor, error) {
	modInfo, err := descriptorInput(request.inputs, "fabric.mod.json", func() (*fileschema.FileFabricModIdentifier, error) {
		return readFabricDescriptor(zipRdr)
	})
	if err != nil || modInfo == nil {
		return nil, err
	}
	module := catalog.DescriptorModule{
		FabricSchemaVersion: modInfo.SchemaVersion,
		ID:                  modInfo.ID,
		Version:             version.Version(modInfo.Version),
		Ecosystem:           catalog.EcosystemFabric,
		VersionDialect:      version.DialectFabric,
		NestedPath:          request.member,
		DescriptorPath:      "fabric.mod.json",
		Provides:            modInfo.Provides,
		ClientSideOnly:      clientSideOnly(string(modInfo.Environment)),
	}
	if request.inputs != nil {
		module.Provides = slices.Clone(module.Provides)
	}
	for _, group := range []struct {
		dependencies map[string]fn.SingleOrSlice[string]
		kind         catalog.DependencyRole
	}{
		{modInfo.Depends, catalog.DependencyRequired},
		{modInfo.Recommends, catalog.DependencyRecommended},
		{modInfo.Suggests, catalog.DependencySuggested},
		{modInfo.Breaks, catalog.DependencyIncompatible},
		{modInfo.Conflicts, catalog.DependencyConflict},
	} {
		for id, ranges := range group.dependencies {
			module.Dependencies = append(
				module.Dependencies,
				catalog.DescriptorDependency{
					ID:         id,
					Role:       group.kind,
					Constraint: strings.Join(ranges, " || "),
				},
			)
		}
	}
	nested := make([]string, 0, len(modInfo.Jars))
	for _, jar := range modInfo.Jars {
		nested = append(nested, jar.File)
	}
	var decoded decodedModule = moduleOnly{Module: module}
	if request.view == packageDescriptors {
		embeddedNames, err := fabricEmbeddedModNames(zipRdr, nested)
		if err != nil {
			return nil, err
		}
		dependencies, err := packageDependenciesFromModule(
			module,
			catalog.EcosystemFabric,
			fabricPackageRoles(module.Dependencies, embeddedNames),
		)
		if err != nil {
			return nil, err
		}
		authors := make([]string, len(modInfo.Authors))
		for i, author := range modInfo.Authors {
			authors[i] = string(author)
		}
		decoded = packageView{
			Module: module,
			Metadata: catalog.Metadata{
				Title:       modInfo.Name,
				Description: modInfo.Description,
				License:     strings.Join(modInfo.License, ", "),
				Authors:     persons(authors),
				URLs:        contactURLs(modInfo.Contact),
			},
			Dependencies: dependencies,
		}
	}
	return &decodedDescriptor{
		Modules:    []decodedModule{decoded},
		Nested:     nested,
		SkipNested: module.ClientSideOnly,
	}, nil
}

func readFabricDescriptor(
	zipRdr *zip.Reader,
) (*fileschema.FileFabricModIdentifier, error) {
	raw, err := readZipEntryBytes(zipRdr, "fabric.mod.json")
	if err != nil || raw == nil {
		return nil, err
	}
	modInfo := &fileschema.FileFabricModIdentifier{}
	if err := unmarshalDescriptor(raw, modInfo); err != nil {
		return nil, err
	}
	return modInfo, nil
}

func fabricPackageRoles(
	dependencies []catalog.DescriptorDependency,
	embeddedNames map[string]struct{},
) map[string]catalog.DependencyRole {
	roles := make(map[string]catalog.DependencyRole)
	for _, dependency := range dependencies {
		role := fabricPackageRole(dependency.ID, embeddedNames)
		if role != catalog.DependencyUnknown {
			roles[dependency.ID] = role
		}
	}
	return roles
}

func fabricPackageRole(
	id string,
	embeddedNames map[string]struct{},
) catalog.DependencyRole {
	switch id {
	case "minecraft", "java", "fabricloader":
		return catalog.DependencyServerProvided
	}
	if _, embedded := embeddedNames[id]; embedded {
		return catalog.DependencyEmbedded
	}
	return catalog.DependencyUnknown
}

func fabricEmbeddedModNames(
	zipRdr *zip.Reader,
	paths []string,
) (map[string]struct{}, error) {
	if len(paths) == 0 {
		return nil, nil
	}
	names := make(map[string]struct{}, len(paths))
	err := nestedArchives(
		zipRdr,
		paths,
		fsutil.MaxZipEntryBytes,
		func(_ string, nested *zip.Reader, err error) error {
			if err != nil || nested == nil {
				return err
			}
			return recordFabricEmbeddedNames(nested, names)
		},
	)
	return names, err
}

func recordFabricEmbeddedNames(nested *zip.Reader, names map[string]struct{}) error {
	descriptor, err := readFabricDescriptor(nested)
	if err != nil || descriptor == nil || descriptor.ID == "" {
		return err
	}
	names[descriptor.ID] = struct{}{}
	for _, id := range descriptor.Provides {
		if id != "" {
			names[id] = struct{}{}
		}
	}
	return nil
}
