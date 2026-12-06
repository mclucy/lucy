package artifact

import (
	"archive/zip"
	"cmp"
	"errors"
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
	for _, f := range zipRdr.File {
		if f.Name != spongePluginMetadataPath {
			continue
		}

		rc, err := f.Open()
		if err != nil {
			return nil, err
		}

		var metadata fileschema.FileSpongePluginsIdentifier
		decodeErr := readDescriptorJSON(rc, &metadata)
		if err := errors.Join(decodeErr, rc.Close()); err != nil {
			return nil, err
		}

		if !validSpongeMetadata(&metadata) {
			return &decodedDescriptor{}, nil
		}

		modules := make([]decodedModule, 0, len(metadata.Plugins))
		for _, plugin := range metadata.Plugins {
			view, ok, err := translateSpongePlugin(&metadata, plugin)
			if err != nil {
				return nil, err
			}
			if ok {
				modules = append(modules, view)
			}
		}
		return &decodedDescriptor{Modules: modules}, nil
	}

	return nil, nil
}

func validSpongeMetadata(metadata *fileschema.FileSpongePluginsIdentifier) bool {
	if strings.TrimSpace(metadata.Loader.Name) == "" ||
		strings.TrimSpace(metadata.Loader.Version) == "" ||
		len(metadata.Plugins) == 0 {
		return false
	}

	for _, plugin := range metadata.Plugins {
		if hasConcreteSpongePluginIdentity(metadata, plugin) {
			return true
		}
	}

	return false
}

func hasConcreteSpongePluginIdentity(
	metadata *fileschema.FileSpongePluginsIdentifier,
	plugin fileschema.FileSpongePluginMetadata,
) bool {
	if strings.TrimSpace(plugin.ID) == "" || strings.TrimSpace(plugin.Entrypoint) == "" {
		return false
	}
	return strings.TrimSpace(resolveSpongePluginVersion(metadata, plugin)) != ""
}

func translateSpongePlugin(
	metadata *fileschema.FileSpongePluginsIdentifier,
	plugin fileschema.FileSpongePluginMetadata,
) (packageView, bool, error) {
	if !hasConcreteSpongePluginIdentity(metadata, plugin) {
		return packageView{}, false, nil
	}

	pluginVersion := resolveSpongePluginVersion(metadata, plugin)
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
			Authors: translateSpongeContributors(
				resolveSpongePluginContributors(metadata, plugin),
			),
			URLs: translateSpongeLinks(
				resolveSpongePluginLinks(metadata, plugin),
			),
		},
	}

	deps, err := translateSpongeDependencies(
		resolveSpongePluginDependencies(metadata, plugin),
	)
	if err != nil {
		return packageView{}, false, err
	}
	if len(deps) > 0 {
		view.Dependencies = deps
	}

	return view, true, nil
}

func resolveSpongePluginVersion(
	metadata *fileschema.FileSpongePluginsIdentifier,
	plugin fileschema.FileSpongePluginMetadata,
) string {
	if v := strings.TrimSpace(plugin.Version); v != "" {
		return v
	}
	return strings.TrimSpace(metadata.Global.Version)
}

func resolveSpongePluginLinks(
	metadata *fileschema.FileSpongePluginsIdentifier,
	plugin fileschema.FileSpongePluginMetadata,
) struct {
	Homepage string
	Source   string
	Issues   string
} {
	links := struct {
		Homepage string
		Source   string
		Issues   string
	}{
		Homepage: metadata.Global.Links.Homepage,
		Source:   metadata.Global.Links.Source,
		Issues:   metadata.Global.Links.Issues,
	}
	if strings.TrimSpace(plugin.Links.Homepage) != "" {
		links.Homepage = plugin.Links.Homepage
	}
	if strings.TrimSpace(plugin.Links.Source) != "" {
		links.Source = plugin.Links.Source
	}
	if strings.TrimSpace(plugin.Links.Issues) != "" {
		links.Issues = plugin.Links.Issues
	}
	return links
}

func resolveSpongePluginContributors(
	metadata *fileschema.FileSpongePluginsIdentifier,
	plugin fileschema.FileSpongePluginMetadata,
) []struct {
	Name        string
	Description string
} {
	contributors := metadata.Global.Contributors
	if len(plugin.Contributors) > 0 {
		contributors = plugin.Contributors
	}
	resolved := make(
		[]struct {
			Name        string
			Description string
		}, 0, len(contributors),
	)
	for _, contributor := range contributors {
		resolved = append(
			resolved, struct {
				Name        string
				Description string
			}{
				Name:        contributor.Name,
				Description: contributor.Description,
			},
		)
	}
	return resolved
}

func resolveSpongePluginDependencies(
	metadata *fileschema.FileSpongePluginsIdentifier,
	plugin fileschema.FileSpongePluginMetadata,
) []struct {
	ID        string
	Version   string
	LoadOrder string
	Optional  bool
} {
	deps := metadata.Global.Dependencies
	if len(plugin.Dependencies) > 0 {
		deps = plugin.Dependencies
	}
	resolved := make(
		[]struct {
			ID        string
			Version   string
			LoadOrder string
			Optional  bool
		}, 0, len(deps),
	)
	for _, dep := range deps {
		resolved = append(
			resolved, struct {
				ID        string
				Version   string
				LoadOrder string
				Optional  bool
			}{
				ID:        dep.ID,
				Version:   dep.Version,
				LoadOrder: dep.LoadOrder,
				Optional:  dep.Optional,
			},
		)
	}
	return resolved
}

func translateSpongeContributors(
	contributors []struct {
		Name        string
		Description string
	},
) []catalog.Person {
	people := make([]catalog.Person, 0, len(contributors))
	for _, contributor := range contributors {
		if strings.TrimSpace(contributor.Name) == "" {
			continue
		}
		people = append(
			people, catalog.Person{
				Name: contributor.Name,
				Role: contributor.Description,
			},
		)
	}
	return people
}

func translateSpongeLinks(
	links struct {
		Homepage string
		Source   string
		Issues   string
	},
) []catalog.URL {
	urls := make([]catalog.URL, 0, 3)
	if homepage := strings.TrimSpace(links.Homepage); homepage != "" {
		urls = append(
			urls,
			catalog.URL{Name: "Homepage", Type: catalog.URLHome, URL: homepage},
		)
	}
	if source := strings.TrimSpace(links.Source); source != "" {
		urls = append(
			urls,
			catalog.URL{Name: "Source", Type: catalog.URLSource, URL: source},
		)
	}
	if issues := strings.TrimSpace(links.Issues); issues != "" {
		urls = append(
			urls,
			catalog.URL{Name: "Issues", Type: catalog.URLIssues, URL: issues},
		)
	}
	return urls
}

func translateSpongeDependencies(
	deps []struct {
		ID        string
		Version   string
		LoadOrder string
		Optional  bool
	},
) ([]catalog.Dependency, error) {
	translated := make([]catalog.Dependency, 0, len(deps))
	for _, dep := range deps {
		id := strings.TrimSpace(dep.ID)
		v := strings.TrimSpace(dep.Version)
		if id == "" || v == "" || strings.EqualFold(id, "spongeapi") {
			continue
		}
		constraint, err := version.ParseConstraint(v, version.DialectMaven)
		if err != nil {
			return nil, err
		}
		role := catalog.DependencyRequired
		if dep.Optional {
			role = catalog.DependencyOptional
		}
		translated = append(
			translated, catalog.Dependency{
				Ref:        catalog.VersionedRef{Ref: catalog.Ref{Name: input.ToProjectName(id), Provider: catalog.ProviderUnknown}, Ecosystem: catalog.EcosystemSponge},
				Constraint: constraint,
				Role:       role,
			},
		)
	}
	return translated, nil
}
