// Package workspaceguard enforces runtime inactivity before recovery or
// mutation rewrites workspace state.
package workspaceguard

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/internal/workspacewrite"
	"github.com/mclucy/lucy/workspace"
	"go.yaml.in/yaml/v4"
)

// CheckInactive includes both declared runtime locations before replay can
// replace state. Callers name the operation that needs the pause so the error
// tells the user which command the server must stop for.
func CheckInactive(root string, during string) error {
	directories := map[string]bool{root: true}
	for _, name := range []string{document.ManifestFilename, document.LockFilename} {
		if err := workspacewrite.SafePath(root, name); err != nil {
			return err
		}
		data, err := os.ReadFile(filepath.Join(root, name))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		var state struct {
			Server struct {
				Directory string `yaml:"directory"`
			} `yaml:"server"`
		}
		if err := yaml.Load(data, &state); err != nil {
			return err
		}
		if state.Server.Directory == "" {
			continue
		}
		directory := filepath.FromSlash(state.Server.Directory)
		if err := workspacewrite.SafePath(root, directory); err != nil {
			return err
		}
		directories[filepath.Join(root, directory)] = true
	}
	for directory := range directories {
		held, err := workspace.CheckRunningAt(directory)
		if err != nil {
			return fmt.Errorf("cannot confirm server inactivity before %s: %w", during, err)
		}
		if held != "" {
			return fmt.Errorf("stop the running Minecraft server before %s: world %q is in use", during, held)
		}
	}
	return nil
}
