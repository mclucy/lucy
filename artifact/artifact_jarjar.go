package artifact

import (
	"archive/zip"
	"encoding/json/v2"
	"fmt"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/input"
	"github.com/mclucy/lucy/internal/fileschema"
	"github.com/mclucy/lucy/internal/fsutil"
	"github.com/mclucy/lucy/version"
)

const jarjarMetadataPath = "META-INF/jarjar/metadata.json"

// readJarjarMetadata parses the JarJar metadata shared by Forge and NeoForge.
// Module analysis must reject malformed metadata, because the loaders refuse
// the archive and its bundled identities never load. A missing file is valid.
func readJarjarMetadata(zipRdr *zip.Reader) (*fileschema.FileJarjar, error) {
	raw, err := readZipEntryBytes(zipRdr, jarjarMetadataPath)
	if err != nil {
		return nil, err
	}
	if raw == nil {
		return nil, nil
	}

	var meta fileschema.FileJarjar
	if err := json.Unmarshal(raw, &meta); err != nil {
		return nil, fmt.Errorf("decode JarJar metadata: %w", err)
	}
	return &meta, nil
}

// jarjarNestedPaths lists the archives JarJar adds to the loader's module
// layer.
func jarjarNestedPaths(meta *fileschema.FileJarjar) []string {
	if meta == nil {
		return nil
	}
	paths := make([]string, 0, len(meta.Jars))
	for _, jar := range meta.Jars {
		paths = append(paths, jar.Path)
	}
	return paths
}

// jarjarEmbeddedModIDs reads the module identities of bundled archives.
// readDescriptor decodes the nested archive with the loader's precedence.
func jarjarEmbeddedModIDs(
	zipRdr *zip.Reader,
	meta *fileschema.FileJarjar,
	readDescriptor func(*zip.Reader) (*decodedModsToml, error),
) map[string]bool {
	if meta == nil {
		return nil
	}

	modIDs := make(map[string]bool)
	_ = nestedArchives(
		zipRdr,
		jarjarNestedPaths(meta),
		fsutil.MaxZipEntryBytes,
		func(_ string, nested *zip.Reader, err error) error {
			if err != nil || nested == nil {
				return nil
			}
			descriptor, err := readDescriptor(nested)
			if err != nil || descriptor == nil {
				return nil
			}
			for _, mod := range descriptor.Identifier.Mods {
				if mod.ModID != "" {
					modIDs[mod.ModID] = true
				}
			}
			return nil
		},
	)
	return modIDs
}

// jarjarEmbeddedDependencies lists the Maven coordinates JarJar resolves.
func jarjarEmbeddedDependencies(
	meta *fileschema.FileJarjar,
) ([]catalog.Dependency, error) {
	if meta == nil {
		return nil, nil
	}

	dependencies := make([]catalog.Dependency, 0, len(meta.Jars))
	for _, entry := range meta.Jars {
		constraint, err := version.ParseConstraint(
			entry.Version.Range,
			version.DialectMaven,
		)
		if err != nil {
			return nil, err
		}
		dependencies = append(
			dependencies,
			catalog.Dependency{
				Ref: catalog.VersionedRef{
					Ref: catalog.Ref{
						Name: input.ToProjectName(
							entry.Identifier.Group + ":" +
								entry.Identifier.Artifact,
						),
						Provider: catalog.ProviderUnknown,
					},
					Ecosystem: catalog.EcosystemUnspecified,
				},
				Constraint: constraint,
				Role:       catalog.DependencyEmbedded,
				Mandatory:  true,
			},
		)
	}
	return dependencies, nil
}
