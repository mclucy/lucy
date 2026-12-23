package curseforge

import (
	"strconv"
	"time"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/upstream"
	"github.com/mclucy/lucy/upstream/internal/providers/providerapi"
)

// --- API response wrappers ---

// searchResponse wraps the CurseForge /v1/mods/search response.
type searchResponse struct {
	Data       []modResponse `json:"data"`
	Pagination pagination    `json:"pagination"`
}

func (s *searchResponse) ToSearchResults(source catalog.Provider) upstream.SearchResponse {
	return providerapi.SearchResults(source, s.Data)
}

// SearchHit exposes one CurseForge project as a domain search hit.
func (m modResponse) SearchHit(source catalog.Provider) (upstream.SearchResult, bool) {
	if m.ID <= 0 {
		return upstream.SearchResult{}, false
	}
	item := upstream.NewSearchResult(m.project(source))
	item.Title = m.Name
	item.Description = m.Summary
	item.Downloads = m.DownloadCount
	item.LastUpdated = parseCurseforgeDate(m.DateModified)
	return item, true
}

func (m *modResponse) project(source catalog.Provider) catalog.Project {
	id := strconv.Itoa(int(m.ID))
	name := m.Slug
	// Numeric lookups address a mod ID, even if another project uses it as a slug.
	if _, numeric := numericModID(name); numeric || name == "" {
		name = id
	}
	return catalog.NewProject(source, id, name)
}

// parseCurseforgeDate parses CurseForge's RFC3339 timestamp.
// Returns zero time on failure or empty input.
func parseCurseforgeDate(s string) time.Time {
	if s == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}
	}
	return t
}

// modDataResponse wraps /v1/mods/{modId} response.
type modDataResponse struct {
	Data modResponse `json:"data"`
}

// modsDataResponse wraps the POST /v1/mods response. Unknown IDs are omitted.
type modsDataResponse struct {
	Data []modResponse `json:"data"`
}

type stringDataResponse struct {
	Data string `json:"data"`
}

// modResponse is the CurseForge Mod schema.
type modResponse struct {
	ID                 int32       `json:"id"`
	Name               string      `json:"name"`
	Slug               string      `json:"slug"`
	Links              modLinks    `json:"links"`
	Summary            string      `json:"summary"`
	DownloadCount      int64       `json:"downloadCount"`
	ClassId            *int32      `json:"classId"`
	Authors            []modAuthor `json:"authors"`
	LatestFilesIndexes []fileIndex `json:"latestFilesIndexes"`
	DateModified       string      `json:"dateModified"`
	IsAvailable        bool        `json:"isAvailable"`
}

type rawProjectInformation struct {
	mod         *modResponse
	description string
}

func (m *modResponse) ToProjectInformation() catalog.Metadata {
	return rawProjectInformation{mod: m}.ToProjectInformation()
}

func (r rawProjectInformation) ToProjectInformation() catalog.Metadata {
	m := r.mod
	info := catalog.Metadata{
		Title:       m.Name,
		Brief:       m.Summary,
		Description: r.description,
		URLs:        make([]catalog.URL, 0),
		Authors:     make([]catalog.Person, 0, len(m.Authors)),
	}

	if m.Links.WebsiteUrl != "" {
		info.URLs = append(
			info.URLs, catalog.URL{
				Name: "Website",
				Type: catalog.URLHome,
				URL:  m.Links.WebsiteUrl,
			},
		)
	}
	if m.Links.WikiUrl != "" {
		info.URLs = append(
			info.URLs, catalog.URL{
				Name: "Wiki",
				Type: catalog.URLWiki,
				URL:  m.Links.WikiUrl,
			},
		)
	}
	if m.Links.IssuesUrl != "" {
		info.URLs = append(
			info.URLs, catalog.URL{
				Name: "Issues",
				Type: catalog.URLIssues,
				URL:  m.Links.IssuesUrl,
			},
		)
	}
	if m.Links.SourceUrl != "" {
		info.URLs = append(
			info.URLs, catalog.URL{
				Name: "Source",
				Type: catalog.URLSource,
				URL:  m.Links.SourceUrl,
			},
		)
	}

	for _, author := range m.Authors {
		info.Authors = append(
			info.Authors, catalog.Person{
				Name: author.Name,
				URL:  author.URL,
			},
		)
	}

	return info
}

type modLinks struct {
	WebsiteUrl string `json:"websiteUrl"`
	WikiUrl    string `json:"wikiUrl"`
	IssuesUrl  string `json:"issuesUrl"`
	SourceUrl  string `json:"sourceUrl"`
}

type modAuthor struct {
	ID   int32  `json:"id"`
	Name string `json:"name"`
	URL  string `json:"url"`
}

// --- File-level structs ---

// filesResponse wraps /v1/mods/{modId}/files response.
type filesResponse struct {
	Data       []fileResponse `json:"data"`
	Pagination pagination     `json:"pagination"`
}

// filesDataResponse wraps the POST /v1/mods/files response. Unknown IDs are
// omitted.
type filesDataResponse struct {
	Data []fileResponse `json:"data"`
}

// fileResponse is the CurseForge File schema.
type fileResponse struct {
	ID          int32      `json:"id"`
	ModId       int32      `json:"modId"`
	IsAvailable bool       `json:"isAvailable"`
	DisplayName string     `json:"displayName"`
	FileName    string     `json:"fileName"`
	ChannelCode int32      `json:"releaseType"` // 1=Release, 2=Beta, 3=Alpha
	Hashes      []fileHash `json:"hashes"`
	FileDate    string     `json:"fileDate"`
	// Docs: https://docs.curseforge.com/rest-api/#get-mod-files
	DownloadUrl      *string          `json:"downloadUrl"` // CAN BE NULL
	GameVersions     []string         `json:"gameVersions"`
	Dependencies     []fileDependency `json:"dependencies"`
	IsServerPack     *bool            `json:"isServerPack"`
	ServerPackFileId *int32           `json:"serverPackFileId"`
	// FileFingerprint is the CurseForge MurmurHash used to correlate a file
	// with the fingerprint that was looked up. A pointer keeps a present zero
	// fingerprint distinct from an absent field.
	FileFingerprint *int64 `json:"fileFingerprint"`
}

type fileHash struct {
	Digest string `json:"value"`
	Algo   int32  `json:"algo"` // 1=Sha1, 2=Md5
}

type fileDependency struct {
	ModId        int32 `json:"modId"`
	RelationType int32 `json:"relationType"` // 3=Required, 2=Optional, etc.
}

type fileIndex struct {
	GameVersion       string `json:"gameVersion"`
	FileId            int32  `json:"fileId"`
	Filename          string `json:"filename"`
	ChannelCode       int32  `json:"releaseType"`
	GameVersionTypeId *int32 `json:"gameVersionTypeId"`
	ModLoader         *int32 `json:"modLoader"` // 0=Any, 1=Forge, 4=Fabric, 6=NeoForge
}

type pagination struct {
	Index       int32 `json:"index"`
	PageSize    int32 `json:"pageSize"`
	ResultCount int32 `json:"resultCount"`
	TotalCount  int32 `json:"totalCount"`
}
