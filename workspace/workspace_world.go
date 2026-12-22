package workspace

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// World describes one save. Name is relative to the world container.
// Directories lists server-relative slash paths, starting with the main save.
// Nested dimensions are listed only when status finds a conflicting split save.
type World struct {
	Name        string   `json:"name"`
	Primary     bool     `json:"primary"`
	Directories []string `json:"directories"`
	Running     bool     `json:"running"`
}

// Worlds returns readable saves and one warning per problematic folder.
// Configuration errors and cancellation prevent discovery.
func (ws *Workspace) Worlds(ctx context.Context) ([]World, []error, error) {
	if ws == nil || ws.ServerDir == "" {
		return nil, nil, ctx.Err()
	}
	return scanWorlds(ctx, ws.ServerDir)
}

// DiscoverWorlds lists generated worlds, primary first, without traversing
// region data. A world must have a level.dat file. Export requires a complete,
// unambiguous inventory, so any folder warning invalidates the entire result.
func DiscoverWorlds(ctx context.Context, serverDir string) ([]World, error) {
	worlds, warnings, err := scanWorlds(ctx, serverDir)
	if err != nil {
		return nil, err
	}
	if len(warnings) != 0 {
		return nil, errors.Join(warnings...)
	}
	return worlds, nil
}

func scanWorlds(ctx context.Context, serverDir string) ([]World, []error, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	root, err := openWorldRoot(serverDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, ctx.Err()
	}
	if err != nil {
		return nil, nil, err
	}
	defer root.Close()
	level, err := serverLevelName(root)
	if err != nil {
		return nil, nil, err
	}
	container, err := strictWorldContainer(root)
	if err != nil {
		return nil, nil, err
	}
	if exists, err := worldDirectory(root, container); err != nil || !exists {
		return nil, nil, err
	}

	scan := worldScan{
		root:      root,
		container: container,
		primary:   path.Join(container, level),
		claimed:   make(map[string]string),
	}
	parent := path.Dir(scan.primary)
	hasParent := true
	if parent != container {
		hasParent, err = worldDirectory(root, parent)
		if err != nil {
			scan.warn(parent, err)
		}
	}
	if hasParent {
		if exists, err := worldDirectory(root, scan.primary); err != nil {
			scan.warn(scan.primary, err)
		} else if exists {
			scan.inspect(scan.primary)
		}
	}
	if err := scan.siblings(ctx, container); err != nil {
		return nil, nil, err
	}
	if parent != container && hasParent {
		if err := scan.siblings(ctx, parent); err != nil {
			return nil, nil, err
		}
	}
	return scan.worlds, scan.warnings, nil
}

type worldScan struct {
	root      *os.Root
	container string
	primary   string
	claimed   map[string]string
	worlds    []World
	warned    map[string]bool
	warnings  []error
}

// A split save is also a candidate in its parent's directory listing.
// Do not probe it again or report the same failure twice.
func (s *worldScan) warn(dir string, err error) {
	if s.warned[dir] {
		return
	}
	if s.warned == nil {
		s.warned = make(map[string]bool)
	}
	s.warned[dir] = true
	s.warnings = append(s.warnings, err)
}

func (s *worldScan) siblings(ctx context.Context, parent string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	entries, err := fs.ReadDir(s.root.FS(), parent)
	if err != nil {
		s.warn(parent, err)
	}
	// ReadDir sorts names, so a save precedes its suffixed dimensions.
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !entry.IsDir() {
			continue
		}
		dir := path.Join(parent, entry.Name())
		if dir == s.primary || s.warned[dir] {
			continue
		}
		if s.claimed[strings.ToLower(dir)] == dir {
			continue
		}
		s.inspect(dir)
	}
	return ctx.Err()
}

func (s *worldScan) inspect(dir string) {
	generated, err := worldFile(s.root, path.Join(dir, "level.dat"))
	if err != nil {
		s.warn(dir, err)
		return
	}
	if !generated {
		return
	}
	name := strings.TrimPrefix(dir, s.container+"/")
	if !validWorldName(name) {
		s.warn(dir, fmt.Errorf("unsafe world directory %q", dir))
		return
	}
	running, err := worldRunning(s.root, dir)
	if err != nil {
		s.warn(dir, err)
		return
	}
	world := World{
		Name:        name,
		Primary:     dir == s.primary,
		Directories: []string{dir},
		Running:     running,
	}
	if err := s.claim(dir, world.Primary); err != nil {
		s.warn(dir, err)
		return
	}
	for _, dim := range [...]worldDimension{
		{suffix: "_nether", folder: "DIM-1", id: "the_nether"},
		{suffix: "_the_end", folder: "DIM1", id: "the_end"},
	} {
		sibling := dir + dim.suffix
		if s.warned[sibling] {
			continue
		}
		if err := s.inspectDimension(&world, sibling, dim); err != nil {
			s.warn(sibling, err)
		}
	}
	s.worlds = append(s.worlds, world)
}

type worldDimension struct {
	suffix string
	folder string
	id     string
}

func (s *worldScan) inspectDimension(world *World, sibling string, dim worldDimension) error {
	exists, err := worldDirectory(s.root, sibling)
	if err != nil || !exists {
		return err
	}
	split, err := worldDirectory(s.root, path.Join(sibling, dim.folder))
	if err != nil {
		return err
	}
	if !split {
		split, err = worldFile(s.root, path.Join(sibling, "level.dat"))
		if err != nil {
			return err
		}
	}
	held, err := worldRunning(s.root, sibling)
	if err != nil {
		return err
	}
	world.Running = world.Running || held
	if !split {
		return nil
	}
	if err := s.claim(sibling, false); err != nil {
		return err
	}
	for _, nested := range [...]string{dim.folder, "dimensions/minecraft/" + dim.id} {
		dir := path.Join(world.Directories[0], nested)
		inside, err := worldDirectory(s.root, dir)
		if err != nil {
			s.warn(dir, err)
			continue
		}
		if inside {
			s.warn(sibling, fmt.Errorf(
				"ambiguous world %q: both nested %q and split %q directories exist",
				world.Name,
				dir,
				sibling,
			))
			world.Directories = append(world.Directories, dir)
		}
	}
	world.Directories = append(world.Directories, sibling)
	return nil
}

func (s *worldScan) claim(dir string, isPrimary bool) error {
	key := strings.ToLower(dir)
	if other := s.claimed[key]; other != "" {
		return fmt.Errorf("ambiguous world directories %q and %q", other, dir)
	}
	if strings.HasPrefix(s.primary, dir+"/") || (dir == s.primary && !isPrimary) {
		return fmt.Errorf("world directory %q overlaps primary save %q", dir, s.primary)
	}
	s.claimed[key] = dir
	return nil
}

func openWorldRoot(serverDir string) (*os.Root, error) {
	if serverDir == "" {
		return nil, errors.New("missing server directory")
	}
	return os.OpenRoot(serverDir)
}

// Root confines lookups to the server, but permits internal symlinks. Check
// every component before accepting a configured path or a dimension root.
func worldDirectory(root *os.Root, name string) (bool, error) {
	var dir string
	for component := range strings.SplitSeq(name, "/") {
		dir = filepath.Join(dir, component)
		info, err := root.Lstat(dir)
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if !info.IsDir() {
			return false, fmt.Errorf("expected world directory, not a file or symlink: %s", dir)
		}
	}
	return true, nil
}

func worldFile(root *os.Root, name string) (bool, error) {
	info, err := root.Lstat(filepath.FromSlash(name))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, fmt.Errorf("%s is not a regular file", name)
	}
	return true, nil
}
