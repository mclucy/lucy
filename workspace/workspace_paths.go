package workspace

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/mclucy/lucy/internal/javaproperties"
	"github.com/mclucy/lucy/workspace/discovery"
)

// PackageDirs lists the directories that hold content packages for this
// observation. Loader runtimes use mods/. Bukkit family servers use
// plugins/. The list is empty when no runtime was identified.
func (ws *Workspace) PackageDirs() []string {
	if ws == nil {
		return nil
	}
	return packageSearchPaths(ws.Runtime(), ws.ServerDir)
}

// packageSearchPaths maps full-support ecosystem offers onto conventional
// directory names. Duplicate names appear once, in offer order.
func packageSearchPaths(
	selection *discovery.Selected,
	root string,
) []string {
	if selection == nil || !selection.IsValid() {
		return nil
	}

	var paths []string
	for _, offer := range selectionServedEcosystems(selection) {
		if offer.Compatibility != CompatFull {
			continue
		}

		folder := offer.Ecosystem.PackageDirectory()
		if folder == "" {
			continue
		}
		path := filepath.Join(root, folder)

		duplicate := slices.Contains(paths, path)
		if !duplicate {
			paths = append(paths, path)
		}
	}
	return paths
}

// SaveDir returns the configured primary save location, even before generation.
// An unsafe or unreadable location has no usable path.
func (ws *Workspace) SaveDir() string {
	if ws == nil || ws.ServerDir == "" {
		return ""
	}
	root, err := openWorldRoot(ws.ServerDir)
	if err != nil {
		return ""
	}
	defer root.Close()
	container, err := strictWorldContainer(root)
	if err != nil {
		return ""
	}
	name, err := serverLevelName(root)
	if err != nil {
		return ""
	}
	dir := path.Join(container, name)
	if _, err := worldDirectory(root, dir); err != nil {
		return ""
	}
	return filepath.Join(ws.ServerDir, filepath.FromSlash(dir))
}

// LevelName returns the container-relative save path from server.properties.
// Minecraft defaults to world when the key is absent. An explicit empty
// value would select the entire world container and is unsafe.
func LevelName(data []byte) (string, error) {
	name, err := parseLevelName(data)
	if err != nil {
		return "", err
	}
	if !validWorldName(name) {
		return "", errors.New("unsafe level-name in server.properties: expected a relative save directory")
	}
	return name, nil
}

func parseLevelName(data []byte) (string, error) {
	if len(data) == 0 {
		return "world", nil
	}
	properties, err := javaproperties.Parse(string(data))
	if err != nil {
		return "", fmt.Errorf("parse server.properties: %w", err)
	}
	name, ok := properties["level-name"]
	if !ok {
		return "world", nil
	}
	return name, nil
}

func validWorldName(name string) bool {
	return name != "." && fs.ValidPath(name) && filepath.IsLocal(filepath.FromSlash(name)) &&
		!strings.ContainsAny(name, `\:`) && strings.IndexFunc(name, unicode.IsControl) < 0 &&
		strings.TrimSpace(name) == name
}

func serverLevelName(root *os.Root) (string, error) {
	data, err := strictWorldConfig(root, "server.properties")
	if err != nil {
		return "", err
	}
	return LevelName(data)
}

func strictWorldConfig(root *os.Root, name string) ([]byte, error) {
	exists, err := worldFile(root, name)
	if err != nil || !exists {
		return nil, err
	}
	return readWorldConfig(root.Open(name))
}

// Activity follows configuration symlinks like the server, unlike export.
func liveWorldConfig(server, name string) ([]byte, error) {
	file := filepath.Join(server, name)
	info, err := os.Stat(file)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", file)
	}
	return readWorldConfig(os.Open(file))
}

func readWorldConfig(f *os.File, err error) ([]byte, error) {
	if err != nil {
		return nil, err
	}
	defer f.Close()
	const limit = 1 << 20
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if len(data) > limit {
		return nil, fmt.Errorf("%s exceeds 1 MiB", filepath.Base(f.Name()))
	}
	return data, nil
}
