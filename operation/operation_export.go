package operation

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/mclucy/lucy/document"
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
	Name          string          `json:"name"`
	Format        string          `json:"format"`
	Packages      int             `json:"packages"`
	Tracked       int             `json:"tracked"`
	Worlds        []string        `json:"worlds"`
	Warnings      []string        `json:"warnings"`
	Sensitive     []ExportWarning `json:"sensitive"`
	Omitted       []string        `json:"omitted"`
	OmittedWorlds []string        `json:"omitted_worlds"`
	Bytes         int64           `json:"bytes"`
	Entries       []string        `json:"entries"`

	root      string
	serverDir string
	worlds    []workspace.World
	excluded  []bool
	entries   []exportEntry
}

type exportEntry struct {
	path        string
	source      string
	data        []byte
	info        os.FileInfo
	hash        string // bare SHA-256 of the selected bytes, when known
	executeBits os.FileMode
}

func exportFileEntry(name, source string, info os.FileInfo) exportEntry {
	return exportEntry{
		path:        name,
		source:      source,
		info:        info,
		executeBits: info.Mode() & 0o111,
	}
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
		root:          root,
		Format:        opts.Format,
		Worlds:        []string{},
		Warnings:      []string{},
		Sensitive:     []ExportWarning{},
		Omitted:       []string{},
		OmittedWorlds: []string{},
		excluded:      make([]bool, len(opts.Exclude)),
	}
	manifest, lock, err := readExportDocuments(files)
	if err != nil {
		return nil, err
	}
	if err := validateExportDocuments(manifest, lock); err != nil {
		return nil, err
	}
	pinned := false
	for _, digest := range lock.Server.Hashes {
		pinned = pinned || strings.TrimSpace(digest) != ""
	}
	if !pinned {
		return nil, errors.New("server core has no pinned digest; run lucy install before exporting")
	}
	plan.Name = cmp.Or(manifest.Name, "server")
	plan.Packages = len(lock.Packages)
	if plan.Format == "lucy" {
		// Reserve the document prefix before appending potentially large worlds.
		plan.entries = make([]exportEntry, 2, len(manifest.Files)+2)
	}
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
	if err := s.collectExportFiles(ctx, files, plan, opts, manifest, lock); err != nil {
		return nil, err
	}
	if err := plan.prepareEntries(ctx, files, manifest, lock, opts.Replace); err != nil {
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

func readExportDocuments(root *os.Root) (*document.Manifest, *document.Lock, error) {
	for _, name := range []string{document.ManifestFilename, document.LockFilename} {
		info, err := root.Lstat(name)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, nil, err
		}
		if err == nil && (!info.Mode().IsRegular() || info.Size() > projectMaxMetadataBytes) {
			return nil, nil, fmt.Errorf("%s must be a regular file within the project metadata size limit", name)
		}
	}
	manifest, err := document.ManifestFile(root.Name()).Read()
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, errors.New("lucy.yaml not found; run export in a Lucy workspace or run lucy init to adopt this server")
	}
	if err != nil {
		return nil, nil, fmt.Errorf("read %s for export: %w", document.ManifestFilename, err)
	}
	lock, err := document.LockFile(root.Name()).Read()
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, errors.New("lucy-lock.yaml not found; run lucy install before exporting")
	}
	if err != nil {
		return nil, nil, fmt.Errorf("export requires a current %s: %w", document.LockFilename, err)
	}
	return manifest, lock, nil
}

// Export and restore require the same decoded, normalized document pair.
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
	return nil
}

func (p *ExportPlan) prepareEntries(
	ctx context.Context,
	files *os.Root,
	manifest *document.Manifest,
	lock *document.Lock,
	replacements map[string]string,
) error {
	native := p.Format == "lucy"
	payload := p.entries
	if native {
		payload = payload[2:]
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
		p.entries[0] = exportEntry{path: document.ManifestFilename, data: declaration}
		p.entries[1] = exportEntry{path: document.LockFilename, data: pins}
	}
	slices.SortFunc(payload, func(a, b exportEntry) int {
		return strings.Compare(a.path, b.path)
	})
	remaining := maps.Clone(replacements)
	p.Entries = make([]string, len(p.entries))
	for i, e := range p.entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := e.path
		size := e.size()
		if native && len("files/")+len(name) > projectMaxPathBytes {
			return fmt.Errorf("entry %q exceeds the project path limit", name)
		}
		if err := p.reviewFile(files, &p.entries[i], lock.Server.Directory); err != nil {
			return err
		}
		if source, ok := remaining[name]; ok && e.source == source {
			delete(remaining, name)
		}
		p.Bytes += size
		p.Entries[i] = e.path
	}
	if len(remaining) > 0 {
		return fmt.Errorf("replacement target %q was not selected for export", slices.Sorted(maps.Keys(remaining))[0])
	}
	return nil
}

func (p *ExportPlan) check(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if p == nil || p.root == "" {
		return fmt.Errorf("export requires a reviewed plan")
	}
	if err := checkExportWorlds(ctx, p); err != nil {
		return err
	}
	for _, e := range p.entries {
		if err := ctx.Err(); err != nil {
			return err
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
