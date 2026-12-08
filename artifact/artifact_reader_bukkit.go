package artifact

import (
	"archive/zip"
	"strings"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/input"
	"github.com/mclucy/lucy/version"
	"go.yaml.in/yaml/v4"
)

const (
	bukkitPluginDescriptorPath = "plugin.yml"
	paperPluginDescriptorPath  = "paper-plugin.yml"
)

type bukkitPluginDescriptor struct {
	Name              string   `yaml:"name"`
	Version           string   `yaml:"version"`
	Main              string   `yaml:"main"`
	Description       string   `yaml:"description"`
	Author            string   `yaml:"author"`
	Authors           []string `yaml:"authors"`
	Website           string   `yaml:"website"`
	APIVersion        string   `yaml:"api-version"`
	API               []string `yaml:"api"`
	Provides          []string `yaml:"provides"`
	Depend            []string `yaml:"depend"`
	SoftDepend        []string `yaml:"softdepend"`
	LoadBefore        []string `yaml:"loadbefore"`
	Libraries         []string `yaml:"libraries"`
	PaperPluginLoader string   `yaml:"paper-plugin-loader"`
	Dependencies      map[string]map[string]struct {
		Required      *bool  `yaml:"required"`
		Load          string `yaml:"load"`
		JoinClasspath *bool  `yaml:"join-classpath"`
	} `yaml:"dependencies"`
}

// decodeBukkitDescriptor reads the descriptor a Bukkit or Paper runtime loads.
// A paper-plugin.yml descriptor takes precedence over plugin.yml, and both
// loaders record the module as Bukkit. A package read reports plugin.yml,
// which carries the published metadata.
func decodeBukkitDescriptor(
	zipRdr *zip.Reader,
	request descriptorRead,
) (*decodedDescriptor, error) {
	path := paperPluginDescriptorPath
	if request.view == packageDescriptors {
		path = bukkitPluginDescriptorPath
	}
	descriptor, path, err := readBukkitPluginDescriptor(zipRdr, path, request.inputs)
	if err != nil {
		return nil, err
	}
	if descriptor == nil && request.view != packageDescriptors {
		descriptor, path, err = readBukkitPluginDescriptor(
			zipRdr,
			bukkitPluginDescriptorPath,
			request.inputs,
		)
		if err != nil {
			return nil, err
		}
	}
	if descriptor == nil {
		return nil, nil
	}
	return bukkitDecodedDescriptor(descriptor, path, request.member, request.view)
}

func readBukkitPluginDescriptor(
	zipRdr *zip.Reader,
	name string,
	inputs *descriptorInputs,
) (*bukkitPluginDescriptor, string, error) {
	descriptor, err := descriptorInput(inputs, name, func() (*bukkitPluginDescriptor, error) {
		raw, err := readZipEntryBytes(zipRdr, name)
		if err != nil || raw == nil {
			return nil, err
		}
		descriptor := &bukkitPluginDescriptor{}
		if err := yaml.Load(raw, descriptor); err != nil {
			return nil, err
		}
		return descriptor, nil
	})
	return descriptor, name, err
}

func bukkitDecodedDescriptor(
	descriptor *bukkitPluginDescriptor,
	descriptorPath string,
	member string,
	view descriptorView,
) (*decodedDescriptor, error) {
	if view == packageDescriptors &&
		(strings.TrimSpace(descriptor.Name) == "" ||
			strings.TrimSpace(descriptor.Version) == "" ||
			strings.TrimSpace(descriptor.Main) == "") {
		return nil, nil
	}
	module := catalog.DescriptorModule{
		ID:             descriptor.Name,
		Version:        version.Version(descriptor.Version),
		Ecosystem:      catalog.EcosystemBukkit,
		VersionDialect: version.DialectOpaque,
		NestedPath:     member,
		DescriptorPath: descriptorPath,
		APIVersion:     descriptor.APIVersion,
		Provides:       descriptor.Provides,
		Dependencies:   bukkitModuleDependencies(descriptor),
	}
	if view != packageDescriptors {
		return &decodedDescriptor{
			Modules: []decodedModule{moduleOnly{Module: module}},
		}, nil
	}
	platform := detectBukkitPluginPlatform(descriptor)
	return &decodedDescriptor{Modules: []decodedModule{packageView{
		Module:    module,
		Ecosystem: platform,
		Version:   version.Version(strings.TrimSpace(descriptor.Version)),
		Metadata: catalog.Metadata{
			Title:       strings.TrimSpace(descriptor.Name),
			Description: strings.TrimSpace(descriptor.Description),
			Authors: trimmedPersons(
				append([]string{descriptor.Author}, descriptor.Authors...),
			),
			URLs: bukkitDescriptorURLs(descriptor.Website),
		},
		Dependencies: bukkitPackageDependencies(descriptor, platform),
	}}}, nil
}

func bukkitModuleDependencies(
	descriptor *bukkitPluginDescriptor,
) []catalog.DescriptorDependency {
	dependencies := make(
		[]catalog.DescriptorDependency,
		0,
		len(descriptor.Depend)+len(descriptor.SoftDepend)+
			len(descriptor.LoadBefore),
	)
	for _, group := range []struct {
		names    []string
		role     catalog.DependencyRole
		ordering string
	}{
		{descriptor.Depend, catalog.DependencyRequired, "AFTER"},
		{descriptor.SoftDepend, catalog.DependencyOptional, "AFTER"},
		{descriptor.LoadBefore, catalog.DependencyOptional, "BEFORE"},
	} {
		for _, name := range group.names {
			if name = strings.TrimSpace(name); name == "" {
				continue
			}
			dependencies = append(dependencies, catalog.DescriptorDependency{
				ID:       name,
				Role:     group.role,
				Ordering: group.ordering,
			})
		}
	}
	for phase, deps := range descriptor.Dependencies {
		for id, dep := range deps {
			kind := catalog.DependencyRequired
			if dep.Required != nil && !*dep.Required {
				kind = catalog.DependencyOptional
			}
			dependencies = append(dependencies, catalog.DescriptorDependency{
				ID:            id,
				Role:          kind,
				Phase:         phase,
				Load:          dep.Load,
				JoinClasspath: dep.JoinClasspath == nil || *dep.JoinClasspath,
			})
		}
	}
	return dependencies
}

// bukkitPackageDependencies keeps the reader view to plugin.yml's depend and
// softdepend lists.
func bukkitPackageDependencies(
	descriptor *bukkitPluginDescriptor,
	platform catalog.Ecosystem,
) []catalog.Dependency {
	dependencies := make(
		[]catalog.Dependency,
		0,
		len(descriptor.Depend)+len(descriptor.SoftDepend),
	)
	for _, group := range []struct {
		names []string
		role  catalog.DependencyRole
	}{
		{descriptor.Depend, catalog.DependencyRequired},
		{descriptor.SoftDepend, catalog.DependencyOptional},
	} {
		for _, name := range group.names {
			if name = strings.TrimSpace(name); name == "" {
				continue
			}
			dependencies = append(dependencies, catalog.Dependency{
				Ref: catalog.VersionedRef{
					Ref: catalog.Ref{
						Name:     input.ToProjectName(name),
						Provider: catalog.ProviderUnknown,
					},
					Ecosystem: platform,
				},
				Role: group.role,
			})
		}
	}
	return dependencies
}

func detectBukkitPluginPlatform(
	descriptor *bukkitPluginDescriptor,
) catalog.Ecosystem {
	if descriptor.PaperPluginLoader != "" || len(descriptor.Libraries) > 0 {
		return catalog.EcosystemPaper
	}
	for _, list := range [][]string{
		descriptor.API,
		descriptor.Depend,
		descriptor.SoftDepend,
	} {
		for _, entry := range list {
			switch strings.ToLower(strings.TrimSpace(entry)) {
			case "paper", "folia", "leaves":
				return catalog.EcosystemPaper
			}
		}
	}
	return catalog.EcosystemBukkit
}

func bukkitDescriptorURLs(website string) []catalog.URL {
	website = strings.TrimSpace(website)
	if website == "" {
		return nil
	}
	return []catalog.URL{{Name: "Website", Type: catalog.URLHome, URL: website}}
}
