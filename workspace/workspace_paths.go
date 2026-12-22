package workspace

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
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
	name, err := serverLevelName(root)
	if err != nil {
		return ""
	}
	if _, err := worldDirectory(root, name); err != nil {
		return ""
	}
	return filepath.Join(ws.ServerDir, filepath.FromSlash(name))
}

// LevelName returns the server-relative save path from server.properties.
// Minecraft defaults to world when the key is absent. An explicit empty
// value would select the whole server directory and is unsafe.
func LevelName(data []byte) (string, error) {
	name, err := parseLevelName(data)
	if err != nil {
		return "", err
	}
	return validateLevelName(name)
}

func parseLevelName(data []byte) (string, error) {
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

func validateLevelName(name string) (string, error) {
	if !validWorldName(name) {
		return "", errors.New("unsafe level-name in server.properties: expected a server-relative save directory")
	}
	return name, nil
}

func validWorldName(name string) bool {
	return name != "." && fs.ValidPath(name) && filepath.IsLocal(filepath.FromSlash(name)) &&
		!strings.ContainsAny(name, `\:`) && strings.IndexFunc(name, unicode.IsControl) < 0 &&
		strings.TrimSpace(name) == name
}

func serverLevelName(root *os.Root) (string, error) {
	const file = "server.properties"
	exists, err := worldFile(root, file)
	if err != nil {
		return "", err
	}
	if !exists {
		return "world", nil
	}
	f, err := root.Open(file)
	if err != nil {
		return "", err
	}
	defer f.Close()
	name, err := readLevelName(f)
	if err != nil {
		return "", err
	}
	return validateLevelName(name)
}

func readLevelName(f io.Reader) (string, error) {
	const limit = 1 << 20
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return "", err
	}
	if len(data) > limit {
		return "", errors.New("server.properties exceeds 1 MiB")
	}
	return parseLevelName(data)
}
