package script

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/mclucy/lucy/bootstrap"
	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/internal/workspacewrite"
	"github.com/mclucy/lucy/workspace/discovery"
)

func installedLaunch(dir string, locked *document.LockedServer, launch bootstrap.Launch) (bootstrap.Launch, []string) {
	// Forge argument paths identify the version even without an installer script or shim.
	if strings.HasSuffix(launch.File, "_args.txt") {
		if path := installedArgsFile(dir, launch.File); path != "" {
			version := filepath.Base(filepath.Dir(path))
			if version != filepath.Base(filepath.Dir(launch.File)) {
				return bootstrap.Launch{File: path}, launcherMismatch(fmt.Sprintf("%s %q", locked.Product, version), locked)
			}
			launch.File = path
			return launch, nil
		}
	}

	observed := discovery.Discover(dir)
	_ = observed.Select(discovery.DeclarationRequest{Expectation: discovery.Expectation{
		Product:     locked.Product,
		Minecraft:   locked.Minecraft,
		CoreVersion: locked.CoreVersion,
	}})
	if selected := observed.Selected(); selected != nil {
		if jar := launcherJar(dir, selected.Installation, launch.File); jar != "" {
			launch.File = jar
		}
		return launch, nil
	}
	missing, _ := observed.Selection.(discovery.MissingDeclaredSelection)
	var chosen *discovery.Installation
	var installedJar string
	for i := range missing.Installed {
		candidate := &missing.Installed[i]
		jar := launcherJar(dir, candidate, launch.File)
		if jar == "" || chosen != nil && candidate.Identity.Product() != locked.Product && jar != launch.File {
			continue
		}
		chosen, installedJar = candidate, jar
		if jar == launch.File {
			break
		}
	}
	if chosen == nil {
		return launch, nil
	}
	launch.File = installedJar
	primary := chosen.Identity.PrimaryRef()
	installed := fmt.Sprintf("%s %s (Minecraft %s)", primary.Name, primary.Version, chosen.Identity.MinecraftVersion())
	return launch, launcherMismatch(installed, locked)
}

func launcherJar(dir string, installation *discovery.Installation, preferred string) string {
	var jar string
	for entry := range installation.EntryPoints() {
		name := filepath.Base(entry.Path)
		if filepath.Dir(entry.Path) != dir || !strings.EqualFold(filepath.Ext(name), ".jar") || strings.HasSuffix(name, "-shim.jar") {
			continue
		}
		if name == preferred {
			return name
		}
		jar = name
	}
	return jar
}

func installedArgsFile(dir, expected string) string {
	find := func(versionDir string) string {
		path := filepath.Join(versionDir, filepath.Base(expected))
		if launchFile(dir, path) == nil {
			return filepath.ToSlash(path)
		}
		if filepath.Base(expected) == "win_args.txt" {
			path = filepath.Join(versionDir, "unix_args.txt")
			if launchFile(dir, path) == nil {
				return filepath.ToSlash(path)
			}
		}
		return ""
	}
	if path := find(filepath.Dir(expected)); path != "" {
		return path
	}
	parent := filepath.Dir(filepath.Dir(expected))
	if workspacewrite.SafePath(dir, parent) != nil {
		return ""
	}
	entries, _ := os.ReadDir(filepath.Join(dir, parent))
	for _, entry := range entries {
		if entry.IsDir() {
			if path := find(filepath.Join(parent, entry.Name())); path != "" {
				return path
			}
		}
	}
	return ""
}

func launcherMismatch(installed string, locked *document.LockedServer) []string {
	return []string{fmt.Sprintf(
		"installed launcher: %s; locked: %s %s (Minecraft %s); run `lucy install` to match the lock",
		installed, locked.Product, locked.CoreVersion, locked.Minecraft,
	)}
}
