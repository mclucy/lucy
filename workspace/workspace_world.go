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

// DiscoverWorlds returns readable saves, primary first, and one warning per
// unreadable folder. Configuration errors and cancellation stop discovery.
func DiscoverWorlds(ctx context.Context, serverDir string) ([]World, []error, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	root, err := os.OpenRoot(serverDir)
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
		claimed:   make(map[string]bool),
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
	claimed   map[string]bool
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
		if dir == s.primary || s.warned[dir] || s.claimed[dir] {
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
	running, err := probeSave(filepath.Join(s.root.Name(), filepath.FromSlash(dir)))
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
	s.claimed[dir] = true
	for _, dim := range [...]worldDimension{
		{suffix: "_nether", folder: "DIM-1", id: "the_nether"},
		{suffix: "_the_end", folder: "DIM1", id: "the_end"},
	} {
		sibling := dir + dim.suffix
		if s.warned[sibling] || s.claimed[sibling] {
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
	held, err := probeSave(filepath.Join(s.root.Name(), filepath.FromSlash(sibling)))
	if err != nil {
		return err
	}
	world.Running = world.Running || held
	if !split {
		return nil
	}
	s.claimed[sibling] = true
	for _, nested := range [...]string{dim.folder, "dimensions/minecraft/" + dim.id} {
		dir := path.Join(world.Directories[0], nested)
		inside, err := worldDirectory(s.root, dir)
		if err != nil {
			s.warn(dir, err)
			continue
		}
		if inside {
			world.Directories = append(world.Directories, dir)
		}
	}
	world.Directories = append(world.Directories, sibling)
	return nil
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
