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
	FoliaSupported    bool     `yaml:"folia-supported"`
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
	if request.view == packageDescriptors {
		descriptor, name, err := readBukkitPluginDescriptor(
			zipRdr,
			bukkitPluginDescriptorPath,
			request.inputs,
		)
		if err != nil || descriptor == nil {
			return nil, err
		}
		return bukkitDecodedDescriptor(
			descriptor,
			name,
			request.member,
			request.view,
		)
	}
	descriptor, name, err := readBukkitPluginDescriptor(
		zipRdr,
		paperPluginDescriptorPath,
		request.inputs,
	)
	if err != nil {
		return nil, err
	}
	if descriptor == nil {
		descriptor, name, err = readBukkitPluginDescriptor(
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
	return bukkitDecodedDescriptor(
		descriptor,
		name,
		request.member,
		request.view,
	)
}

func readBukkitPluginDescriptor(
	zipRdr *zip.Reader,
	name string,
	inputs *descriptorInputs,
) (*bukkitPluginDescriptor, string, error) {
	descriptor, err := descriptorInput(inputs, name, func() (*bukkitPluginDescriptor, error) {
		return parseBukkitPluginDescriptor(zipRdr, name)
	})
	return descriptor, name, err
}

func parseBukkitPluginDescriptor(zipRdr *zip.Reader, name string) (*bukkitPluginDescriptor, error) {
	raw, err := readZipEntryBytes(zipRdr, name)
	if err != nil || raw == nil {
		return nil, err
	}
	descriptor := &bukkitPluginDescriptor{}
	if err := yaml.Load(raw, descriptor); err != nil {
		return nil, err
	}
	return descriptor, nil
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
		FoliaSupported: descriptor.FoliaSupported,
		Provides:       descriptor.Provides,
		Dependencies:   bukkitModuleDependencies(descriptor),
	}
	if view != packageDescriptors {
		return &decodedDescriptor{
			Modules: []decodedModule{moduleOnly{Module: module}},
		}, nil
	}
	platform := detectBukkitPluginPlatform(descriptor)
	decoded := packageView{
		Module:    module,
		Ecosystem: platform,
		Version:   version.Version(strings.TrimSpace(descriptor.Version)),
		Metadata: catalog.Metadata{
			Title:       strings.TrimSpace(descriptor.Name),
			Description: strings.TrimSpace(descriptor.Description),
			Authors: bukkitDescriptorAuthors(
				descriptor.Author,
				descriptor.Authors,
			),
			URLs: bukkitDescriptorURLs(descriptor.Website),
		},
		Dependencies: bukkitPackageDependencies(descriptor, platform),
	}
	return &decodedDescriptor{Modules: []decodedModule{decoded}}, nil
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
	dependencies = appendBukkitModuleDependencies(
		dependencies,
		descriptor.Depend,
		catalog.DependencyRequired,
		"AFTER",
	)
	dependencies = appendBukkitModuleDependencies(
		dependencies,
		descriptor.SoftDepend,
		catalog.DependencyOptional,
		"AFTER",
	)
	dependencies = appendBukkitModuleDependencies(
		dependencies,
		descriptor.LoadBefore,
		catalog.DependencyOptional,
		"BEFORE",
	)
	for phase, deps := range descriptor.Dependencies {
		for id, dep := range deps {
			kind := catalog.DependencyRequired
			if dep.Required != nil && !*dep.Required {
				kind = catalog.DependencyOptional
			}
			join := dep.JoinClasspath == nil || *dep.JoinClasspath
			dependencies = append(
				dependencies,
				catalog.DescriptorDependency{
					ID:            id,
					Role:          kind,
					Phase:         phase,
					Load:          dep.Load,
					JoinClasspath: join,
				},
			)
		}
	}
	return dependencies
}

func appendBukkitModuleDependencies(
	dependencies []catalog.DescriptorDependency,
	names []string,
	kind catalog.DependencyRole,
	ordering string,
) []catalog.DescriptorDependency {
	for _, name := range names {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		dependencies = append(
			dependencies,
			catalog.DescriptorDependency{
				ID:       name,
				Role:     kind,
				Ordering: ordering,
			},
		)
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
	dependencies = appendBukkitPackageDependencies(
		dependencies,
		platform,
		descriptor.Depend,
		catalog.DependencyRequired,
	)
	dependencies = appendBukkitPackageDependencies(
		dependencies,
		platform,
		descriptor.SoftDepend,
		catalog.DependencyOptional,
	)
	return dependencies
}

func appendBukkitPackageDependencies(
	dependencies []catalog.Dependency,
	platform catalog.Ecosystem,
	names []string,
	role catalog.DependencyRole,
) []catalog.Dependency {
	for _, name := range names {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		dependencies = append(
			dependencies,
			catalog.Dependency{
				Ref: catalog.VersionedRef{
					Ref: catalog.Ref{
						Name:     input.ToProjectName(name),
						Provider: catalog.ProviderUnknown,
					},
					Ecosystem: platform,
				},
				Role: role,
			},
		)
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

func bukkitDescriptorAuthors(author string, authors []string) []catalog.Person {
	people := make([]catalog.Person, 0, len(authors)+1)
	if trimmed := strings.TrimSpace(author); trimmed != "" {
		people = append(people, catalog.Person{Name: trimmed})
	}
	for _, item := range authors {
		if trimmed := strings.TrimSpace(item); trimmed != "" {
			people = append(people, catalog.Person{Name: trimmed})
		}
	}
	return people
}

func bukkitDescriptorURLs(website string) []catalog.URL {
	website = strings.TrimSpace(website)
	if website == "" {
		return nil
	}

	return []catalog.URL{
		{
			Name: "Website",
			Type: catalog.URLHome,
			URL:  website,
		},
	}
}
