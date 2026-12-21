package catalog

import (
	"strings"

	"github.com/mclucy/lucy/version"
)

// Artifact records one upstream file. Descriptor module identities do not
// replace its provider coordinates.
type Artifact struct {
	Provider  Provider           `yaml:"provider" json:"provider"`
	ProjectID string             `yaml:"project_id,omitempty" json:"project_id,omitempty"`
	ReleaseID string             `yaml:"release_id,omitempty" json:"release_id,omitempty"`
	FileID    string             `yaml:"file_id,omitempty" json:"file_id,omitempty"`
	Version   version.Version    `yaml:"version" json:"version"`
	Embedded  string             `yaml:"embedded,omitempty" json:"embedded,omitempty"`
	Filename  string             `yaml:"filename" json:"filename"`
	URL       string             `yaml:"url,omitempty" json:"url,omitempty"`
	Hashes    map[string]string  `yaml:"hashes" json:"hashes"`
	Modules   []DescriptorModule `yaml:"modules,omitempty" json:"modules,omitempty"`
}

// SamePublishedFile compares provider coordinates, not version labels or
// filenames. Some providers publish digests instead of per-file IDs.
func (a *Artifact) SamePublishedFile(other *Artifact) bool {
	if a.Provider != other.Provider || a.ProjectID == "" || a.ProjectID != other.ProjectID ||
		a.ReleaseID == "" || a.ReleaseID != other.ReleaseID {
		return false
	}
	matched := a.FileID != "" && other.FileID != ""
	if matched && a.FileID != other.FileID {
		return false
	}
	for _, algorithm := range [...]string{"sha256", "sha512"} {
		left, right := a.Hashes[algorithm], other.Hashes[algorithm]
		if left != "" && right != "" {
			if !strings.EqualFold(left, right) {
				return false
			}
			matched = true
		}
	}
	return matched
}

type DescriptorModule struct {
	ID             string          `yaml:"id" json:"id"`
	Version        version.Version `yaml:"version" json:"version"`
	Ecosystem      Ecosystem       `yaml:"ecosystem" json:"ecosystem"`
	VersionDialect version.Dialect `yaml:"version_dialect,omitempty" json:"version_dialect,omitempty"`
	NestedPath     string          `yaml:"nested_path,omitempty" json:"nested_path,omitempty"`
	DescriptorPath string          `yaml:"descriptor_path,omitempty" json:"descriptor_path,omitempty"`
	// Group is the namespace the descriptor assigns to the module identity.
	// Quilt descriptors require it and use it to qualify the mod id.
	Group    string   `yaml:"group,omitempty" json:"group,omitempty"`
	Provides []string `yaml:"provides,omitempty" json:"provides,omitempty"`
	// ProvidedVersions records the version each provided identity exposes when
	// it differs from this module's version. Providers that omit an entry
	// expose Version, matching the descriptor default.
	ProvidedVersions map[string]version.Version `yaml:"provided_versions,omitempty" json:"provided_versions,omitempty"`
	// ClientOnlyVersions records the versions excluded by the loader, keyed
	// by the identities it checks when filtering server dependencies.
	ClientOnlyVersions map[string][]version.Version `yaml:"client_only_versions,omitempty" json:"client_only_versions,omitempty"`
	// Fabric applies its environment compatibility rule to schema 0 and 1.
	FabricSchemaVersion int                    `yaml:"fabric_schema_version,omitempty" json:"fabric_schema_version,omitzero"`
	ClientSideOnly      bool                   `yaml:"client_side_only,omitempty" json:"client_side_only,omitzero"`
	APIVersion          string                 `yaml:"api_version,omitempty" json:"api_version,omitempty"`
	Dependencies        []DescriptorDependency `yaml:"dependencies,omitempty" json:"dependencies,omitempty"`
}

// ProvidedVersion returns the version this module exposes for the provided
// identity id. A provided identity without an explicit version exposes the
// module's own version.
func (m DescriptorModule) ProvidedVersion(id string) version.Version {
	if provided, ok := m.ProvidedVersions[id]; ok && provided != "" {
		return provided
	}
	return m.Version
}

type DescriptorDependency struct {
	ID            string         `yaml:"id" json:"id"`
	Constraint    string         `yaml:"constraint,omitempty" json:"constraint,omitempty"`
	Role          DependencyRole `yaml:"role" json:"role"`
	Ordering      string         `yaml:"ordering,omitempty" json:"ordering,omitempty"`
	Phase         string         `yaml:"phase,omitempty" json:"phase,omitempty"`
	Load          string         `yaml:"load,omitempty" json:"load,omitempty"`
	JoinClasspath bool           `yaml:"join_classpath,omitempty" json:"join_classpath,omitzero"`
	Provider      Provider       `yaml:"provider,omitempty" json:"provider,omitempty"`
	ProjectID     string         `yaml:"project_id,omitempty" json:"project_id,omitempty"`
	ModuleID      string         `yaml:"module_id,omitempty" json:"module_id,omitempty"`
	// AnyOf lists alternative identities that satisfy this dependency in
	// place of ID. ID and Constraint describe the first alternative, and the
	// alternatives are satisfied by any one match. Quilt dependency arrays
	// produce them when their entries name different modules.
	AnyOf []DescriptorDependency `yaml:"any_of,omitempty" json:"any_of,omitempty"`
	// AllOf lists further conditions that must all match for this dependency
	// to apply. Quilt breaks arrays are conjunctive: a break takes effect only
	// when every listed dependency matches.
	AllOf []DescriptorDependency `yaml:"all_of,omitempty" json:"all_of,omitempty"`
	// Unless lists conditions that exempt this dependency. Any matching
	// condition suppresses the dependency entirely. Empty means the
	// dependency always applies.
	Unless []DescriptorDependency `yaml:"unless,omitempty" json:"unless,omitempty"`
}
