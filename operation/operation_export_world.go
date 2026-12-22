package operation

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/mclucy/lucy/internal/workspacewrite"
	"github.com/mclucy/lucy/workspace"
)

// Discover even unselected worlds when a file selection could reach them.
// Neither a tracked declaration nor a broad include can opt in to world data.
func (i *exportInventory) selectWorlds(ctx context.Context) error {
	selector := i.opts.World
	if selector == "" && len(i.opts.Include) == 0 && len(i.plan.entries) == 0 {
		return nil
	}
	dir := i.lock.Server.Directory
	if err := workspacewrite.SafePath(i.plan.root, dir); err != nil {
		return err
	}
	i.plan.serverDir = filepath.Join(i.plan.root, filepath.FromSlash(dir))
	worlds, warnings, err := workspace.DiscoverWorlds(ctx, i.plan.serverDir)
	if len(warnings) != 0 {
		return errors.Join(warnings...)
	}
	if err != nil {
		return err
	}
	for _, world := range worlds {
		selected := selector == "all" || selector == world.Name
		if selector == "primary" {
			selected = world.Primary
		}
		if selected {
			if world.Running {
				return worldInUse(world.Name)
			}
			i.plan.Worlds = append(i.plan.Worlds, world.Name)
			i.plan.worlds = append(i.plan.worlds, world)
		}
		for _, relative := range world.Directories {
			name := path.Join(dir, relative)
			if err := validateProjectPath(name); err != nil {
				return err
			}
			i.worlds[name] = selected
			if !selected {
				// A broad glob may cross the server directory. Only a literal
				// world prefix requests world data through --include.
				for _, pattern := range i.opts.Include {
					if pattern == name || strings.HasPrefix(pattern, name+"/") {
						return fmt.Errorf("cannot include world directory %q as extra files; use --world", name)
					}
				}
				continue
			}
			if exportMatches(i.opts.Exclude, name) || exportMatches(i.opts.Exclude, path.Join(name, "level.dat")) {
				return fmt.Errorf("cannot exclude the selected world directory %q or its level.dat", name)
			}
			i.visitDirectory(name)
		}
	}
	if selector != "" && len(i.plan.worlds) == 0 {
		if len(worlds) == 0 {
			return errors.New("no world found; generate one on the server or export without --world")
		}
		available := make([]string, len(worlds))
		for n, world := range worlds {
			available[n] = world.Name
		}
		return fmt.Errorf("world %q not found; available worlds: %s", selector, strings.Join(available, ", "))
	}
	return nil
}

func worldInUse(name string) error {
	return fmt.Errorf("world %q is in use; stop the server before exporting it", name)
}

func (i *exportInventory) worldPath(name string) bool {
	for dir := range i.worlds {
		if len(name) > len(dir) && name[len(dir)] == '/' && strings.EqualFold(name[:len(dir)], dir) {
			return true
		}
	}
	return false
}

// Naming a single secondary world makes it the restored server's primary.
// Generate only level-name, not the source server's host settings or secrets.
func (i *exportInventory) preserveLevelName() error {
	if len(i.plan.worlds) == 0 {
		return nil
	}
	primary := i.plan.worlds[0].Name
	for _, world := range i.plan.worlds {
		marker := path.Join(i.lock.Server.Directory, world.Name, "level.dat")
		if !i.paths[strings.ToLower(marker)] {
			return fmt.Errorf("missing %q in selected world; check the server directory and exclusions", marker)
		}
		if world.Primary {
			primary = world.Name
		}
	}
	name := path.Join(i.lock.Server.Directory, "server.properties")
	for _, entry := range i.plan.entries {
		rel := entry.path
		if i.plan.Format == "lucy" {
			_, rel, _ = strings.Cut(rel, "/")
		}
		if !strings.EqualFold(rel, name) {
			continue
		}
		if rel != name {
			return fmt.Errorf("export path %q conflicts with %q", rel, name)
		}
		level, err := i.exportedLevelName(entry)
		if err != nil {
			return fmt.Errorf("read exported %s: %w", name, err)
		}
		if level != primary {
			return fmt.Errorf(
				"%s must set level-name to %q for the selected world; use --replace or --exclude for this file",
				name, primary,
			)
		}
		return nil
	}
	if primary == "world" {
		return nil
	}
	if err := i.paths.add(name); err != nil {
		return err
	}
	i.plan.entries = append(i.plan.entries, exportEntry{
		path: i.dataPath(name),
		data: []byte("level-name=" + primary + "\n"),
	})
	return nil
}

func (i *exportInventory) exportedLevelName(entry exportEntry) (string, error) {
	const maxProperties = 1 << 20
	if entry.size() > maxProperties {
		return "", errors.New("server.properties exceeds 1 MiB")
	}
	if entry.source == "" {
		return workspace.LevelName(entry.data)
	}
	file, err := openExportEntry(i.root, entry)
	if err != nil {
		return "", err
	}
	data, readErr := io.ReadAll(io.LimitReader(file, entry.size()+1))
	if err := cmp.Or(readErr, file.Close()); err != nil {
		return "", err
	}
	if int64(len(data)) != entry.size() {
		return "", errors.New("server.properties changed during export")
	}
	return workspace.LevelName(data)
}

func checkExportWorlds(ctx context.Context, plan *ExportPlan) error {
	if len(plan.worlds) == 0 {
		return nil
	}
	dir, err := filepath.Rel(plan.root, plan.serverDir)
	if err != nil {
		return err
	}
	if err := workspacewrite.SafePath(plan.root, dir); err != nil {
		return err
	}
	current, warnings, err := workspace.DiscoverWorlds(ctx, plan.serverDir)
	if len(warnings) != 0 {
		return errors.Join(warnings...)
	}
	if err != nil {
		return err
	}
	for _, expected := range plan.worlds {
		n := slices.IndexFunc(current, func(w workspace.World) bool { return w.Name == expected.Name })
		if n < 0 || current[n].Primary != expected.Primary || !slices.Equal(current[n].Directories, expected.Directories) {
			return fmt.Errorf("world %q changed since export planning", expected.Name)
		}
		if current[n].Running {
			return worldInUse(expected.Name)
		}
	}
	// Entry checks catch changed files. Directory metadata catches new files
	// without another recursive walk of all regions and player data.
	for _, entry := range plan.worldDirs {
		if err := ctx.Err(); err != nil {
			return err
		}
		info, err := os.Lstat(entry.source)
		if err != nil || !os.SameFile(entry.info, info) || !entry.info.ModTime().Equal(info.ModTime()) {
			return fmt.Errorf("world directory %q changed since export planning", entry.path)
		}
	}
	return nil
}
