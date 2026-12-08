package artifact

import (
	"archive/zip"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"strings"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/internal/fileschema"
	"github.com/mclucy/lucy/version"
)

func decodeMCDRDescriptor(
	zipRdr *zip.Reader,
	request descriptorRead,
) (*decodedDescriptor, error) {
	descriptor, err := descriptorInput(request.inputs, "mcdreforged.plugin.json", func() (*fileschema.FileMcdrPluginIdentifier, error) {
		raw, err := readZipEntryBytes(zipRdr, "mcdreforged.plugin.json")
		if err != nil || raw == nil {
			return nil, err
		}
		return parseMCDRPluginFile(raw)
	})
	if err != nil || descriptor == nil {
		return nil, err
	}
	return mcdrDecodedDescriptor(zipRdr, descriptor, request.member, request.view)
}

func parseMCDRPluginFile(raw []byte) (*fileschema.FileMcdrPluginIdentifier, error) {
	descriptor := &fileschema.FileMcdrPluginIdentifier{}
	if err := unmarshalDescriptor(raw, descriptor); err != nil {
		return nil, err
	}
	return descriptor, nil
}

func mcdrDecodedDescriptor(
	zipRdr *zip.Reader,
	descriptor *fileschema.FileMcdrPluginIdentifier,
	member string,
	view descriptorView,
) (*decodedDescriptor, error) {
	module := catalog.DescriptorModule{
		ID:             descriptor.ID,
		Version:        version.Version(descriptor.Version),
		Ecosystem:      catalog.EcosystemMCDR,
		VersionDialect: version.DialectMCDR,
		NestedPath:     member,
		DescriptorPath: "mcdreforged.plugin.json",
		Dependencies:   []catalog.DescriptorDependency{},
	}
	for id, rangeText := range descriptor.Dependencies {
		module.Dependencies = append(module.Dependencies, catalog.DescriptorDependency{
			ID:         id,
			Role:       catalog.DependencyRequired,
			Constraint: rangeText,
		})
	}
	for _, requirement := range descriptor.Requirements {
		module.Dependencies = append(module.Dependencies, catalog.DescriptorDependency{
			ID:   requirement,
			Role: catalog.DependencyPython,
		})
	}
	if zipRdr != nil {
		files, err := mcdrRequirementFiles(descriptor.RequirementsFile)
		if err != nil {
			return nil, err
		}
		if len(files) == 0 {
			files = []string{"requirements.txt"}
		}
		for _, name := range files {
			content, err := readZipEntryBytes(zipRdr, name)
			if err != nil {
				return nil, err
			}
			if content == nil {
				continue
			}
			for _, requirement := range mcdrRequirements(content) {
				module.Dependencies = append(
					module.Dependencies,
					catalog.DescriptorDependency{
						ID:   requirement,
						Role: catalog.DependencyPython,
					},
				)
			}
		}
	}

	var decoded decodedModule = moduleOnly{Module: module}
	if view == packageDescriptors {
		dependencies, err := packageDependenciesFromModule(
			module,
			catalog.EcosystemMCDR,
			nil,
			nil,
		)
		if err != nil {
			return nil, err
		}
		decoded = packageView{
			Module:       module,
			Metadata:     mcdrMetadata(descriptor),
			Dependencies: dependencies,
		}
	}
	return &decodedDescriptor{Modules: []decodedModule{decoded}}, nil
}

func mcdrMetadata(descriptor *fileschema.FileMcdrPluginIdentifier) catalog.Metadata {
	authors := make([]catalog.Person, len(descriptor.Author))
	for i, author := range descriptor.Author {
		authors[i] = catalog.Person{Name: author}
	}
	urls := make([]catalog.URL, 0, 1)
	if descriptor.Link != "" {
		urls = append(
			urls,
			catalog.URL{
				Name: "Link",
				Type: catalog.URLSource,
				URL:  descriptor.Link,
			},
		)
	}
	return catalog.Metadata{
		Title:       descriptor.Name,
		Description: descriptor.Description.EnUs,
		Authors:     authors,
		URLs:        urls,
	}
}

func mcdrRequirementFiles(raw jsontext.Value) ([]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var one string
	if err := json.Unmarshal(raw, &one); err == nil {
		if one == "" {
			return nil, nil
		}
		return []string{one}, nil
	}
	var many []string
	if err := json.Unmarshal(raw, &many); err != nil {
		return nil, err
	}
	return many, nil
}

func mcdrRequirements(content []byte) []string {
	var requirements []string
	for line := range strings.SplitSeq(string(content), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "-") {
			continue
		}
		requirements = append(requirements, line)
	}
	return requirements
}
