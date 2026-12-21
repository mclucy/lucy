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

// World describes one save. Directories lists server-relative slash paths,
// starting with the main save and followed by any separate dimension roots.
// Nested dimensions already belong to the main save.
type World struct {
	Name        string   `json:"name"`
	Primary     bool     `json:"primary"`
	Directories []string `json:"directories"`
	Running     bool     `json:"running"`
}

// Worlds observes saves in the effective server directory of this workspace.
func (ws *Workspace) Worlds(ctx context.Context) ([]World, error) {
	if ws == nil || ws.ServerDir == "" {
		return nil, nil
	}
	return DiscoverWorlds(ctx, ws.ServerDir)
}

// DiscoverWorlds lists generated worlds, primary first, without traversing
// region data. A world must have a level.dat file. If a session lock cannot
// be checked, discovery fails rather than reporting an idle world.
func DiscoverWorlds(ctx context.Context, serverDir string) ([]World, error) {
	worlds, _, err := scanWorlds(ctx, serverDir)
	return worlds, err
}

// A server acquires session.lock before writing its first level.dat. Report
// that activity to guards without offering an unfinished save for export.
func scanWorlds(ctx context.Context, serverDir string) ([]World, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	root, err := openWorldRoot(serverDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	defer root.Close()
	primary, err := serverLevelName(root)
	if err != nil {
		return nil, false, err
	}
	exists, err := worldDirectory(root, primary)
	if err != nil {
		return nil, false, err
	}
	scan := worldScan{root: root, primary: primary, claimed: make(map[string]string)}
	if exists {
		if err := scan.inspect(primary); err != nil {
			return nil, false, err
		}
	}
	if err := scan.siblings(ctx, "."); err != nil {
		return nil, false, err
	}
	if parent := path.Dir(primary); parent != "." {
		if ok, err := worldDirectory(root, parent); err != nil {
			return nil, false, err
		} else if ok {
			if err := scan.siblings(ctx, parent); err != nil {
				return nil, false, err
			}
		}
	}
	return scan.worlds, scan.running, nil
}

type worldScan struct {
	root    *os.Root
	primary string
	claimed map[string]string
	worlds  []World
	running bool
}

func (s *worldScan) siblings(ctx context.Context, parent string) error {
	entries, err := fs.ReadDir(s.root.FS(), parent)
	if err != nil {
		return err
	}
	// ReadDir sorts names, so a save precedes its suffixed dimensions.
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !entry.IsDir() {
			continue
		}
		name := path.Join(parent, entry.Name())
		if name == s.primary || s.claimed[strings.ToLower(name)] == name {
			continue
		}
		if err := s.inspect(name); err != nil {
			return err
		}
	}
	return nil
}

func (s *worldScan) inspect(name string) error {
	generated, err := worldFile(s.root, path.Join(name, "level.dat"))
	if err != nil {
		return err
	}
	if !generated && name != s.primary {
		return nil
	}
	if !validWorldName(name) {
		return fmt.Errorf("unsafe world directory %q", name)
	}
	running, err := worldRunning(s.root, name)
	if err != nil {
		return err
	}
	s.running = s.running || running
	if !generated {
		return nil
	}
	world := World{
		Name:        name,
		Primary:     name == s.primary,
		Directories: []string{name},
		Running:     running,
	}
	for _, dim := range []struct{ suffix, folder, id string }{
		{"_nether", "DIM-1", "the_nether"},
		{"_the_end", "DIM1", "the_end"},
	} {
		sibling := name + dim.suffix
		exists, err := worldDirectory(s.root, sibling)
		if err != nil {
			return err
		}
		if !exists {
			continue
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
			continue
		}
		for _, nested := range []string{dim.folder, "dimensions/minecraft/" + dim.id} {
			inside, err := worldDirectory(s.root, path.Join(name, nested))
			if err != nil {
				return err
			}
			if inside {
				return fmt.Errorf("ambiguous world %q: both nested and split %s directories exist", name, dim.id)
			}
		}
		world.Directories = append(world.Directories, sibling)
	}
	for _, dir := range world.Directories {
		key := strings.ToLower(dir)
		if other := s.claimed[key]; other != "" {
			return fmt.Errorf("ambiguous world directories %q and %q", other, dir)
		}
		if strings.HasPrefix(s.primary, dir+"/") || (dir == s.primary && !world.Primary) {
			return fmt.Errorf("world directory %q overlaps primary save %q", dir, s.primary)
		}
		s.claimed[key] = dir
	}
	s.running = s.running || world.Running
	s.worlds = append(s.worlds, world)
	return nil
}

func openWorldRoot(serverDir string) (*os.Root, error) {
	if serverDir == "" {
		return nil, errors.New("missing server directory")
	}
	serverDir = filepath.Clean(serverDir)
	info, err := os.Lstat(serverDir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("expected server directory, not a file or symlink: %s", serverDir)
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
