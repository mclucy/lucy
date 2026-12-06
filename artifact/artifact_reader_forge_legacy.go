package artifact

import (
	"archive/zip"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/input"
	"github.com/mclucy/lucy/internal/fileschema"
	"github.com/mclucy/lucy/version"
)

type forgeLegacyReader struct{}

func newForgeLegacyReader() Reader {
	return &forgeLegacyReader{}
}

func (r *forgeLegacyReader) Read(
	zipRdr *zip.Reader,
	filePath string,
) ([]PackageInfo, error) {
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

		infos := make([]PackageInfo, 0, len(mods))
		for _, m := range mods {
			if m.ModId == "forge" || m.ModId == "minecraft" || m.ModId == "mcp" {
				continue
			}

			info := PackageInfo{
				Ref:      catalog.VersionedRef{Ref: catalog.Ref{Name: input.ToProjectName(m.ModId), Provider: catalog.ProviderUnknown}, Ecosystem: catalog.EcosystemForge, Version: version.Version(m.Version)},
				FilePath: filePath,
			}

			if len(m.Dependencies) > 0 {
				deps := make([]catalog.Dependency, 0, len(m.Dependencies))
				for _, rawDep := range m.Dependencies {
					depStr, ok := rawDep.(string)
					if !ok || depStr == "" {
						continue
					}
					deps = append(
						deps, catalog.Dependency{
							Ref:  catalog.VersionedRef{Ref: catalog.Ref{Name: input.ToProjectName(depStr), Provider: catalog.ProviderUnknown}, Ecosystem: catalog.EcosystemForge},
							Role: catalog.DependencyRequired,
						},
					)
				}
				if len(deps) > 0 {
					info.Dependencies = deps
				}
			}

			infos = append(infos, info)
		}

		return infos, nil
	}

	return nil, nil
}
