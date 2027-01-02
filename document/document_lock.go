package document

import (
	"bytes"
	"fmt"
	"io"
	"slices"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/server"
	"github.com/mclucy/lucy/version"
	"go.yaml.in/yaml/v4"
)

const (
	LockFilename      = "lucy-lock.yaml"
	LockSchemaVersion = 1
)

type Lock struct {
	SchemaVersion       int          `yaml:"lock_version" json:"lock_version"`
	ManifestFingerprint string       `yaml:"manifest_fingerprint" json:"manifest_fingerprint"`
	Server              LockedServer `yaml:"server" json:"server"`
	// MCDR is an additional wrapper layer, not an alternative runtime; see
	// Manifest.MCDR.
	MCDR     *LockedMCDR   `yaml:"mcdr,omitempty" json:"mcdr,omitempty"`
	Packages []Package     `yaml:"packages" json:"packages"`
	Files    []TrackedFile `yaml:"files,omitempty" json:"files,omitempty"`
}

type LockedServer struct {
	Directory        string          `yaml:"directory,omitempty" json:"directory"`
	Minecraft        version.Version `yaml:"minecraft" json:"minecraft"`
	Product          server.Product  `yaml:"product" json:"product"`
	CoreVersion      version.Version `yaml:"core_version" json:"core_version"`
	catalog.Artifact `yaml:",inline" json:",inline"`
	Bootstrap        server.BootstrapMethod `yaml:"bootstrap" json:"bootstrap"`
	// Inputs are the artifacts the method consumes besides the core. The
	// method decides where each input lands in the server tree.
	Inputs []catalog.Artifact `yaml:"inputs,omitempty" json:"inputs"`
	Java   LockedJava         `yaml:"java" json:"java"`
}

// LockedJava records the inputs of the Java requirement. Package requirements
// on Java stay in the package modules, so commands combine the inputs when
// they check a Java runtime.
type LockedJava struct {
	// Advisory is the Java major version that Mojang recommends for the
	// Minecraft version. Lucy treats it as a minimum.
	Advisory  int           `yaml:"advisory" json:"advisory"`
	Selection JavaSelection `yaml:"policy,omitempty" json:"policy,omitzero"`
}

type LockedMCDR struct {
	Directory string          `yaml:"directory" json:"directory"`
	Version   version.Version `yaml:"version" json:"version"`
}

func (l *Lock) Validate() error {
	if l.SchemaVersion != LockSchemaVersion {
		return fmt.Errorf("unsupported lock version %d", l.SchemaVersion)
	}
	if l.ManifestFingerprint == "" {
		return fmt.Errorf("manifest_fingerprint is required")
	}
	if l.Server.Directory == "" {
		return fmt.Errorf("server.directory is required")
	}
	if err := SafeRelativePath(l.Server.Directory); err != nil {
		return err
	}
	if err := validateVersion("server.minecraft", l.Server.Minecraft, false); err != nil {
		return err
	}
	if l.Server.Product == server.ProductUnknown {
		return fmt.Errorf("server.product is required")
	}
	if err := validateVersion("server.core_version", l.Server.CoreVersion, true); err != nil {
		return err
	}
	if l.Server.Artifact.Version == "" {
		return fmt.Errorf("server.artifact.version is required")
	}
	if l.Server.Artifact.Filename == "" {
		return fmt.Errorf("server.artifact.filename is required")
	}
	if err := l.Server.Bootstrap.Validate(); err != nil {
		return fmt.Errorf("server.bootstrap: %w", err)
	}
	if l.Server.Java.Advisory <= 0 {
		return fmt.Errorf("server.java.advisory must be positive")
	}
	if err := l.Server.Java.Selection.normalize(); err != nil {
		return err
	}
	if l.MCDR != nil {
		if l.MCDR.Directory == "" {
			return fmt.Errorf("mcdr.directory is required")
		}
		if err := SafeRelativePath(l.MCDR.Directory); err != nil {
			return err
		}
		if err := validateVersion("mcdr.version", l.MCDR.Version, false); err != nil {
			return err
		}
	}
	owners := make(map[lockedReference]int, len(l.Packages))
	for i := range l.Packages {
		if err := validateLockedPackage(&l.Packages[i], i, owners); err != nil {
			return fmt.Errorf("packages[%d]: %w", i, err)
		}
	}
	if err := NormalizeTrackedFiles(l.Files); err != nil {
		return err
	}
	return nil
}

func validateVersion(field string, v version.Version, allowSelector bool) error {
	if v == "" {
		return fmt.Errorf("%s is required", field)
	}
	if !allowSelector && (v.CanInfer() || v.IsInvalid()) {
		return fmt.Errorf("%s must be a concrete version", field)
	}
	return nil
}

type lockedReference struct {
	environment server.Environment
	ecosystem   catalog.Ecosystem
	ref         catalog.Ref
}

func validateLockedPackage(pkg *Package, index int, owners map[lockedReference]int) error {
	switch pkg.Environment {
	case server.EnvironmentServer, server.EnvironmentMCDR:
	case server.EnvironmentUnknown:
		return fmt.Errorf("package %s has unknown environment %q", pkg.Artifact.ProjectID, pkg.Environment)
	default:
		// Reject documents that name an environment outside the modeled set.
		return fmt.Errorf("package %s has unknown environment %q", pkg.Artifact.ProjectID, pkg.Environment)
	}
	if !pkg.Ecosystem.Valid() || pkg.Ecosystem == catalog.EcosystemUnspecified {
		return fmt.Errorf("package %s has unknown ecosystem %q", pkg.Artifact.ProjectID, pkg.Ecosystem)
	}
	if pkg.ProjectID == "" {
		return fmt.Errorf("package %s has no project ID", pkg.Filename)
	}
	if !pkg.Provider.IsPackageRegistry() {
		return fmt.Errorf("%s is not a package source", pkg.Provider)
	}
	claim := func(name string) error {
		ref := catalog.Ref{Provider: pkg.Provider, Name: catalog.Name(name)}
		key := lockedReference{pkg.Environment, pkg.Ecosystem, ref}
		if other, ok := owners[key]; ok && other != index {
			return fmt.Errorf("%s in %s/%s already belongs to packages[%d]", ref, pkg.Environment, pkg.Ecosystem, other)
		}
		owners[key] = index
		return nil
	}
	if err := claim(pkg.ProjectID); err != nil {
		return err
	}
	if pkg.Artifact.Version == "" || pkg.Artifact.Version.CanInfer() || pkg.Artifact.Version.IsInvalid() {
		return fmt.Errorf("package %s has no concrete version", pkg.Artifact.ProjectID)
	}
	if pkg.Artifact.Filename == "" {
		return fmt.Errorf("package %s has no filename", pkg.Artifact.ProjectID)
	}
	if pkg.Artifact.Hashes["sha256"] == "" {
		return fmt.Errorf("package %s has no sha256 hash", pkg.Artifact.ProjectID)
	}
	if pkg.ModuleCoverage != ModuleCoverageComplete && pkg.ModuleCoverage != ModuleCoverageFiltered {
		return fmt.Errorf(
			"package %s has invalid module coverage %q",
			pkg.Artifact.ProjectID,
			pkg.ModuleCoverage,
		)
	}
	for j := range pkg.Modules {
		module := &pkg.Modules[j]
		if !module.VersionDialect.Valid() {
			return fmt.Errorf(
				"package %s module %s requires a known version dialect, got %q",
				pkg.Artifact.ProjectID,
				module.ID,
				module.VersionDialect,
			)
		}
	}
	for _, requirement := range pkg.Requirements() {
		provider, name, err := ParseReference(requirement.Reference)
		if err != nil {
			return fmt.Errorf("package %s: %w", pkg.ProjectID, err)
		}
		if provider != pkg.Provider {
			return fmt.Errorf("package %s:%s cannot bind %s", pkg.Provider, pkg.ProjectID, requirement.Reference)
		}
		if name != pkg.ProjectID {
			if err := claim(name); err != nil {
				return err
			}
		}
		if requirement.Selector == "" {
			return fmt.Errorf("package %s has an empty requirement selector", pkg.Artifact.ProjectID)
		}
		if requirement.State != RequirementEnabled && requirement.State != RequirementDisabled {
			return fmt.Errorf("package %s has an invalid requirement state %q", pkg.Artifact.ProjectID, requirement.State)
		}
	}
	return nil
}

// DecodeLock validates lock bytes from a reader.
func DecodeLock(reader io.Reader) (*Lock, error) {
	l := &Lock{}
	if err := decodeDocument(reader, "lock", l); err != nil {
		return nil, err
	}
	if err := l.Validate(); err != nil {
		return nil, err
	}
	return l, nil
}

// Fingerprint returns the identity of a lock's content. It validates a copy
// first, so the fingerprint describes what the lock says and not how it was
// spelled.
func (l *Lock) Fingerprint() (string, error) {
	canonical, err := l.canonical()
	if err != nil {
		return "", err
	}
	return fingerprint(canonical)
}

func (l *Lock) canonical() (*Lock, error) {
	clone := *l
	clone.Files = slices.Clone(l.Files)
	if err := clone.Validate(); err != nil {
		return nil, err
	}
	return &clone, nil
}

// Snapshot returns the canonical bytes of the document. It writes nothing. A
// publisher that decides when and where the bytes land takes a snapshot first;
// Service.Write takes one and publishes it.
func (l *Lock) Snapshot() ([]byte, error) {
	if err := l.Validate(); err != nil {
		return nil, err
	}
	return yaml.Dump(l)
}

// MergeBytes writes l into existing and keeps the comments the existing lock
// carries. The lock declares no generated comments of its own.
func (l *Lock) MergeBytes(existing []byte) ([]byte, error) {
	if len(bytes.TrimSpace(existing)) == 0 {
		return l.Snapshot()
	}
	if _, err := DecodeLock(bytes.NewReader(existing)); err != nil {
		return nil, err
	}
	if err := l.Validate(); err != nil {
		return nil, err
	}
	return MergeYAML(existing, l)
}

// LookupReference qualifies a bare project name only when the selected scope
// binds it to one project. An empty ref means the lock has no such name.
func (l *Lock) LookupReference(name string, ecosystem catalog.Ecosystem) (catalog.Ref, error) {
	var match *Package
	for i := range l.Packages {
		pkg := &l.Packages[i]
		for ref := range pkg.ProjectReferences(ecosystem) {
			if ref.Name.String() != name {
				continue
			}
			if match != nil && !match.SameProject(pkg) {
				return catalog.Ref{}, fmt.Errorf("ambiguous package name %q: %s/%s:%s and %s/%s:%s",
					name, match.Ecosystem, match.Provider, match.ProjectID, pkg.Ecosystem, pkg.Provider, pkg.ProjectID)
			}
			match = pkg
			break
		}
	}
	if match == nil {
		return catalog.Ref{}, nil
	}
	return catalog.Ref{Provider: match.Provider, Name: catalog.Name(name)}, nil
}
