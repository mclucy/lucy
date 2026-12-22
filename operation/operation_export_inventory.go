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
	"github.com/mclucy/lucy/bootstrap"
	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/input"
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
	dirs    map[string]bool
	worlds  map[string]bool
	matched []bool
}

func (s *Service) collectExportFiles(
	ctx context.Context,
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
		if err != nil || !doublestar.ValidatePattern(clean) {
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
	root, err := os.OpenRoot(plan.root)
	if err != nil {
		return err
	}
	defer root.Close()
	i := &exportInventory{
		root:    root,
		plan:    plan,
		opts:    opts,
		lock:    lock,
		paths:   make(projectPaths),
		claimed: make(map[string]bool),
		dirs:    make(map[string]bool),
		worlds:  make(map[string]bool),
		matched: make([]bool, len(opts.Include)),
	}
	if err := i.selectWorlds(ctx); err != nil {
		return err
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
	if err := i.runtime(ctx); err != nil {
		return fmt.Errorf("export server runtime: %w", err)
	}
	i.visitDirectory(path.Join(lock.Server.Directory, "mods"))
	i.visitDirectory(path.Join(lock.Server.Directory, "plugins"))
	if lock.MCDR != nil {
		i.visitDirectory(path.Join(lock.MCDR.Directory, "plugins"))
	}
	if err := i.walk(ctx, ".", false); err != nil {
		return err
	}
	for n, matched := range i.matched {
		if !matched {
			return fmt.Errorf("include pattern %q selects no exportable files", opts.Include[n])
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
	// The root listing is sorted. A selected file also claims its parents,
	// including when a world setting was generated after the walk.
	plan.Omitted = slices.DeleteFunc(plan.Omitted, func(name string) bool {
		_, selected := i.paths[strings.ToLower(name)]
		return selected
	})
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

func (i *exportInventory) dataPath(name string) string {
	if i.plan.Format == "lucy" {
		return "data/" + name
	}
	return name
}

func (i *exportInventory) visitDirectory(dir string) {
	for dir != "." && !i.dirs[dir] {
		i.dirs[dir] = true
		dir = path.Dir(dir)
	}
}

// A lock can describe a project without an installation. A plain archive
// needs the actual committed image, including dynamic bootstrap outputs.
func (i *exportInventory) runtime(ctx context.Context) error {
	lock := i.lock
	outputs, err := bootstrap.Outputs(lock.Server)
	if err != nil {
		return err
	}
	required := make(map[string]receipt.Origin, len(outputs)+len(lock.Packages))
	for _, output := range outputs {
		name := path.Join(lock.Server.Directory, output)
		if err := i.claim(name); err != nil {
			return err
		}
		required[name] = receipt.Bootstrap{}
	}
	if lock.MCDR != nil {
		name := path.Join(lock.MCDR.Directory, "run-mcdr.sh")
		if err := i.claim(name); err != nil {
			return err
		}
		required[name] = receipt.MCDR{}
	}
	pins := make(map[string]string, len(lock.Packages))
	if i.plan.Format != "lucy" {
		core, err := bootstrap.CorePath(lock.Server)
		if err != nil {
			return err
		}
		if core != "" {
			pins[path.Join(lock.Server.Directory, core)] = lock.Server.Hashes["sha256"]
		}
		for _, input := range lock.Server.Inputs {
			relative, err := bootstrap.InputPath(lock.Server.Bootstrap, input)
			if err != nil {
				return err
			}
			pins[path.Join(lock.Server.Directory, relative)] = input.Hashes["sha256"]
		}
	}
	for n := range lock.Packages {
		pkg := &lock.Packages[n]
		if !pkg.Enabled() {
			continue
		}
		dest, err := lock.PackageDestination(pkg)
		if err != nil {
			return err
		}
		name := filepath.ToSlash(dest)
		if err := i.claim(name); err != nil {
			return err
		}
		required[name] = receipt.Package{ID: pkg.Provider.String() + ":" + pkg.ProjectID}
		pins[name] = pkg.Hashes["sha256"]
	}
	recorded, err := receipt.Read(i.plan.root)
	if errors.Is(err, os.ErrNotExist) {
		if i.plan.Format == "lucy" {
			return nil
		}
		return errors.New("a plain archive requires an installed server; run lucy install")
	}
	if err != nil {
		return err
	}
	if i.plan.Format == "lucy" {
		for _, entry := range recorded.Entries {
			if _, runtime := entry.Origin.(receipt.Bootstrap); runtime && !i.claimed[entry.Path] {
				if err := i.claim(entry.Path); err != nil {
					return err
				}
			}
		}
		return nil
	}
	bootstrapID, err := receipt.BootstrapFingerprint(lock)
	if err != nil {
		return err
	}
	packageID, err := receipt.PackageFingerprint(lock)
	if err != nil {
		return err
	}
	if recorded.BootstrapFingerprint != bootstrapID || recorded.PackageFingerprint != packageID {
		return errors.New("installation receipt does not match the lock; run lucy install")
	}
	buf := make([]byte, 128<<10)
	for _, entry := range recorded.Entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := entry.Path
		if want, ok := required[name]; ok {
			if want != entry.Origin || pins[name] != "" && !strings.EqualFold(pins[name], entry.SHA256) {
				return fmt.Errorf("installed file %q does not match the lock; run lucy install", name)
			}
			delete(required, name)
		} else {
			if _, ok := entry.Origin.(receipt.Bootstrap); !ok {
				return fmt.Errorf("unexpected installed file %q; run lucy install", name)
			}
			if err := i.checkOutput(name, bootstrap.ZoneManaged); err != nil {
				return err
			}
			if err := i.claim(name); err != nil {
				return err
			}
		}
		if err := i.deployed(ctx, entry, buf); err != nil {
			return err
		}
	}
	if len(required) != 0 {
		return errors.New("installation receipt is incomplete; run lucy install")
	}
	for _, name := range recorded.SeedPaths {
		if lock.MCDR != nil && name == path.Join(lock.MCDR.Directory, "config.yml") {
			continue
		}
		if err := i.checkOutput(name, bootstrap.ZoneSeed); err != nil {
			return err
		}
		if err := i.seed(name); err != nil {
			return err
		}
	}
	if lock.MCDR != nil {
		return i.seed(path.Join(lock.MCDR.Directory, "config.yml"))
	}
	return nil
}

func (i *exportInventory) checkOutput(name string, zone bootstrap.OutputZone) error {
	rel, err := filepath.Rel(i.lock.Server.Directory, filepath.FromSlash(name))
	if err != nil {
		return err
	}
	spec, known, err := bootstrap.ClassifyOutput(i.lock.Server, filepath.ToSlash(rel))
	if err != nil {
		return err
	}
	if !known || spec.Zone != zone {
		return fmt.Errorf("unexpected runtime output %q in installation receipt", name)
	}
	return nil
}

// Seeds belong to the user after installation. A receipt records that the
// installer supplied a default, not that the file must still exist.
func (i *exportInventory) seed(name string) error {
	if i.claimed[name] {
		return nil
	}
	if exportMatches(i.opts.Exclude, name, nil) {
		if _, err := i.root.Lstat(filepath.FromSlash(name)); errors.Is(err, os.ErrNotExist) {
			return nil
		} else if err != nil {
			return err
		}
		exportMatches(i.opts.Exclude, name, i.plan.excluded)
		return nil
	}
	if err := i.claim(name); err != nil {
		return err
	}
	entry, err := i.installedEntry(name)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if source := i.opts.Replace[name]; source != "" {
		return i.replacement(name, source)
	}
	if err == nil {
		i.plan.entries = append(i.plan.entries, entry)
	}
	return nil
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

func (i *exportInventory) deployed(ctx context.Context, record receipt.Entry, buf []byte) error {
	name := record.Path
	if exportMatches(i.opts.Exclude, name, i.plan.excluded) || i.opts.Replace[name] != "" {
		return fmt.Errorf("cannot omit or replace required installed file %q", name)
	}
	entry, err := i.installedEntry(name)
	if err != nil {
		return err
	}
	entry.hash = record.SHA256
	digest, err := hashExportEntry(ctx, i.root, entry, buf)
	if err != nil {
		return err
	}
	mode := workspacewrite.EffectiveInstallMode(entry.info.Mode().Perm())
	if digest != record.SHA256 || record.Mode != 0 && mode != workspacewrite.EffectiveInstallMode(os.FileMode(record.Mode)) {
		return fmt.Errorf("installed file %q has changed; run lucy install", name)
	}
	i.plan.entries = append(i.plan.entries, entry)
	return nil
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

// Walk each selected subtree once. Package directories need only a listing;
// do not descend into plugin data unless requested by an include pattern.
func (i *exportInventory) walk(ctx context.Context, dir string, world bool) error {
	entries, err := fs.ReadDir(i.root.FS(), dir)
	if err != nil {
		return err
	}
	for _, d := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := path.Join(dir, d.Name())
		lower := strings.ToLower(d.Name())
		switch lower {
		case ".lucy", ".git", ".hg", ".svn", ".ssh", document.ManifestFilename, document.LockFilename:
			continue
		}
		if strings.HasSuffix(lower, ".lock") {
			continue
		}
		if dir == "." && !exportMatches(i.opts.Exclude, name, nil) {
			if _, known := i.paths[lower]; !known {
				i.plan.Omitted = append(i.plan.Omitted, name)
			}
		}
		if d.IsDir() {
			selected, found := i.worlds[name]
			if found && !selected {
				continue
			}
			if !world && !i.dirs[name] && !i.couldInclude(name) {
				continue
			}
			if world && exportMatches(i.opts.Exclude, name, i.plan.excluded) {
				continue
			}
			if err := validateProjectPath(name); err != nil {
				return err
			}
			if world || selected {
				info, err := d.Info()
				if err != nil {
					return err
				}
				i.plan.worldDirs = append(i.plan.worldDirs, exportEntry{
					path:   name,
					source: filepath.Join(i.plan.root, filepath.FromSlash(name)),
					info:   info,
				})
			}
			if err := i.walk(ctx, name, world || selected); err != nil {
				return err
			}
			continue
		}
		if i.dirs[name] || d.Type()&fs.ModeSymlink != 0 && i.couldInclude(name) {
			if exportMatches(i.opts.Exclude, name, i.plan.excluded) {
				continue
			}
			return fmt.Errorf("expected a directory without symlinks at %q", name)
		}
		if err := i.file(name, d, world); err != nil {
			return err
		}
	}
	return nil
}

func (i *exportInventory) file(name string, d fs.DirEntry, world bool) error {
	managed := i.claimed[name]
	pkg := projectPackagePath(i.lock, name)
	if !managed && (world || pkg) && exportMatches(i.opts.Exclude, name, i.plan.excluded) {
		return nil
	}
	var include bool
	for n, pattern := range i.opts.Include {
		matched, _ := doublestar.Match(pattern, name)
		if matched || strings.HasPrefix(name, pattern+"/") {
			if !include && !managed && !world && !pkg && exportMatches(i.opts.Exclude, name, i.plan.excluded) {
				return nil
			}
			i.matched[n] = true
			include = true
		}
	}
	if managed {
		if world {
			return fmt.Errorf("world file %q overlaps a managed output", name)
		}
		return nil
	}
	if pkg {
		switch {
		case i.opts.IgnoreUnmanaged:
			i.plan.Warnings = append(i.plan.Warnings, "omitted unmanaged package: "+name)
			return nil
		case i.plan.Format == "lucy":
			return fmt.Errorf("unmanaged package %q; use --ignore-unmanaged to omit it or export a plain archive", name)
		default:
			i.plan.Warnings = append(i.plan.Warnings, "included unmanaged package: "+name)
		}
	} else if !include && !world {
		return nil
	}
	if err := validateProjectPath(name); err != nil {
		return err
	}
	if err := i.paths.add(name); err != nil {
		return err
	}
	if !d.Type().IsRegular() {
		return fmt.Errorf("cannot export symlink or non-regular file %q", name)
	}
	if replacement := i.opts.Replace[name]; replacement != "" {
		if world || !include {
			return fmt.Errorf("only tracked or explicitly included extra files may be replaced: %q", name)
		}
		return i.replacement(name, replacement)
	}
	info, err := d.Info()
	if err != nil {
		return err
	}
	source := filepath.Join(i.plan.root, filepath.FromSlash(name))
	return i.addSource(name, source, info)
}

func (i *exportInventory) replacement(name, source string) error {
	info, err := os.Lstat(source)
	if err != nil {
		return err
	}
	return i.addSource(name, source, info)
}

func (i *exportInventory) addSource(name, source string, info os.FileInfo) error {
	if !info.Mode().IsRegular() {
		return fmt.Errorf("export source for %q is not a regular file", name)
	}
	i.plan.entries = append(i.plan.entries, exportEntry{path: i.dataPath(name), source: source, info: info})
	return nil
}

func (i *exportInventory) couldInclude(dir string) bool {
	for _, pattern := range i.opts.Include {
		if dir == pattern || strings.HasPrefix(dir, pattern+"/") {
			return true
		}
		for component := range strings.SplitSeq(dir, "/") {
			var part string
			part, pattern, _ = strings.Cut(pattern, "/")
			if part == "**" {
				return true
			}
			if match, _ := doublestar.Match(part, component); !match {
				pattern = ""
				break
			}
		}
		if pattern != "" {
			return true
		}
	}
	return false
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
