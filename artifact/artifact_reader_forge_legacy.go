package artifact

import (
	"archive/zip"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/input"
	"github.com/mclucy/lucy/internal/fileschema"
	"github.com/mclucy/lucy/version"
)

// decodeForgeLegacyDescriptor reads the mcmod.info metadata Forge 1.12 and
// earlier declare. The descriptor carries no module view, and Forge module
// reads use the modern descriptor.
func decodeForgeLegacyDescriptor(
	zipRdr *zip.Reader,
	request descriptorRead,
) (*decodedDescriptor, error) {
	if request.view != packageDescriptors {
		return nil, nil
	}
	for _, f := range zipRdr.File {
		if f.Name != "mcmod.info" {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		var mods fileschema.FileForgeModIdentifierOld
		decodeErr := readDescriptorJSON(rc, &mods)
		closeErr := rc.Close()
		if decodeErr != nil {
			return nil, decodeErr
		}
		if closeErr != nil {
			return nil, closeErr
		}

		modules := make([]decodedModule, 0, len(mods))
		for _, m := range mods {
			if m.ModId == "forge" || m.ModId == "minecraft" || m.ModId == "mcp" {
				continue
			}

			view := packageView{
				Module: catalog.DescriptorModule{
					ID:        m.ModId,
					Version:   version.Version(m.Version),
					Ecosystem: catalog.EcosystemForge,
				},
			}
			if len(m.Dependencies) > 0 {
				dependencies := make([]catalog.Dependency, 0, len(m.Dependencies))
				for _, rawDep := range m.Dependencies {
					depStr, ok := rawDep.(string)
					if !ok || depStr == "" {
						continue
					}
					dependencies = append(
						dependencies, catalog.Dependency{
							Ref:  catalog.VersionedRef{Ref: catalog.Ref{Name: input.ToProjectName(depStr), Provider: catalog.ProviderUnknown}, Ecosystem: catalog.EcosystemForge},
							Role: catalog.DependencyRequired,
						},
					)
				}
				if len(dependencies) > 0 {
					view.Dependencies = dependencies
				}
			}
			modules = append(modules, view)
		}
		return &decodedDescriptor{Modules: modules}, nil
	}

	return nil, nil
}
