package mcdr

import (
	"time"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/upstream"
)

// pluginInfo is the "plugin" section of
// https://api.mcdreforged.com/catalogue/{plugin_id}/all.json.
type pluginInfo struct {
	Authors    []string `json:"authors"`
	Repository string   `json:"repository"`
}

type author struct {
	Name string `json:"name"`
	Link string `json:"link"`
}

// authorSummary is the catalogue-wide author index from
// https://api.mcdreforged.com/catalogue/authors.json, which keeps the author
// links the aggregate omits.
type authorSummary struct {
	Authors map[string]author `json:"authors"`
}

// pluginAll is the official per-plugin catalogue aggregate. The catalogue
// documents a section as null when refreshing it failed, so Info treats those
// sections as optional. Release history uses the narrower release.json.
type pluginAll struct {
	Meta       *pluginMeta `json:"meta"`
	Plugin     *pluginInfo `json:"plugin"`
	Repository *pluginRepo `json:"repository"`
}

// pluginRelease is https://api.mcdreforged.com/catalogue/{plugin_id}/release.json.
type pluginRelease struct {
	ID       string    `json:"id"`
	Releases []release `json:"releases"`
}

type release struct {
	TagName    string     `json:"tag_name"`
	CreatedAt  time.Time  `json:"created_at"`
	Prerelease bool       `json:"prerelease"`
	Asset      asset      `json:"asset"`
	Meta       pluginMeta `json:"meta"`
}

// Channel reports the stability channel from the release's prerelease flag.
func (r release) Channel() upstream.ReleaseChannel {
	if r.Prerelease {
		return upstream.ReleaseChannelBeta
	}
	return upstream.ReleaseChannelRelease
}

// ToBuild maps a catalogue release to its MCDR compatibility.
func (r release) ToBuild() upstream.Build {
	return upstream.Build{
		Version:   r.Meta.Version,
		Loaders:   []string{"mcdr"},
		Channel:   string(r.Channel()),
		Published: r.CreatedAt,
	}
}

type asset struct {
	ID                 int    `json:"id"`
	Name               string `json:"name"`
	BrowserDownloadUrl string `json:"browser_download_url"`
	HashSha256         string `json:"hash_sha256"`
}

// pluginMeta is the "meta" section of the aggregate document.
type pluginMeta struct {
	Name         string            `json:"name"`
	Version      string            `json:"version"`
	Link         string            `json:"link"`
	Dependencies map[string]string `json:"dependencies"`
	Description  struct {
		EnUs string `json:"en_us"`
	} `json:"description"`
}

// pluginRepo is the "repository" section of the aggregate document.
type pluginRepo struct {
	Readme  string `json:"readme"`
	HtmlUrl string `json:"html_url"`
	License *struct {
		Name string `json:"name"`
	} `json:"license"`
}

type rawProjectInformation struct {
	Info        *pluginInfo
	Meta        *pluginMeta
	Repository  *pluginRepo
	AuthorLinks map[string]string
}

func (r rawProjectInformation) ToProjectInformation() catalog.Metadata {
	info := catalog.Metadata{
		Authors: make([]catalog.Person, 0),
		URLs:    make([]catalog.URL, 0),
		License: "n/a",
	}
	if r.Meta != nil {
		info.Title = r.Meta.Name
		info.Brief = r.Meta.Description.EnUs
		if r.Meta.Link != "" {
			info.URLs = append(info.URLs, catalog.URL{
				Name: "Plugin Page",
				Type: catalog.URLHome,
				URL:  r.Meta.Link,
			})
		}
	}
	if r.Repository != nil {
		info.Description = r.Repository.Readme
		info.DescriptionURL = r.Repository.HtmlUrl
		if r.Repository.License != nil {
			info.License = r.Repository.License.Name
		}
	}
	if r.Info != nil {
		for _, name := range r.Info.Authors {
			if name == "" {
				continue
			}
			info.Authors = append(info.Authors, catalog.Person{
				Name: name,
				URL:  r.AuthorLinks[name],
			})
		}
		if r.Info.Repository != "" {
			info.URLs = append(info.URLs, catalog.URL{
				Name: "SourceGitHub Repo",
				Type: catalog.URLSource,
				URL:  r.Info.Repository,
			})
		}
	}
	return info
}
