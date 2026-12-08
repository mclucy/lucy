package artifact

import (
	"archive/zip"
	"cmp"
	"strings"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/input"
	"github.com/mclucy/lucy/internal/fileschema"
	"github.com/mclucy/lucy/version"
)

const spongePluginMetadataPath = "META-INF/sponge_plugins.json"

// decodeSpongeDescriptor reads META-INF/sponge_plugins.json. The descriptor
// carries package metadata only.
func decodeSpongeDescriptor(
	zipRdr *zip.Reader,
	request descriptorRead,
) (*decodedDescriptor, error) {
	if request.view != packageDescriptors {
		return nil, nil
	}
	raw, err := readZipEntryBytes(zipRdr, spongePluginMetadataPath)
	if err != nil || raw == nil {
		return nil, err
	}
	var metadata fileschema.FileSpongePluginsIdentifier
	if err := unmarshalDescriptor(raw, &metadata); err != nil {
		return nil, err
	}
	modules := make([]decodedModule, 0, len(metadata.Plugins))
	for _, plugin := range metadata.Plugins {
		view, err := spongePluginView(&metadata, plugin)
		if err != nil {
			return nil, err
		}
		if view != nil {
			modules = append(modules, *view)
		}
	}
	return &decodedDescriptor{Modules: modules}, nil
}

// spongePluginView reports the plugins the server loads. A loader entry and an
// entrypoint identify a loadable plugin; a plugin without either stays out of
// the inventory.
func spongePluginView(
	metadata *fileschema.FileSpongePluginsIdentifier,
	plugin fileschema.FileSpongePluginMetadata,
) (*packageView, error) {
	pluginVersion := strings.TrimSpace(plugin.Version)
	if pluginVersion == "" {
		pluginVersion = strings.TrimSpace(metadata.Global.Version)
	}
	if strings.TrimSpace(metadata.Loader.Name) == "" ||
		strings.TrimSpace(metadata.Loader.Version) == "" ||
		strings.TrimSpace(plugin.ID) == "" ||
		strings.TrimSpace(plugin.Entrypoint) == "" ||
		pluginVersion == "" {
		return nil, nil
	}
	view := packageView{
		Module: catalog.DescriptorModule{
			ID:             plugin.ID,
			Version:        version.Version(pluginVersion),
			Ecosystem:      catalog.EcosystemSponge,
			DescriptorPath: spongePluginMetadataPath,
		},
		Metadata: catalog.Metadata{
			Title:       cmp.Or(plugin.Name, plugin.ID),
			Description: plugin.Description,
			License:     strings.Join(metadata.License, ", "),
			Authors:     spongeContributors(metadata, plugin),
			URLs:        spongeLinks(metadata, plugin),
		},
	}
	dependencies, err := spongeDependencies(metadata, plugin)
	if err != nil {
		return nil, err
	}
	view.Dependencies = dependencies
	return &view, nil
}

// spongeContributors prefers the plugin list over the global one.
func spongeContributors(
	metadata *fileschema.FileSpongePluginsIdentifier,
	plugin fileschema.FileSpongePluginMetadata,
) []catalog.Person {
	contributors := metadata.Global.Contributors
	if len(plugin.Contributors) > 0 {
		contributors = plugin.Contributors
	}
	people := make([]catalog.Person, 0, len(contributors))
	for _, contributor := range contributors {
		if strings.TrimSpace(contributor.Name) == "" {
			continue
		}
		people = append(people, catalog.Person{
			Name: contributor.Name,
			Role: contributor.Description,
		})
	}
	return people
}

// spongeLinks prefers a plugin link over the global one for each field.
func spongeLinks(
	metadata *fileschema.FileSpongePluginsIdentifier,
	plugin fileschema.FileSpongePluginMetadata,
) []catalog.URL {
	links := [][3]string{
		{"homepage", "Homepage", cmp.Or(strings.TrimSpace(plugin.Links.Homepage), strings.TrimSpace(metadata.Global.Links.Homepage))},
		{"source", "Source", cmp.Or(strings.TrimSpace(plugin.Links.Source), strings.TrimSpace(metadata.Global.Links.Source))},
		{"issues", "Issues", cmp.Or(strings.TrimSpace(plugin.Links.Issues), strings.TrimSpace(metadata.Global.Links.Issues))},
	}
	kinds := []catalog.URLType{catalog.URLHome, catalog.URLSource, catalog.URLIssues}
	urls := make([]catalog.URL, 0, len(links))
	for i, link := range links {
		if link[2] != "" {
			urls = append(urls, catalog.URL{Name: link[1], Type: kinds[i], URL: link[2]})
		}
	}
	return urls
}

// spongeDependencies prefers the plugin list over the global one. SpongeAPI
// pins the platform, not a package.
func spongeDependencies(
	metadata *fileschema.FileSpongePluginsIdentifier,
	plugin fileschema.FileSpongePluginMetadata,
) ([]catalog.Dependency, error) {
	specs := metadata.Global.Dependencies
	if len(plugin.Dependencies) > 0 {
		specs = plugin.Dependencies
	}
	dependencies := make([]catalog.Dependency, 0, len(specs))
	for _, spec := range specs {
		id := strings.TrimSpace(spec.ID)
		versionText := strings.TrimSpace(spec.Version)
		if id == "" || versionText == "" || strings.EqualFold(id, "spongeapi") {
			continue
		}
		constraint, err := version.ParseConstraint(versionText, version.DialectMaven)
		if err != nil {
			return nil, err
		}
		role := catalog.DependencyRequired
		if spec.Optional {
			role = catalog.DependencyOptional
		}
		dependencies = append(dependencies, catalog.Dependency{
			Ref: catalog.VersionedRef{
				Ref: catalog.Ref{
					Name:     input.ToProjectName(id),
					Provider: catalog.ProviderUnknown,
				},
				Ecosystem: catalog.EcosystemSponge,
			},
			Constraint: constraint,
			Role:       role,
		})
	}
	return dependencies, nil
}
