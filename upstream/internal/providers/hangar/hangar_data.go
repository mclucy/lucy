package hangar

type hangarPagination struct {
	Count int `json:"count"`
}

type projectSearchResponse struct {
	Result []hangarProject `json:"result"`
}

type hangarProject struct {
	ID                 int64                    `json:"id"`
	Name               string                   `json:"name"`
	Namespace          hangarProjectNamespace   `json:"namespace"`
	Description        string                   `json:"description"`
	LastUpdated        string                   `json:"lastUpdated"`
	Settings           hangarProjectSettings    `json:"settings"`
	SupportedPlatforms hangarPlatformVersionMap `json:"supportedPlatforms"`
	MainPageContent    string                   `json:"mainPageContent"`
	MemberNames        []string                 `json:"memberNames"`
}

type hangarProjectNamespace struct {
	Owner string `json:"owner"`
	Slug  string `json:"slug"`
}

type hangarProjectSettings struct {
	Links   []hangarLinkSection  `json:"links"`
	License hangarProjectLicense `json:"license"`
}

type hangarProjectLicense struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

type hangarLinkSection struct {
	Links []hangarLink `json:"links"`
}

type hangarLink struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

type hangarPlatformVersionMap map[string][]string

type versionListResponse struct {
	Pagination hangarPagination `json:"pagination"`
	Result     []hangarVersion  `json:"result"`
}

type hangarVersion struct {
	CreatedAt            string                              `json:"createdAt"`
	ID                   int64                               `json:"id"`
	ProjectID            int64                               `json:"projectId"`
	Name                 string                              `json:"name"`
	Channel              hangarVersionChannel                `json:"channel"`
	Downloads            map[string]hangarDownload           `json:"downloads"`
	PluginDependencies   map[string][]hangarPluginDependency `json:"pluginDependencies"`
	PlatformDependencies hangarPlatformVersionMap            `json:"platformDependencies"`
}

type hangarVersionChannel struct {
	Name string `json:"name"`
}

type hangarDownload struct {
	FileInfo    hangarFileInfo `json:"fileInfo"`
	ExternalURL *string        `json:"externalUrl"`
	DownloadURL string         `json:"downloadUrl"`
}

type hangarFileInfo struct {
	Name       string `json:"name"`
	SHA256Hash string `json:"sha256Hash"`
}

type hangarPluginDependency struct {
	Name        string  `json:"name"`
	ProjectID   *int64  `json:"projectId"`
	Required    bool    `json:"required"`
	ExternalURL *string `json:"externalUrl"`
}
