// Package receipt owns the workspace installation receipt: the authoritative
// ledger of committed runtime outputs and the resolutions that produced them.
package receipt

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/mclucy/lucy/bootstrap"
	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/internal/workspacewrite"
	"go.yaml.in/yaml/v4"
)

const (
	// Filename is the receipt's path inside a workspace.
	Filename = ".lucy/install.yaml"
	// Version is the schema version this build reads and writes.
	Version = 1
)

// Receipt records the outputs an installation committed. It is an authoritative
// local ledger of committed paths Lucy owns, their origins, and update policies.
// It is not a second lock: paths and digests describe local state, and the
// fingerprints name the resolution that produced it.
type Receipt struct {
	Version              int    `yaml:"version"`
	BootstrapFingerprint string `yaml:"bootstrap_fingerprint,omitempty"`
	// SeedPaths names the seed outputs the recorded bootstrap produced. Seeds
	// stay user-owned, so the receipt records only their presence.
	SeedPaths          []string `yaml:"seed_paths,omitempty"`
	PackageFingerprint string   `yaml:"package_fingerprint,omitempty"`
	Entries            []Entry  `yaml:"entries"`
}

// ManagedPaths lists the workspace-relative paths reserved by a lock.
// Additional outputs created during bootstrap appear only in the receipt.
func ManagedPaths(lock *document.Lock) ([]string, error) {
	outputs, err := bootstrap.Outputs(lock.Server)
	if err != nil {
		return nil, err
	}
	paths := make([]string, 0, len(outputs)+len(lock.Packages)+1)
	for _, name := range outputs {
		paths = append(paths, filepath.ToSlash(filepath.Join(lock.Server.Directory, name)))
	}
	if lock.MCDR != nil {
		paths = append(paths, filepath.ToSlash(filepath.Join(lock.MCDR.Directory, "run-mcdr.sh")))
	}
	for i := range lock.Packages {
		pkg := &lock.Packages[i]
		if !pkg.Enabled() {
			continue
		}
		dest, err := lock.PackageDestination(pkg)
		if err != nil {
			return nil, err
		}
		paths = append(paths, filepath.ToSlash(dest))
	}
	return paths, nil
}

// Entry records one committed managed output.
type Entry struct {
	Path   string
	SHA256 string
	Mode   uint32
	Origin Origin
}

//sumtype:decl
type Origin interface {
	isOrigin()
	Kind() string
}

type (
	Bootstrap struct{}
	MCDR      struct{}
	Package   struct{ ID string }
)

func (Bootstrap) isOrigin() {}
func (MCDR) isOrigin()      {}
func (Package) isOrigin()   {}

func (Bootstrap) Kind() string { return "bootstrap" }
func (MCDR) Kind() string      { return "mcdr" }
func (Package) Kind() string   { return "package" }

type entryYAML struct {
	Path    string `yaml:"path"`
	SHA256  string `yaml:"sha256"`
	Mode    uint32 `yaml:"mode"`
	Origin  string `yaml:"origin"`
	Package string `yaml:"package,omitempty"`
}

func (e Entry) MarshalYAML() (any, error) {
	if e.Origin == nil {
		return nil, fmt.Errorf("receipt entry %s lacks an origin", e.Path)
	}
	wire := entryYAML{Path: e.Path, SHA256: e.SHA256, Mode: e.Mode, Origin: e.Origin.Kind()}
	if origin, ok := e.Origin.(Package); ok {
		wire.Package = origin.ID
	}
	return wire, nil
}

func (e *Entry) UnmarshalYAML(n *yaml.Node) error {
	for i := 0; n.Kind == yaml.MappingNode && i < len(n.Content); i += 2 {
		switch key := n.Content[i].Value; key {
		case "path", "sha256", "mode", "origin", "package":
		default:
			return fmt.Errorf("unknown receipt entry field %q", key)
		}
	}
	var wire entryYAML
	if err := n.Decode(&wire); err != nil {
		return err
	}
	*e = Entry{Path: wire.Path, SHA256: wire.SHA256, Mode: wire.Mode}
	switch wire.Origin {
	case "bootstrap":
		e.Origin = Bootstrap{}
	case "mcdr":
		e.Origin = MCDR{}
	case "package":
		e.Origin = Package{ID: wire.Package}
		return nil
	default:
		return fmt.Errorf("receipt entry %s has unsupported origin %q", e.Path, wire.Origin)
	}
	if wire.Package != "" {
		return fmt.Errorf("receipt entry %s has a package identity for %s origin", e.Path, wire.Origin)
	}
	return nil
}

// New returns an empty receipt for the current schema.
func New() Receipt {
	return Receipt{Version: Version, Entries: []Entry{}}
}

// Validate verifies receipt structural invariants: valid schema version,
// safe relative clean paths, origin attribution, valid SHA256 hex digests,
// non-reserved paths, and absence of duplicate or colliding entries.
func (r *Receipt) Validate() error {
	if r.Version != Version {
		return fmt.Errorf("unsupported receipt version %d", r.Version)
	}
	seen := make(map[string]string, len(r.Entries))
	seeds := make(map[string]string, len(r.SeedPaths))
	for i := range r.Entries {
		entry := &r.Entries[i]
		if entry.Path == "" {
			return errors.New("receipt entry has empty path")
		}
		if entry.Origin == nil {
			return fmt.Errorf("receipt entry %s lacks an origin", entry.Path)
		}
		switch origin := entry.Origin.(type) {
		case Package:
			if origin.ID == "" {
				return fmt.Errorf("receipt entry %s has an empty package identity", entry.Path)
			}
		case Bootstrap, MCDR:
		default:
			return fmt.Errorf("receipt entry %s has unsupported origin %T", entry.Path, entry.Origin)
		}
		clean, err := validateReceiptPath("path", entry.Path)
		if err != nil {
			return err
		}
		switch {
		case len(entry.SHA256) != 64:
			return fmt.Errorf("receipt entry %s has invalid sha256 digest %q", entry.Path, entry.SHA256)
		case strings.IndexFunc(entry.SHA256, func(c rune) bool {
			return !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F')
		}) >= 0:
			return fmt.Errorf("receipt entry %s has non-hex sha256 digest %q", entry.Path, entry.SHA256)
		}
		r.Entries[i].SHA256 = strings.ToLower(entry.SHA256)
		if err := addPath(seen, clean, entry.Path, "receipt path collision: %s and %s"); err != nil {
			return err
		}
	}
	for _, seed := range r.SeedPaths {
		clean, err := validateReceiptPath("seed path", seed)
		if err != nil {
			return err
		}
		if _, exists := seen[strings.ToLower(clean)]; exists {
			return fmt.Errorf("receipt seed path %s collides with managed output %s", seed, seen[strings.ToLower(clean)])
		}
		if err := addPath(seeds, clean, seed, "receipt seed path collision: %s and %s"); err != nil {
			return err
		}
	}
	return nil
}

func addPath(set map[string]string, clean, path, collision string) error {
	lower := strings.ToLower(clean)
	if prior, exists := set[lower]; exists {
		return fmt.Errorf(collision, prior, path)
	}
	set[lower] = clean
	return nil
}

// validateReceiptPath rejects a path that could escape the workspace, is not
// canonical, or names a file the workspace reserves. label names the path
// class in errors.
func validateReceiptPath(label, path string) (string, error) {
	clean := filepath.ToSlash(filepath.Clean(filepath.FromSlash(path)))
	if clean != path || filepath.IsAbs(path) || strings.HasPrefix(clean, "../") {
		return "", fmt.Errorf("unsafe or unnormalized receipt %s: %s", label, path)
	}
	if err := document.SafeRelativePath(clean); err != nil {
		return "", fmt.Errorf("unsafe receipt %s %s: %w", label, path, err)
	}
	lower := strings.ToLower(clean)
	if lower == ".lucy" || strings.HasPrefix(lower, ".lucy/") ||
		lower == strings.ToLower(document.LockFilename) ||
		lower == strings.ToLower(document.ManifestFilename) {
		return "", fmt.Errorf("receipt %s %s is reserved", label, path)
	}
	return clean, nil
}

// Decode parses receipt bytes strictly and verifies schema version and entry validity.
func Decode(reader io.Reader) (*Receipt, error) {
	parsed, err := decode(reader)
	if err != nil {
		return nil, receiptReadError(Filename, err)
	}
	return parsed, nil
}

func decode(reader io.Reader) (*Receipt, error) {
	var result Receipt
	loader, err := yaml.NewLoader(reader, yaml.WithKnownFields())
	if err != nil {
		return nil, fmt.Errorf("decode receipt YAML: %w", err)
	}
	if err := loader.Load(&result); err != nil {
		return nil, fmt.Errorf("decode receipt YAML: %w", err)
	}
	var trailing any
	switch err := loader.Load(&trailing); {
	case err == nil:
		return nil, errors.New("receipt contains unexpected trailing documents")
	case !errors.Is(err, io.EOF):
		return nil, fmt.Errorf("check trailing receipt documents: %w", err)
	}
	if err := result.Validate(); err != nil {
		return nil, err
	}
	return &result, nil
}

// ReadAt reads the receipt at path. A missing file returns an error that
// matches os.ErrNotExist.
func ReadAt(path string) (*Receipt, error) {
	parsed, err := readAt(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, receiptReadError(path, err)
	}
	return parsed, err
}

func readAt(path string) (*Receipt, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return decode(bytes.NewReader(raw))
}

// Read reads the receipt of the workspace at root after validating confinement.
func Read(root string) (*Receipt, error) {
	if err := workspacewrite.SafePath(root, Filename); err != nil {
		return nil, receiptReadError(Filename, err)
	}
	return ReadAt(filepath.Join(root, Filename))
}

func receiptReadError(path string, err error) error {
	return fmt.Errorf(
		"cannot read installation receipt %s: %w; remove it and rerun `lucy init` (use `--force` only after backing up `lucy.yaml`, because it replaces the manifest)",
		path, err,
	)
}

// Snapshot returns the receipt bytes without writing them.
func (r *Receipt) Snapshot() ([]byte, error) {
	if err := r.Validate(); err != nil {
		return nil, err
	}
	result := *r
	result.SeedPaths = slices.Clone(r.SeedPaths)
	slices.Sort(result.SeedPaths)
	if result.Entries == nil {
		result.Entries = []Entry{}
	} else {
		result.Entries = slices.Clone(r.Entries)
		slices.SortFunc(result.Entries, func(a, b Entry) int {
			return strings.Compare(a.Path, b.Path)
		})
	}
	return yaml.Dump(result)
}
