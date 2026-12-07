package document

import (
	"bytes"
	"cmp"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/server"
	"github.com/mclucy/lucy/version"
	"go.yaml.in/yaml/v4"
)

const (
	ManifestFilename      = "lucy.yaml"
	ManifestSchemaVersion = 1
)

type Manifest struct {
	SchemaVersion int            `yaml:"manifest_version" json:"manifest_version"`
	Name          string         `yaml:"name,omitempty" json:"name,omitempty"`
	Server        ManifestServer `yaml:"server" json:"server"`
	// MCDR wraps the server runtime instead of replacing it, so the layer
	// stays an optional field rather than a runtime union variant.
	MCDR  *ManifestMCDR `yaml:"mcdr,omitempty" json:"mcdr,omitempty"`
	Files []TrackedFile `yaml:"files,omitempty" json:"files,omitempty"`
}

type ManifestCore struct {
	Product        server.Product  `yaml:"product" json:"product"`
	ProductVersion version.Version `yaml:"product_version,omitempty" json:"product_version"`
	Repository     string          `yaml:"repository,omitempty" json:"repository,omitempty"`
	FilePattern    string          `yaml:"file_pattern,omitempty" json:"file_pattern,omitempty"`
}

type ManifestServer struct {
	Minecraft version.Version                              `yaml:"minecraft" json:"minecraft"`
	Directory string                                       `yaml:"directory,omitempty" json:"directory"`
	Core      ManifestCore                                 `yaml:"core" json:"core"`
	Java      JavaSelection                                `yaml:"java,omitempty" json:"java,omitzero"`
	Packages  map[catalog.Ecosystem]map[string]Requirement `yaml:"packages" json:"packages"`
}

type ManifestMCDR struct {
	Directory string                 `yaml:"directory,omitempty" json:"directory"`
	Version   version.Version        `yaml:"version,omitempty" json:"version"`
	Packages  map[string]Requirement `yaml:"packages" json:"packages"`
}

type Requirement struct {
	Selector    version.Version  `json:"selector"`
	FilePattern string           `json:"file_pattern,omitempty"`
	State       RequirementState `json:"state,omitempty"`
}

type RequirementState string

const (
	RequirementEnabled  RequirementState = ""
	RequirementDisabled RequirementState = "disabled"
)

type requirementYAML struct {
	Selector    version.Version `yaml:"selector"`
	FilePattern string          `yaml:"file_pattern,omitempty"`
	Enabled     bool            `yaml:"enabled"`
}

func (r *Requirement) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		if n.Tag != "!!str" {
			return fmt.Errorf("package selector must be a quoted string")
		}
		*r = Requirement{Selector: version.Version(n.Value)}
		return nil
	}
	if err := checkYAMLFields(n, "selector", "file_pattern", "enabled"); err != nil {
		return fmt.Errorf("package requirement: %w", err)
	}
	wire := requirementYAML{Enabled: true}
	if err := n.Decode(&wire); err != nil {
		return err
	}
	*r = Requirement{Selector: wire.Selector, FilePattern: wire.FilePattern}
	if !wire.Enabled {
		r.State = RequirementDisabled
	}
	return nil
}

func (r Requirement) MarshalYAML() (any, error) {
	if r.FilePattern == "" && r.State == RequirementEnabled {
		return r.Selector.String(), nil
	}
	return requirementYAML{Selector: r.Selector, FilePattern: r.FilePattern, Enabled: r.State == RequirementEnabled}, nil
}

// ParseReference splits a versionless provider:project reference.
func ParseReference(ref string) (provider catalog.Provider, project string, err error) {
	providerKey, project, ok := strings.Cut(ref, ":")
	if !ok || project == "" || strings.Contains(ref, "@") {
		return catalog.ProviderUnknown, "", fmt.Errorf("require provider:project reference, got %q", ref)
	}
	provider, ok = catalog.ParseProvider(providerKey)
	if !ok || !isPackageProvider(provider) {
		return catalog.ProviderUnknown, "", fmt.Errorf("unsupported package provider %q", providerKey)
	}
	return provider, project, nil
}

func isPackageProvider(provider catalog.Provider) bool {
	switch provider {
	case catalog.ProviderModrinth, catalog.ProviderCurseForge,
		catalog.ProviderHangar, catalog.ProviderSpiget, catalog.ProviderMCDR:
		return true
	case catalog.ProviderUnspecified, catalog.ProviderUnknown,
		catalog.ProviderGitHub, catalog.ProviderMojang, catalog.ProviderFabric,
		catalog.ProviderQuilt, catalog.ProviderForge, catalog.ProviderNeoForge,
		catalog.ProviderPaperMC, catalog.ProviderPurpur, catalog.ProviderMaven,
		catalog.ProviderPyPI:
	}
	return false
}

// NormalizeName trims and validates the user-facing name of a workspace.
// Names are visible selectors: printable text with normal interior spaces,
// without terminal control or format characters. The registry keys entries by
// canonical path, not by name.
func NormalizeName(value string) (string, error) {
	name := strings.TrimSpace(value)
	if name == "" {
		return "", fmt.Errorf("server name must not be empty")
	}
	if !utf8.ValidString(name) {
		return "", fmt.Errorf("server name must be valid UTF-8")
	}
	for _, character := range name {
		if !unicode.IsPrint(character) {
			return "", fmt.Errorf("server name must contain only printable characters")
		}
	}
	return name, nil
}

// SafeRelativePath reports whether path is a workspace-relative path that
// stays inside the workspace.
func SafeRelativePath(path string) error {
	if path == "" || filepath.IsAbs(path) {
		return fmt.Errorf("path must be workspace-relative: %q", path)
	}
	clean := filepath.Clean(path)
	if clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return fmt.Errorf("path escapes workspace: %q", path)
	}
	return nil
}

func (m *Manifest) Normalize() error {
	if m.SchemaVersion != ManifestSchemaVersion {
		return fmt.Errorf("unsupported manifest version %d", m.SchemaVersion)
	}
	if m.Name != "" {
		name, err := NormalizeName(m.Name)
		if err != nil {
			return err
		}
		m.Name = name
	}
	m.Server.Minecraft = version.Version(strings.TrimSpace(m.Server.Minecraft.String()))
	if declared := m.Server.Minecraft; declared == "" || declared.CanInfer() || declared.IsInvalid() {
		return fmt.Errorf("server.minecraft must specify a concrete Minecraft version")
	}
	m.Server.Core.Product = server.Product(strings.ToLower(strings.TrimSpace(m.Server.Core.Product.String())))
	if m.Server.Core.Product == server.ProductUnknown {
		return fmt.Errorf("server core product is required")
	}
	if product, known := server.ParseProduct(m.Server.Core.Product.String()); known {
		m.Server.Core.Product = product
	} else if m.Server.Core.Repository == "" {
		return fmt.Errorf("unsupported server product %q; GitHub forks require core.repository", m.Server.Core.Product)
	}
	if m.Server.Core.ProductVersion == "" {
		m.Server.Core.ProductVersion = version.Any
	}
	if m.Server.Directory == "" {
		m.Server.Directory = "."
	}
	if err := SafeRelativePath(m.Server.Directory); err != nil {
		return err
	}
	m.Server.Directory = filepath.ToSlash(filepath.Clean(m.Server.Directory))
	if err := m.Server.Java.normalize(); err != nil {
		return err
	}
	if m.Server.Packages == nil {
		m.Server.Packages = map[catalog.Ecosystem]map[string]Requirement{}
	}
	for ecosystem, packages := range m.Server.Packages {
		if !ecosystem.IsSearchable() {
			return fmt.Errorf("unsupported package ecosystem %q", ecosystem)
		}
		if err := normalizeRequirements(packages); err != nil {
			return err
		}
		if len(packages) == 0 {
			delete(m.Server.Packages, ecosystem)
		}
	}
	if m.MCDR != nil {
		if m.MCDR.Directory == "" {
			m.MCDR.Directory = "."
		}
		if err := SafeRelativePath(m.MCDR.Directory); err != nil {
			return err
		}
		m.MCDR.Directory = filepath.ToSlash(filepath.Clean(m.MCDR.Directory))
		if m.MCDR.Version == "" {
			m.MCDR.Version = version.Any
		}
		if m.MCDR.Packages == nil {
			m.MCDR.Packages = map[string]Requirement{}
		}
		if err := normalizeRequirements(m.MCDR.Packages); err != nil {
			return err
		}
	}
	if err := NormalizeTrackedFiles(m.Files); err != nil {
		return err
	}
	return nil
}

func normalizeRequirements(requirements map[string]Requirement) error {
	for ref, requirement := range requirements {
		if _, _, err := ParseReference(ref); err != nil {
			return err
		}
		if requirement.State != RequirementEnabled && requirement.State != RequirementDisabled {
			return fmt.Errorf("requirement %s has invalid state %q", ref, requirement.State)
		}
		requirement.Selector = cmp.Or(requirement.Selector, version.Any)
		requirements[ref] = requirement
	}
	return nil
}

// DecodeManifest validates manifest bytes from a reader.
func DecodeManifest(reader io.Reader) (*Manifest, error) {
	m := &Manifest{}
	loader, err := yaml.NewLoader(reader, yaml.WithKnownFields())
	if err != nil {
		return nil, fmt.Errorf("decode manifest: %w", err)
	}
	if err := loader.Load(m); err != nil {
		return nil, fmt.Errorf("decode manifest: %w", err)
	}
	var extra any
	if err := loader.Load(&extra); err != io.EOF {
		if err == nil {
			return nil, fmt.Errorf("manifest must contain one YAML document")
		}
		return nil, fmt.Errorf("decode manifest tail: %w", err)
	}
	if err := m.Normalize(); err != nil {
		return nil, err
	}
	return m, nil
}

func (m *Manifest) Fingerprint() (string, error) {
	if err := m.Normalize(); err != nil {
		return "", err
	}
	// Name is user-facing metadata: renaming a workspace must not force a
	// dependency resolution. Copy shallowly so normalization still applies.
	canonical := *m
	canonical.Name = ""
	return fingerprint(&canonical)
}

// CanonicalBytes validates and encodes a fresh manifest.
func (m *Manifest) CanonicalBytes() ([]byte, error) {
	if err := m.Normalize(); err != nil {
		return nil, err
	}
	return yaml.Dump(m)
}

// Clone returns a deep copy a planner may rewrite without changing m. The copy
// is normalized; m keeps the fields it was read with.
func (m *Manifest) Clone() (*Manifest, error) {
	data, err := yaml.Dump(m)
	if err != nil {
		return nil, fmt.Errorf("encode manifest copy: %w", err)
	}
	return DecodeManifest(bytes.NewReader(data))
}

// SetRootSelector sets the version selector of one direct requirement. The
// MCDR environment names the MCDR block; every other environment uses the
// server package map.
func (m *Manifest) SetRootSelector(
	environment server.Environment,
	ecosystem catalog.Ecosystem,
	ref string,
	selector version.Version,
) error {
	if environment == server.EnvironmentMCDR {
		if m.MCDR == nil {
			return fmt.Errorf("manifest has no MCDR runtime")
		}
		requirement, ok := m.MCDR.Packages[ref]
		if !ok {
			return fmt.Errorf("manifest root %s is missing", ref)
		}
		requirement.Selector = selector
		m.MCDR.Packages[ref] = requirement
		return nil
	}
	packages, ok := m.Server.Packages[ecosystem]
	if !ok {
		return fmt.Errorf("manifest ecosystem %s is missing", ecosystem)
	}
	requirement, ok := packages[ref]
	if !ok {
		return fmt.Errorf("manifest root %s is missing", ref)
	}
	requirement.Selector = selector
	packages[ref] = requirement
	return nil
}

// MergeBytes writes m into existing. Comments the existing manifest carries
// survive, so a rewrite never replaces what a user wrote.
func (m *Manifest) MergeBytes(existing []byte) ([]byte, error) {
	if len(bytes.TrimSpace(existing)) == 0 {
		return m.CanonicalBytes()
	}
	if _, err := DecodeManifest(bytes.NewReader(existing)); err != nil {
		return nil, err
	}
	if err := m.Normalize(); err != nil {
		return nil, err
	}
	return MergeYAML(existing, m)
}
