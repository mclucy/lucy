package upstream

import (
	"context"
	"crypto/sha1"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/mclucy/lucy/catalog"
)

// Registry is one configured package registry: searches, project metadata,
// published builds, and the candidates of an explicit project.
type Registry interface {
	Provider() catalog.Provider
	Search(ctx context.Context, query Query) (SearchResponse, error)
	Info(ctx context.Context, ref catalog.Ref) (Info, error)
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
	// AudienceServer keeps projects that cannot run on a dedicated server out.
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

// ErrProjectNotFound marks a clean miss. Transport and decoding errors stay distinct.
var ErrProjectNotFound = errors.New("project not found")

// AmbiguousProjectError lists the installable references matching a lookup.
type AmbiguousProjectError struct {
	Name       catalog.Name
	References []string
}

func (e *AmbiguousProjectError) Error() string {
	return fmt.Sprintf("ambiguous project %q: use one of %s", e.Name, strings.Join(e.References, ", "))
}

// Info describes the project a provider resolved, not the spelling that requested it.
type Info struct {
	catalog.Project
	Metadata catalog.Metadata
}

// SearchResult represents a single search result with optional metadata.
// Providers populate what their API returns; the display layer handles zero
// values.
type SearchResult struct {
	ProjectName string           `json:"project"`
	Provider    catalog.Provider `json:"provider"`
	ProjectID   string           `json:"project_id"`
	Reference   string           `json:"reference"`

	// Optional metadata — zero value means unavailable.
	Title       string    `json:"title,omitempty"`
	Description string    `json:"description,omitempty"`
	Downloads   int64     `json:"downloads,omitempty"`
	LastUpdated time.Time `json:"last_updated,omitzero"`
}

func NewSearchResult(project catalog.Project) SearchResult {
	return SearchResult{
		ProjectName: project.Ref.Name.String(),
		Provider:    project.Ref.Provider,
		ProjectID:   project.ProjectID,
		Reference:   project.Ref.String(),
	}
}
