package operation

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"math"
	"os"
	"slices"
	"strings"

	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/filetrack"
	"github.com/mclucy/lucy/version"
	"github.com/mclucy/lucy/workspace"
)

// ExportOptions selects the project contents without changing the workspace.
// Format defaults to "lucy". The other formats, "zip" and "tar.gz", contain
// the installed server tree instead of project documents.
type ExportOptions struct {
	Format string
	// World selects "primary", "all", or a world name. Empty omits worlds.
	World string
	// Files selects "accepted" or "current" for modified tracked files.
	// Without a choice, PlanExport reports an ExportDriftError.
	Files string
	// Include and Exclude are slash-separated workspace-relative patterns.
	Include []string
	Exclude []string
	// Replace maps a selected workspace path to an absolute local file path.
	Replace         map[string]string
	IgnoreUnmanaged bool
}

// ExportDriftError lists the tracked files that need a revision choice.
type ExportDriftError struct {
	Paths []string `json:"paths"`
}

func (e *ExportDriftError) Error() string {
	return "tracked files differ from their accepted revisions: " + strings.Join(e.Paths, ", ")
}

// ExportPlan describes one reviewed export. Entries and Bytes exclude the
// archive index and compression overhead. Pass the plan unchanged to Export.
type ExportPlan struct {
	Name      string          `json:"name"`
	Format    string          `json:"format"`
	Packages  int             `json:"packages"`
	Tracked   int             `json:"tracked"`
	Worlds    []string        `json:"worlds"`
	Warnings  []string        `json:"warnings"`
	Sensitive []ExportWarning `json:"sensitive"`
	Omitted   []string        `json:"omitted"`
	Bytes     int64           `json:"bytes"`
	Entries   []string        `json:"entries"`

	root      string
	serverDir string
	worlds    []workspace.World
	worldDirs []exportEntry
	inputs    []exportEntry
	excluded  []bool
	entries   []exportEntry
	reviewed  [sha256.Size]byte
}

type exportEntry struct {
	path   string
	source string
	data   []byte
	info   os.FileInfo
	hash   string // bare SHA-256 of the selected bytes, when known
}

// PlanExport reads an absolute workspace root without taking the writer lock,
// recovering transactions, contacting upstreams, or modifying file history.
func (s *Service) PlanExport(
	ctx context.Context,
	root string,
	opts ExportOptions,
) (_ *ExportPlan, resultErr error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	root, err := absoluteRoot(root)
	if err != nil {
		return nil, err
	}
	opts.Format = cmp.Or(opts.Format, "lucy")
	if err := opts.validate(); err != nil {
		return nil, err
	}
	files, err := os.OpenRoot(root)
	if err != nil {
		return nil, fmt.Errorf("open export workspace: %w", err)
	}
	defer func() { resultErr = cmp.Or(resultErr, files.Close()) }()
	if err := checkExportJournal(files); err != nil {
		return nil, err
	}
	plan := &ExportPlan{
		root:      root,
		Format:    opts.Format,
		Worlds:    []string{},
		Warnings:  []string{},
		Sensitive: []ExportWarning{},
		Omitted:   []string{},
		excluded:  make([]bool, len(opts.Exclude)),
	}
	manifest, lock, err := plan.readDocuments(files)
	if err != nil {
		return nil, err
	}
	if err := validateExportDocuments(manifest, lock); err != nil {
		return nil, err
	}
	if err := plan.pinReceipt(ctx, files); err != nil {
		return nil, err
	}
	if err := filetrack.ValidateOwnership(root, manifest.Files, lock); err != nil {
		return nil, err
	}
	plan.Name = cmp.Or(manifest.Name, "server")
	plan.Packages = len(lock.Packages)
	if err := plan.selectTracked(ctx, files, manifest, opts); err != nil {
		return nil, err
	}
	// The decoded documents belong to this plan. Only their canonical
	// snapshots go into the archive, never source comments or private state.
	if !slices.Equal(manifest.Files, lock.Files) {
		lock.Files = manifest.Files
		lock.ManifestFingerprint, err = manifest.Fingerprint()
		if err != nil {
			return nil, err
		}
	}
	if err := s.collectExportFiles(ctx, plan, opts, manifest, lock); err != nil {
		return nil, err
	}
	if err := plan.prepareEntries(ctx, files, manifest, lock, opts.Replace); err != nil {
		return nil, err
	}
	if err := plan.checkInputs(ctx, files); err != nil {
		return nil, err
	}
	plan.reviewed, err = plan.reviewDigest()
	if err != nil {
		return nil, err
	}
	return plan, nil
}

func (opts ExportOptions) validate() error {
	switch opts.Format {
	case "lucy", "zip", "tar.gz":
	default:
		return fmt.Errorf("unsupported export format %q", opts.Format)
	}
	switch opts.Files {
	case "", "current", "accepted":
	default:
		return fmt.Errorf("export files must be accepted or current, got %q", opts.Files)
	}
	for _, name := range slices.Sorted(maps.Keys(opts.Replace)) {
		if err := validateProjectPath(name); err != nil {
			return fmt.Errorf("replacement target: %w", err)
		}
		source := opts.Replace[name]
		if err := validateReplacementSource(source); err != nil {
			return fmt.Errorf("replacement for %q: %w", name, err)
		}
		if exportMatches(opts.Exclude, name, nil) {
			return fmt.Errorf("cannot both replace and exclude %q", name)
		}
	}
	return nil
}

func (p *ExportPlan) readDocuments(root *os.Root) (*document.Manifest, *document.Lock, error) {
	raw, err := p.readInput(root, document.ManifestFilename)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, errors.New("lucy.yaml not found; run export in a Lucy workspace or run lucy init to adopt this server")
	}
	if err != nil {
		return nil, nil, fmt.Errorf("read %s for export: %w", document.ManifestFilename, err)
	}
	manifest, err := document.DecodeManifest(bytes.NewReader(raw))
	if err != nil {
		return nil, nil, fmt.Errorf("decode %s: %w", document.ManifestFilename, err)
	}
	raw, err = p.readInput(root, document.LockFilename)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, errors.New("lucy-lock.yaml not found; run lucy install before exporting")
	}
	if err != nil {
		return nil, nil, fmt.Errorf("export requires a current %s: %w", document.LockFilename, err)
	}
	lock, err := document.DecodeLock(bytes.NewReader(raw))
	if err != nil {
		return nil, nil, fmt.Errorf("decode %s: %w", document.LockFilename, err)
	}
	return manifest, lock, nil
}

// Export and restore require the same decoded, normalized document pair.
// The fingerprint alone does not prove the lock contains matching file
// declarations or even targets the same runtime directory.
func validateExportDocuments(manifest *document.Manifest, lock *document.Lock) error {
	fingerprint, err := manifest.Fingerprint()
	if err != nil {
		return err
	}
	if lock.ManifestFingerprint != fingerprint {
		return fmt.Errorf("lucy-lock.yaml is out of date with lucy.yaml; run lucy install first")
	}
	if !slices.Equal(manifest.Files, lock.Files) {
		return fmt.Errorf("tracked files in lucy-lock.yaml differ from lucy.yaml")
	}
	matches := func(selector, pin version.Version) bool {
		return selector.CanInfer() || selector == "latest" || selector == pin
	}
	server := manifest.Server
	if server.Directory != lock.Server.Directory || server.Minecraft != lock.Server.Minecraft ||
		server.Core.Product != lock.Server.Product || !matches(server.Core.ProductVersion, lock.Server.CoreVersion) ||
		server.Java.Policy() != lock.Server.Java.Selection.Policy() {
		return fmt.Errorf("server in lucy-lock.yaml differs from lucy.yaml")
	}
	if server.Directory != "." {
		if err := validateProjectPath(server.Directory); err != nil {
			return fmt.Errorf("server directory: %w", err)
		}
	}
	if (manifest.MCDR == nil) != (lock.MCDR == nil) {
		return fmt.Errorf("mcdr declaration in lucy-lock.yaml differs from lucy.yaml")
	}
	if mcdr := manifest.MCDR; mcdr != nil {
		if mcdr.Directory != lock.MCDR.Directory || !matches(mcdr.Version, lock.MCDR.Version) {
			return fmt.Errorf("mcdr runtime in lucy-lock.yaml differs from lucy.yaml")
		}
		if mcdr.Directory != "." {
			if err := validateProjectPath(mcdr.Directory); err != nil {
				return fmt.Errorf("mcdr directory: %w", err)
			}
		}
	}
	return validateProjectArtifacts(lock)
}

func (p *ExportPlan) prepareEntries(
	ctx context.Context,
	files *os.Root,
	manifest *document.Manifest,
	lock *document.Lock,
	replacements map[string]string,
) error {
	native := p.Format == "lucy"
	if native {
		declaration, err := manifest.CanonicalBytes()
		if err != nil {
			return err
		}
		pins, err := lock.Snapshot()
		if err != nil {
			return err
		}
		if len(declaration) > projectMaxMetadataBytes || len(pins) > projectMaxMetadataBytes {
			return fmt.Errorf("project documents exceed the metadata size limit")
		}
		p.entries = append(p.entries,
			exportEntry{path: document.ManifestFilename, data: declaration},
			exportEntry{path: document.LockFilename, data: pins},
		)
	}
	// Native readers can stop after the two documents. Keep tracked files
	// together ahead of potentially large world data.
	rank := func(name string) int {
		switch name {
		case document.ManifestFilename:
			return 0
		case document.LockFilename:
			return 1
		}
		if strings.HasPrefix(name, "files/") {
			return 2
		}
		return 3
	}
	slices.SortFunc(p.entries, func(a, b exportEntry) int {
		if native {
			if order := cmp.Compare(rank(a.path), rank(b.path)); order != 0 {
				return order
			}
		}
		return strings.Compare(a.path, b.path)
	})
	remaining := maps.Clone(replacements)
	p.Entries = make([]string, len(p.entries))
	for i, e := range p.entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		if i > 0 && p.entries[i-1].path == e.path {
			return fmt.Errorf("duplicate export path %q", e.path)
		}
		name := e.path
		size := e.size()
		if native {
			if len(name) > projectMaxPathBytes {
				return fmt.Errorf("entry %q exceeds the project path limit", name)
			}
			_, name, _ = strings.Cut(name, "/")
		}
		if err := p.reviewFile(files, &p.entries[i], lock.Server.Directory, name); err != nil {
			return err
		}
		if source, ok := remaining[name]; ok && e.source == source {
			delete(remaining, name)
		}
		if size > math.MaxInt64-p.Bytes {
			return fmt.Errorf("uncompressed export size overflows")
		}
		p.Bytes += size
		p.Entries[i] = e.path
	}
	if len(remaining) > 0 {
		return fmt.Errorf("replacement target %q was not selected for export", slices.Sorted(maps.Keys(remaining))[0])
	}
	return nil
}

// The private entries already pin the full path list. Omitted paths have
// no effect on the archive and can also be large.
func (p *ExportPlan) reviewDigest() ([sha256.Size]byte, error) {
	summary := *p
	summary.Entries = nil
	summary.Omitted = nil
	data, err := json.Marshal(&summary)
	if err != nil {
		return [sha256.Size]byte{}, fmt.Errorf("encode export review: %w", err)
	}
	return sha256.Sum256(data), nil
}

func (p *ExportPlan) check(ctx context.Context) (resultErr error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	if p == nil || p.root == "" {
		return fmt.Errorf("export requires a reviewed plan")
	}
	digest, err := p.reviewDigest()
	if err != nil {
		return err
	}
	if digest != p.reviewed || len(p.Entries) != len(p.entries) {
		return fmt.Errorf("export plan changed after review")
	}
	root, err := os.OpenRoot(p.root)
	if err != nil {
		return err
	}
	defer func() { resultErr = cmp.Or(resultErr, root.Close()) }()
	if err := p.checkInputs(ctx, root); err != nil {
		return err
	}
	for i, e := range p.entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		if e.path != p.Entries[i] {
			return fmt.Errorf("export entries changed after review")
		}
		if e.source == "" {
			continue
		}
		if err := e.checkFile(os.Lstat(e.source)); err != nil {
			return fmt.Errorf("export input %q: %w", e.path, err)
		}
	}
	return nil
}
