package upstream

import (
	"fmt"
	"time"

	"github.com/mclucy/lucy/catalog"
)

// Candidate is one published artifact that can satisfy an upstream selection.
type Candidate struct {
	catalog.Artifact
	Channel      ReleaseChannel
	PublishedAt  time.Time
	FileRole     FileRole
	Dependencies []ProjectDependency
	Knowledge    Knowledge
}

// CandidateProjectID returns the identity established by a project listing.
// An empty listing supplies no identity.
func CandidateProjectID(provider catalog.Provider, list []Candidate) (string, error) {
	var id string
	for i := range list {
		c := &list[i]
		if c.Provider != provider || c.ProjectID == "" {
			return "", fmt.Errorf("%s returned an invalid project %s:%q", provider, c.Provider, c.ProjectID)
		}
		if id != "" && c.ProjectID != id {
			return "", fmt.Errorf("%s returned multiple projects for one lookup: %q and %q", provider, id, c.ProjectID)
		}
		id = c.ProjectID
	}
	return id, nil
}

type FileRole uint8

const (
	FileAdditional FileRole = iota
	FilePrimary
)

// Knowledge records which claims the provider could not verify.
type Knowledge uint8

const (
	KnowledgeKnown                Knowledge = 0
	KnowledgeDependenciesUnknown  Knowledge = 1 << 0
	KnowledgeCompatibilityUnknown Knowledge = 1 << 1
)

func (k Knowledge) MarshalText() ([]byte, error) {
	switch k {
	case KnowledgeKnown:
		return []byte("known"), nil
	case KnowledgeDependenciesUnknown:
		return []byte("dependencies-unknown"), nil
	case KnowledgeCompatibilityUnknown:
		return []byte("compatibility-unknown"), nil
	case KnowledgeDependenciesUnknown | KnowledgeCompatibilityUnknown:
		return []byte("unknown"), nil
	}
	return nil, fmt.Errorf("invalid metadata knowledge %d", k)
}

func (k *Knowledge) UnmarshalText(text []byte) error {
	switch string(text) {
	case "known":
		*k = KnowledgeKnown
	case "dependencies-unknown":
		*k = KnowledgeDependenciesUnknown
	case "compatibility-unknown":
		*k = KnowledgeCompatibilityUnknown
	case "unknown":
		*k = KnowledgeDependenciesUnknown | KnowledgeCompatibilityUnknown
	default:
		return fmt.Errorf("invalid metadata knowledge %q", text)
	}
	return nil
}

// ProjectDependency identifies one upstream project a candidate declares.
type ProjectDependency struct {
	Provider  catalog.Provider       `json:"provider" yaml:"provider"`
	ProjectID string                 `json:"project_id" yaml:"project_id"`
	ReleaseID string                 `json:"release_id,omitempty" yaml:"release_id,omitempty"`
	Role      catalog.DependencyRole `json:"role" yaml:"role"`
}
