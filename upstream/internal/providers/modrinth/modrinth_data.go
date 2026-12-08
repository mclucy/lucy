package modrinth

import (
	"time"

	"github.com/mclucy/lucy/catalog"
)

// projectResponse is the Modrinth project schema, limited to the fields Lucy
// reads. See https://api.modrinth.com/v2/project/P7dR8mSH.
type projectResponse struct {
	ClientSide  string `json:"client_side"`
	ServerSide  string `json:"server_side"`
	ID          string `json:"id"`
	Slug        string `json:"slug"`
	ProjectType string `json:"project_type"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Body        string `json:"body"`
	DiscordUrl  string `json:"discord_url"`
	IssuesUrl   string `json:"issues_url"`
	SourceUrl   string `json:"source_url"`
	WikiUrl     string `json:"wiki_url"`
	License     struct {
		Name string `json:"name"`
	} `json:"license"`
	DonationUrls []struct {
		Platform string `json:"platform"`
		URL      string `json:"url"`
	} `json:"donation_urls"`
}

func (p *projectResponse) ToProjectInformation() (info catalog.Metadata) {
	info = catalog.Metadata{
		Title:       p.Title,
		Brief:       p.Description,
		Description: p.Body,
		License:     p.License.Name,
		URLs:        make([]catalog.URL, 0),
	}
	appendURL := func(name string, kind catalog.URLType, url string) {
		if url == "" {
			return
		}
		info.URLs = append(info.URLs, catalog.URL{Name: name, Type: kind, URL: url})
	}
	appendURL("Discord", catalog.URLForum, p.DiscordUrl)
	if p.IssuesUrl != "" {
		info.URLs = append(info.URLs, catalog.URL{
			Name: "Issues",
			Type: catalog.URLSource,
		})
	}
	appendURL("Source", catalog.URLSource, p.SourceUrl)
	appendURL("Wiki", catalog.URLWiki, p.WikiUrl)
	for _, donation := range p.DonationUrls {
		info.URLs = append(info.URLs, catalog.URL{
			Name: donation.Platform,
			Type: catalog.URLSponsor,
			URL:  donation.URL,
		})
	}
	return info
}

// searchResultResponse is the Modrinth search payload.
type searchResultResponse struct {
	Hits []*hit `json:"hits"`
}

type hit struct {
	Slug         string    `json:"slug"`
	Title        string    `json:"title"`
	Description  string    `json:"description"`
	Downloads    int       `json:"downloads"`
	DateModified time.Time `json:"date_modified"`
}

// versionResponse is the Modrinth version schema, limited to the fields Lucy
// reads. See https://api.modrinth.com/v2/version/F7LVluUL.
type versionResponse struct {
	GameVersions  []string               `json:"game_versions"`
	Loaders       []string               `json:"loaders"`
	ID            string                 `json:"id"`
	ProjectId     string                 `json:"project_id"`
	VersionNumber string                 `json:"version_number"`
	DatePublished time.Time              `json:"date_published"`
	VersionType   string                 `json:"version_type"`
	Status        string                 `json:"status"`
	Files         []fileResponse         `json:"files"`
	Dependencies  []dependenciesResponse `json:"dependencies"`
}

type fileResponse struct {
	ID     string `json:"id"`
	Hashes struct {
		Sha1   string `json:"sha1"`
		Sha512 string `json:"sha512"`
	} `json:"hashes"`
	URL       string `json:"url"`
	Filename  string `json:"filename"`
	IsPrimary bool   `json:"primary"`
	FileType  string `json:"file_type"`
}

type dependenciesResponse struct {
	VersionId      string `json:"version_id"`
	ProjectId      string `json:"project_id"`
	DependencyType string `json:"dependency_type"`
}
