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

// decodeVelocityDescriptor reads velocity-plugin.json.
func decodeVelocityDescriptor(
	zipRdr *zip.Reader,
	request descriptorRead,
) (*decodedDescriptor, error) {
	if request.view != packageDescriptors {
		return nil, nil
	}
	raw, err := readZipEntryBytes(zipRdr, "velocity-plugin.json")
	if err != nil || raw == nil {
		return nil, err
	}
	var descriptor velocityPluginDescriptor
	if err := unmarshalDescriptor(raw, &descriptor); err != nil {
		return nil, err
	}
	var urls []catalog.URL
	if descriptor.URL != "" {
		urls = append(urls, catalog.URL{
			Name: "Homepage",
			Type: catalog.URLHome,
			URL:  descriptor.URL,
		})
	}
	return proxyDescriptorView(
		descriptor.ID,
		descriptor.Name,
		descriptor.Description,
		descriptor.Version,
		"velocity-plugin.json",
		catalog.EcosystemVelocity,
		persons(descriptor.Authors),
		urls,
	), nil
}

// decodeBungeeCordDescriptor reads bungee.yml.
func decodeBungeeCordDescriptor(
	zipRdr *zip.Reader,
	request descriptorRead,
) (*decodedDescriptor, error) {
	if request.view != packageDescriptors {
		return nil, nil
	}
	raw, err := readZipEntryBytes(zipRdr, "bungee.yml")
	if err != nil || raw == nil {
		return nil, err
	}
	var descriptor bungeeCordPluginDescriptor
	if err := yaml.Load(raw, &descriptor); err != nil {
		return nil, err
	}
	var urls []catalog.URL
	if descriptor.Website != "" {
		urls = append(urls, catalog.URL{
			Name: "Website",
			Type: catalog.URLHome,
			URL:  descriptor.Website,
		})
	}
	return proxyDescriptorView(
		descriptor.Name,
		descriptor.Name,
		descriptor.Description,
		descriptor.Version,
		"bungee.yml",
		catalog.EcosystemBungeeCord,
		bungeePersons(descriptor.Author, descriptor.Authors),
		urls,
	), nil
}

// bungeePersons lists the single author before the author array, as bungee.yml
// declares both.
func bungeePersons(author string, authors []string) []catalog.Person {
	if author == "" {
		return persons(authors)
	}
	return persons(append([]string{author}, authors...))
}

// proxyDescriptorView builds the package-only view both proxy descriptors
// share.
func proxyDescriptorView(
	id, title, description, versionText, descriptorPath string,
	ecosystem catalog.Ecosystem,
	authors []catalog.Person,
	urls []catalog.URL,
) *decodedDescriptor {
	return &decodedDescriptor{Modules: []decodedModule{packageView{
		Module: catalog.DescriptorModule{
			ID:             id,
			Version:        version.Version(versionText),
			Ecosystem:      ecosystem,
			DescriptorPath: descriptorPath,
		},
		Metadata: catalog.Metadata{
			Title:       title,
			Description: description,
			Authors:     authors,
			URLs:        urls,
		},
	}}}
}
