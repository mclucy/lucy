package catalog

import "github.com/mclucy/lucy/version"

// Name preserves the spelling of a package reference, including case and separators.
type Name string

func (n Name) String() string {
	return string(n)
}

// Ref is a lookup request. Different references may resolve to one project.
type Ref struct {
	Name     Name     `json:"name" yaml:"name"`
	Provider Provider `json:"provider,omitempty" yaml:"provider,omitempty"`
}

func (p Ref) String() string {
	return p.StringBase()
}

func (p Ref) StringBase() string {
	if p.Provider == ProviderUnspecified {
		return p.Name.String()
	}
	return p.Provider.String() + ":" + p.Name.String()
}

// Project pairs an installable reference with the provider's stable project ID.
// Only the provider and ProjectID identify the project across lookups.
type Project struct {
	Ref       Ref
	ProjectID string
}

func NewProject(provider Provider, id, name string) Project {
	return Project{
		Ref:       Ref{Provider: provider, Name: Name(name)},
		ProjectID: id,
	}
}

// VersionedRef identifies a package selection for one ecosystem.
// Version may be a selector during resolution or an exact version after
// resolution.
type VersionedRef struct {
	Ref       `yaml:",inline"`
	Ecosystem Ecosystem       `json:"ecosystem" yaml:"ecosystem"`
	Version   version.Version `json:"version" yaml:"version"`
}

func (p VersionedRef) String() string {
	suffix := ""
	if p.Version != version.Any {
		suffix = "@" + p.Version.String()
	}
	return p.Ref.String() + suffix
}

// StringBase returns the written reference without its version.
func (p VersionedRef) StringBase() string {
	return p.Ref.StringBase()
}

// StringQualified is the human-facing label that also carries the ecosystem.
func (p VersionedRef) StringQualified() string {
	return p.Ecosystem.String() + "/" + p.StringBase() + "@" + p.Version.String()
}
