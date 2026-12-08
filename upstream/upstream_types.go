package upstream

import (
	"context"
	"crypto/sha1"
	"time"

	"github.com/mclucy/lucy/catalog"
)

// Registry is one configured package registry. It answers searches, project
// metadata, published builds, and the candidates of an explicit project.
type Registry interface {
	Provider() catalog.Provider
	Search(ctx context.Context, query Query) (SearchResponse, error)
	Info(ctx context.Context, ref catalog.Ref) (catalog.Metadata, error)
	Builds(ctx context.Context, project string) ([]Build, error)
	Candidates(
		ctx context.Context,
		project, minecraft string,
		loader catalog.Ecosystem,
	) ([]Candidate, error)
}

type ArtifactFingerprint interface {
	SHA1() ([sha1.Size]byte, error)
	MurmurHash() (uint32, error)
}

// Audience selects which projects a search may return.
type Audience uint8

const (
	// AudienceServer keeps projects that cannot run on a dedicated server out
	// of the result.
	AudienceServer Audience = iota
	// AudienceAny returns projects for either side.
	AudienceAny
)

type Query struct {
	Keyword         string
	Audience        Audience
	FilterEcosystem catalog.Ecosystem
}

type SearchResponse struct {
	// Provider labels which upstream provider produced this result set.
	Provider catalog.Provider `json:"provider"`
	Items    []SearchResult   `json:"items"`
}

// Info is a project description from one upstream. Ref identifies the
// upstream project that answered. Metadata is the content it returned.
type Info struct {
	Ref      catalog.Ref
	Metadata catalog.Metadata
}

// SearchResult represents a single search result with optional metadata.
// Providers populate what their API returns; display layer handles zero values.
type SearchResult struct {
	ProjectName string           `json:"project"`
	Provider    catalog.Provider `json:"provider"`

	// Optional metadata — zero value means unavailable.
	Title       string    `json:"title,omitempty"`
	Description string    `json:"description,omitempty"`
	Downloads   int64     `json:"downloads,omitempty"`
	LastUpdated time.Time `json:"last_updated,omitzero"`
}
