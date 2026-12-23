package operation

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/input"
	"github.com/mclucy/lucy/install"
	"github.com/mclucy/lucy/internal/fileglob"
	"github.com/mclucy/lucy/internal/workspacewrite"
	"github.com/mclucy/lucy/receipt"
)

type exportInventory struct {
	root    *os.Root
	plan    *ExportPlan
	opts    ExportOptions
	lock    *document.Lock
	paths   projectPaths
	claimed map[string]bool
	worlds  map[string]bool
}

func (s *Service) collectExportFiles(
	ctx context.Context,
	root *os.Root,
	plan *ExportPlan,
	opts ExportOptions,
	manifest *document.Manifest,
	lock *document.Lock,
) error {
	// Validate the original spelling before cleaning it, so a ".." component
	// cannot disappear. Keep the caller's patterns intact.
	cloned := false
	for n, pattern := range opts.Include {
		clean, err := input.TrackedPath(pattern)
		if err != nil {
			return fmt.Errorf("invalid workspace export pattern %q", pattern)
		}
		if clean != pattern {
			if !cloned {
				opts.Include = slices.Clone(opts.Include)
				cloned = true
			}
			opts.Include[n] = clean
		}
	}
	for _, pattern := range opts.Exclude {
		clean, err := input.TrackedPath(pattern)
		if err != nil || clean != pattern || !doublestar.ValidatePattern(pattern) {
			return fmt.Errorf("invalid workspace export pattern %q", pattern)
		}
	}
	i := &exportInventory{
		root:    root,
		plan:    plan,
		opts:    opts,
		lock:    lock,
		paths:   make(projectPaths),
		claimed: make(map[string]bool),
		worlds:  make(map[string]bool),
	}
	if err := i.selectWorlds(ctx); err != nil {
		return err
	}
	seeds, err := s.collectRuntime(ctx, i)
	if err != nil {
		return fmt.Errorf("export server runtime: %w", err)
	}
	for _, file := range manifest.Files {
		if i.worldPath(file.Path) {
			return fmt.Errorf("world file %q cannot be tracked in an export; exclude it or untrack it and use --world", file.Path)
		}
		if plan.Format == "lucy" && projectPackagePath(lock, file.Path) {
			return fmt.Errorf("unmanaged package %q cannot be a tracked project file; exclude it or export a plain archive", file.Path)
		}
		if err := i.claim(file.Path); err != nil {
			return err
		}
	}
	for _, name := range seeds {
		if i.claimed[name] || exportMatches(opts.Exclude, name, plan.excluded) {
			continue
		}
		if err := i.extra(name, true); err != nil {
			return err
		}
	}
	for dir, selected := range i.worlds {
		if selected && !i.worldPath(dir) {
			if err := i.walkWorld(ctx, dir); err != nil {
				return err
			}
		}
	}
	for _, pattern := range opts.Include {
		if err := i.include(ctx, pattern); err != nil {
			return err
		}
	}
	dirs := []string{path.Join(lock.Server.Directory, "mods"), path.Join(lock.Server.Directory, "plugins")}
	if lock.MCDR != nil {
		dir := path.Join(lock.MCDR.Directory, "plugins")
		if !slices.Contains(dirs, dir) {
			dirs = append(dirs, dir)
		}
	}
	for _, dir := range dirs {
		if err := i.packages(ctx, dir); err != nil {
			return err
		}
	}
	for n, matched := range plan.excluded {
		if !matched {
			return fmt.Errorf("exclude pattern %q selects no exportable files", opts.Exclude[n])
		}
	}
	if err := i.preserveLevelName(); err != nil {
		return err
	}
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return err
	}
	for dir := range i.worlds {
		top, _, _ := strings.Cut(dir, "/")
		i.claimed[top] = true
	}
	for _, d := range entries {
		name := d.Name()
		_, known := i.paths[strings.ToLower(name)]
		if !known && !i.claimed[name] && !skipExportName(name) && !exportMatches(opts.Exclude, name, nil) {
			plan.Omitted = append(plan.Omitted, name)
		}
	}
	return nil
}

func (i *exportInventory) claim(name string) error {
	if err := validateProjectPath(name); err != nil {
		return err
	}
	if err := i.paths.add(name); err != nil {
		return err
	}
	i.claimed[name] = true
	return nil
}

// Claim dynamic bootstrap outputs before tracked files. Native projects need
// no installation, but must not treat an installed output as a user file.
func (s *Service) collectRuntime(ctx context.Context, i *exportInventory) ([]string, error) {
	paths, err := receipt.ManagedPaths(i.lock)
	if err != nil {
		return nil, err
	}
	for _, name := range paths {
		if err := i.claim(name); err != nil {
			return nil, err
		}
	}
	if i.plan.Format == "lucy" {
		recorded, err := receipt.Read(i.plan.root)
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		for _, entry := range recorded.Entries {
			if _, runtime := entry.Origin.(receipt.Bootstrap); runtime && !i.claimed[entry.Path] {
				if err := i.claim(entry.Path); err != nil {
					return nil, err
				}
			}
		}
		return nil, nil
	}
	recorded, err := install.CurrentReceipt(ctx, i.plan.root, i.lock, s.logger)
	if err != nil {
		return nil, err
	}
	if recorded == nil {
		return nil, errors.New("a plain archive requires a current installation; run lucy install")
	}
	for _, record := range recorded.Entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		name := record.Path
		if !i.claimed[name] {
			if err := i.claim(name); err != nil {
				return nil, err
			}
		}
		if exportMatches(i.opts.Exclude, name, nil) || i.opts.Replace[name] != "" {
			return nil, fmt.Errorf("cannot omit or replace required installed file %q", name)
		}
		entry, err := i.installedEntry(name)
		if err != nil {
			return nil, err
		}
		entry.hash = record.SHA256
		i.plan.entries = append(i.plan.entries, entry)
	}
	return recorded.SeedPaths, nil
}

func (i *exportInventory) installedEntry(name string) (exportEntry, error) {
	if i.worldPath(name) {
		return exportEntry{}, fmt.Errorf("installed file %q overlaps a world", name)
	}
	if err := workspacewrite.SafePath(i.plan.root, name); err != nil {
		return exportEntry{}, err
	}
	info, err := i.root.Lstat(filepath.FromSlash(name))
	if err != nil {
		return exportEntry{}, fmt.Errorf("check installed file %q: %w", name, err)
	}
	if !info.Mode().IsRegular() {
		return exportEntry{}, fmt.Errorf("installed file %q is not regular", name)
	}
	return exportEntry{
		path:   name,
		source: filepath.Join(i.plan.root, filepath.FromSlash(name)),
		info:   info,
	}, nil
}

func projectPackagePath(lock *document.Lock, name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".jar", ".pyz", ".mcdr", ".py":
	default:
		return false
	}
	dir := path.Dir(name)
	return strings.EqualFold(dir, path.Join(lock.Server.Directory, "mods")) ||
		strings.EqualFold(dir, path.Join(lock.Server.Directory, "plugins")) ||
		lock.MCDR != nil && strings.EqualFold(dir, path.Join(lock.MCDR.Directory, "plugins"))
}

func skipExportName(name string) bool {
	lower := strings.ToLower(name)
	switch lower {
	case ".lucy", ".git", ".hg", ".svn", ".ssh", document.ManifestFilename, document.LockFilename:
		return true
	}
	return strings.HasSuffix(lower, ".lock")
}

func (i *exportInventory) walkWorld(ctx context.Context, dir string) error {
	if err := workspacewrite.SafePath(i.plan.root, dir); err != nil {
		return err
	}
	return fs.WalkDir(i.root.FS(), dir, func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if selected, world := i.worlds[name]; world && !selected {
			return fs.SkipDir
		}
		if skipExportName(d.Name()) || exportMatches(i.opts.Exclude, name, i.plan.excluded) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return validateProjectPath(name)
		}
		if name == dir || !d.Type().IsRegular() {
			return fmt.Errorf("cannot export symlink or non-regular world entry %q", name)
		}
		if i.opts.Replace[name] != "" {
			return fmt.Errorf("cannot replace world file %q", name)
		}
		if err := validateProjectPath(name); err != nil {
			return err
		}
		if err := i.paths.add(name); err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		source := filepath.Join(i.plan.root, filepath.FromSlash(name))
		i.plan.entries = append(i.plan.entries, exportEntry{path: name, source: source, info: info})
		return nil
	})
}

func (i *exportInventory) include(ctx context.Context, pattern string) error {
	entries, err := fileglob.Match(i.root.FS(), pattern)
	if err != nil {
		return err
	}
	if len(entries) == 1 && entries[0].Dir && entries[0].Path == pattern {
		entries, err = fileglob.Match(i.root.FS(), pattern+"/**")
		if err != nil {
			return err
		}
	}
	matched := false
next:
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := entry.Path
		if entry.Dir {
			continue
		}
		if i.claimed[name] {
			matched = true
			continue
		}
		if i.worldPath(name) {
			if i.paths[strings.ToLower(name)] {
				matched = true
			}
			continue
		}
		for part := range strings.SplitSeq(name, "/") {
			if skipExportName(part) {
				continue next
			}
		}
		if exportMatches(i.opts.Exclude, name, i.plan.excluded) {
			continue
		}
		if err := i.extra(name, true); err != nil {
			return err
		}
		matched = true
	}
	if !matched {
		return fmt.Errorf("include pattern %q selects no exportable files", pattern)
	}
	return nil
}

func (i *exportInventory) packages(ctx context.Context, dir string) error {
	if err := workspacewrite.SafePath(i.plan.root, dir); err != nil {
		return err
	}
	entries, err := fs.ReadDir(i.root.FS(), dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, d := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := path.Join(dir, d.Name())
		if d.IsDir() || i.claimed[name] || !projectPackagePath(i.lock, name) || i.worldPath(name) ||
			exportMatches(i.opts.Exclude, name, i.plan.excluded) {
			continue
		}
		if err := i.extra(name, false); err != nil {
			return err
		}
	}
	return nil
}

func (i *exportInventory) extra(name string, replaceable bool) error {
	if projectPackagePath(i.lock, name) {
		switch {
		case i.opts.IgnoreUnmanaged:
			i.plan.Warnings = append(i.plan.Warnings, "omitted unmanaged package: "+name)
			i.claimed[name] = true
			return nil
		case i.plan.Format == "lucy":
			return fmt.Errorf("unmanaged package %q; use --ignore-unmanaged to omit it or export a plain archive", name)
		default:
			i.plan.Warnings = append(i.plan.Warnings, "included unmanaged package: "+name)
		}
	}
	if err := i.claim(name); err != nil {
		return err
	}
	entry, err := i.installedEntry(name)
	if err != nil {
		return err
	}
	if source := i.opts.Replace[name]; source != "" {
		if !replaceable {
			return fmt.Errorf("only tracked or explicitly included extra files may be replaced: %q", name)
		}
		info, err := os.Lstat(source)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("export source for %q is not a regular file", name)
		}
		entry.source, entry.info = source, info
	}
	i.plan.entries = append(i.plan.entries, entry)
	return nil
}

// A candidate can satisfy several overlapping patterns. A nil hits slice
// checks the policy without counting a path that might not be a candidate.
func exportMatches(patterns []string, name string, hits []bool) bool {
	anyMatch := false
	for n, pattern := range patterns {
		for candidate := name; candidate != "."; candidate = path.Dir(candidate) {
			if matched, _ := doublestar.Match(pattern, candidate); matched {
				if hits == nil {
					return true
				}
				hits[n] = true
				anyMatch = true
				break
			}
		}
	}
	return anyMatch
}
