package operation

import (
	"context"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/mclucy/lucy/internal/workspacewrite"
	"github.com/mclucy/lucy/workspace"
)

// A broad file selection must not opt in to world data.
func (i *exportInventory) selectWorlds(ctx context.Context) error {
	selector := i.opts.World
	dir := i.lock.Server.Directory
	if err := workspacewrite.SafePath(i.plan.root, dir); err != nil {
		return err
	}
	i.plan.serverDir = filepath.Join(i.plan.root, filepath.FromSlash(dir))
	worlds, warnings, err := workspace.DiscoverWorlds(ctx, i.plan.serverDir)
	if err != nil || len(warnings) > 0 {
		if selector != "" || len(i.opts.Include) != 0 || len(i.lock.Files) != 0 || ctx.Err() != nil {
			return errors.Join(err, errors.Join(warnings...))
		}
		if err != nil {
			i.plan.Warnings = append(i.plan.Warnings, err.Error())
		}
		i.plan.Warnings = append(i.plan.Warnings, warningStrings(warnings)...)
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
		} else {
			i.plan.OmittedWorlds = append(i.plan.OmittedWorlds, world.Name)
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
			if exportMatches(i.opts.Exclude, name, i.plan.excluded) ||
				exportMatches(i.opts.Exclude, path.Join(name, "level.dat"), i.plan.excluded) {
				return fmt.Errorf("cannot exclude the selected world directory %q or its level.dat", name)
			}
		}
	}
	if selector != "" && len(i.plan.worlds) == 0 {
		if len(worlds) == 0 {
			return errors.New("no world found; generate one on the server or export without --world")
		}
		return fmt.Errorf("world %q not found; available worlds: %s", selector, strings.Join(i.plan.OmittedWorlds, ", "))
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
// Generate only the settings needed to find the save, never unselected config.
func (i *exportInventory) preserveLevelName() error {
	if len(i.plan.worlds) == 0 {
		return nil
	}
	first := i.plan.worlds[0]
	container := path.Clean(strings.TrimSuffix(first.Directories[0], first.Name))
	primary := first.Name
	for _, world := range i.plan.worlds {
		marker := path.Join(i.lock.Server.Directory, world.Directories[0], "level.dat")
		if !i.paths[strings.ToLower(marker)] {
			return fmt.Errorf("missing %q in selected world; check the server directory and exclusions", marker)
		}
		if world.Primary {
			primary = world.Name
		}
	}
	properties := path.Join(i.lock.Server.Directory, "server.properties")
	bukkit := path.Join(i.lock.Server.Directory, "bukkit.yml")
	var hasProperties, hasBukkit bool
	for n := range i.plan.entries {
		entry := &i.plan.entries[n]
		rel := entry.path
		switch {
		case strings.EqualFold(rel, properties):
			if rel != properties {
				return fmt.Errorf("export path %q conflicts with %q", rel, properties)
			}
			hasProperties = true
		case strings.EqualFold(rel, bukkit):
			if rel != bukkit {
				return fmt.Errorf("export path %q conflicts with %q", rel, bukkit)
			}
			hasBukkit = true
		default:
			continue
		}
		if entry.size() > 1<<20 {
			return fmt.Errorf("%s exceeds 1 MiB", rel)
		}
		data, err := entry.readSettings(i.root)
		if err != nil {
			return fmt.Errorf("read exported %s: %w", rel, err)
		}
		key, want, parse := "level-name", primary, workspace.LevelName
		if rel == bukkit {
			key, want, parse = "settings.world-container", container, workspace.WorldContainer
		}
		got, err := parse(data)
		if err != nil {
			return fmt.Errorf("read exported %s: %w", rel, err)
		}
		if rel == bukkit {
			if strings.Contains("/"+got+"/", "/../") {
				return fmt.Errorf("unsafe world-container in %s: %q", rel, got)
			}
			got = path.Clean(got)
		}
		if got != want {
			return fmt.Errorf(
				"%s must set %s to %q for the selected world; use --replace or --exclude for this file",
				rel, key, want,
			)
		}
	}
	if !hasProperties && primary != "world" {
		if err := i.addWorldConfig(properties, []byte("level-name="+primary+"\n")); err != nil {
			return err
		}
	}
	if !hasBukkit && container != "." {
		return i.addWorldConfig(bukkit, fmt.Appendf(nil, "settings:\n  world-container: %q\n", container))
	}
	return nil
}

func (i *exportInventory) addWorldConfig(name string, data []byte) error {
	if err := i.paths.add(name); err != nil {
		return err
	}
	i.plan.entries = append(i.plan.entries, exportEntry{path: name, data: data})
	return nil
}

func checkExportWorlds(ctx context.Context, plan *ExportPlan) error {
	if len(plan.worlds) == 0 {
		return nil
	}
	current, warnings, err := workspace.DiscoverWorlds(ctx, plan.serverDir)
	if len(warnings) != 0 {
		return errors.Join(warnings...)
	}
	if err != nil {
		return err
	}
	for _, world := range current {
		if world.Running && slices.Contains(plan.Worlds, world.Name) {
			return worldInUse(world.Name)
		}
	}
	return nil
}
