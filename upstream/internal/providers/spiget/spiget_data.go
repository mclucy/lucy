package spiget

// searchResponse mirrors Spiget's resource search payload.
type searchResponse []resourceResponse

// resourceResponse mirrors the subset of Spiget's Resource payload Lucy needs.
type resourceResponse struct {
	ID             int64                  `json:"id"`
	Name           string                 `json:"name"`
	Tag            string                 `json:"tag"`
	Links          map[string]string      `json:"links"`
	External       bool                   `json:"external"`
	File           resourceFileResponse   `json:"file"`
	Version        resourceVersionPointer `json:"version"`
	Description    string                 `json:"description"`
	Documentation  string                 `json:"documentation"`
	SourceCodeLink string                 `json:"sourceCodeLink"`
	DonationLink   string                 `json:"donationLink"`
	Premium        bool                   `json:"premium"`
	Downloads      int64                  `json:"downloads"`
}

type resourceFileResponse struct {
	Type        string `json:"type"`
	URL         string `json:"url"`
	ExternalURL string `json:"externalUrl"`
}

type resourceVersionPointer struct {
	ID int64 `json:"id"`
}

type versionResponse struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	ReleaseDate int64  `json:"releaseDate"`
}
