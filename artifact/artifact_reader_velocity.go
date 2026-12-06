package artifact

import (
	"archive/zip"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/version"
	"go.yaml.in/yaml/v4"
)

type velocityPluginDescriptor struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Version     string   `json:"version"`
	Description string   `json:"description"`
	Authors     []string `json:"authors"`
	URL         string   `json:"url"`
}

type bungeeCordPluginDescriptor struct {
	Name        string   `yaml:"name"`
	Version     string   `yaml:"version"`
	Description string   `yaml:"description"`
	Author      string   `yaml:"author"`
	Authors     []string `yaml:"authors"`
	Website     string   `yaml:"website"`
}

// decodeVelocityDescriptor reads velocity-plugin.json. The descriptor carries
// package metadata only.
func decodeVelocityDescriptor(
	zipRdr *zip.Reader,
	request descriptorRead,
) (*decodedDescriptor, error) {
	if request.view != packageDescriptors {
		return nil, nil
	}
	for _, f := range zipRdr.File {
		if f.Name != "velocity-plugin.json" {
			continue
		}

		rc, err := f.Open()
		if err != nil {
			return nil, err
		}

		descriptor := &velocityPluginDescriptor{}
		decodeErr := readDescriptorJSON(rc, descriptor)
		closeErr := rc.Close()
		if decodeErr != nil {
			return nil, decodeErr
		}
		if closeErr != nil {
			return nil, closeErr
		}

		authors := make([]catalog.Person, 0, len(descriptor.Authors))
		for _, author := range descriptor.Authors {
			authors = append(authors, catalog.Person{Name: author})
		}

		urls := make([]catalog.URL, 0, 1)
		if descriptor.URL != "" {
			urls = append(
				urls, catalog.URL{
					Name: "Homepage",
					Type: catalog.URLHome,
					URL:  descriptor.URL,
				},
			)
		}

		return &decodedDescriptor{Modules: []decodedModule{packageView{
			Module: catalog.DescriptorModule{
				ID:             descriptor.ID,
				Version:        version.Version(descriptor.Version),
				Ecosystem:      catalog.EcosystemVelocity,
				DescriptorPath: "velocity-plugin.json",
			},
			Metadata: catalog.Metadata{
				Title:       descriptor.Name,
				Description: descriptor.Description,
				Authors:     authors,
				URLs:        urls,
			},
		}}}, nil
	}

	return nil, nil
}

// decodeBungeeCordDescriptor reads bungee.yml. The descriptor carries package
// metadata only.
func decodeBungeeCordDescriptor(
	zipRdr *zip.Reader,
	request descriptorRead,
) (*decodedDescriptor, error) {
	if request.view != packageDescriptors {
		return nil, nil
	}
	for _, f := range zipRdr.File {
		if f.Name != "bungee.yml" {
			continue
		}

		rc, err := f.Open()
		if err != nil {
			return nil, err
		}

		descriptor := &bungeeCordPluginDescriptor{}
		loader, err := yaml.NewLoader(rc)
		if err != nil {
			_ = rc.Close()
			return nil, err
		}
		if err := loader.Load(descriptor); err != nil {
			_ = rc.Close()
			return nil, err
		}
		if err := rc.Close(); err != nil {
			return nil, err
		}

		authors := make([]catalog.Person, 0, len(descriptor.Authors)+1)
		if descriptor.Author != "" {
			authors = append(authors, catalog.Person{Name: descriptor.Author})
		}
		for _, author := range descriptor.Authors {
			authors = append(authors, catalog.Person{Name: author})
		}

		urls := make([]catalog.URL, 0, 1)
		if descriptor.Website != "" {
			urls = append(
				urls, catalog.URL{
					Name: "Website",
					Type: catalog.URLHome,
					URL:  descriptor.Website,
				},
			)
		}

		return &decodedDescriptor{Modules: []decodedModule{packageView{
			Module: catalog.DescriptorModule{
				ID:             descriptor.Name,
				Version:        version.Version(descriptor.Version),
				Ecosystem:      catalog.EcosystemBungeeCord,
				DescriptorPath: "bungee.yml",
			},
			Metadata: catalog.Metadata{
				Title:       descriptor.Name,
				Description: descriptor.Description,
				Authors:     authors,
				URLs:        urls,
			},
		}}}, nil
	}

	return nil, nil
}
