package workspace

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	versionpkg "github.com/mclucy/lucy/version"
	"go.yaml.in/yaml/v4"
)

const (
	mcdrConfigFileName      = "config.yml"
	mcdrVersionProbeTimeout = 10 * time.Second
)

// MCDREnv describes an MCDR wrapper around a server directory. A nil value
// means the anchor is not MCDR-managed.
type MCDREnv struct {
	Version versionpkg.Version `json:"version"`
	Config  *MCDRConfig        `json:"config,omitempty"`
}

// MCDRConfig is the subset of an MCDR config.yml file that Lucy consumes.
// Unknown keys stay ignored so an MCDR upgrade does not break observation.
type MCDRConfig struct {
	WorkingDirectory  string   `yaml:"working_directory"`
	PluginDirectories []string `yaml:"plugin_directories"`
}

func loadMCDRConfig[T any](path string, target *T) error {
	file, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("cannot open %s: %w", path, err)
	}
	defer file.Close()
	loader, err := yaml.NewLoader(file)
	if err != nil {
		return fmt.Errorf("cannot decode %s: %w", path, err)
	}
	if err := loader.Load(target); err != nil {
		return fmt.Errorf("cannot decode %s: %w", path, err)
	}
	return nil
}

func readMCDRConfig(path string) (*MCDRConfig, error) {
	config := &MCDRConfig{}
	if err := loadMCDRConfig(path, config); err != nil {
		return nil, err
	}
	return config, nil
}

// ServerDirectory returns the directory that holds the server at anchor. Only
// MCDR moves the server away from the anchor, and it uses its configured
// working directory. A missing or unreadable configuration leaves the anchor.
func ServerDirectory(anchor string) string {
	return readMCDRWorkingDirectory(anchor)
}

// readMCDRWorkingDirectory resolves the server directory of an MCDR anchor
// while decoding only working_directory. Activity checks must stay tolerant of
// unrelated malformed configuration fields.
func readMCDRWorkingDirectory(anchor string) string {
	var config struct {
		WorkingDirectory string `yaml:"working_directory"`
	}
	if loadMCDRConfig(
		filepath.Join(anchor, mcdrConfigFileName),
		&config,
	) != nil {
		return anchor
	}
	return resolveMCDRWorkingDirectory(anchor, config.WorkingDirectory)
}

func (c *MCDRConfig) workingDirectory(anchor string) string {
	if c == nil {
		return anchor
	}
	return resolveMCDRWorkingDirectory(anchor, c.WorkingDirectory)
}

// resolveMCDRWorkingDirectory resolves a configured working directory against
// the MCDR anchor.
func resolveMCDRWorkingDirectory(anchor, workingDirectory string) string {
	switch {
	case workingDirectory == "":
		return anchor
	case filepath.IsAbs(workingDirectory):
		return workingDirectory
	}
	return filepath.Join(anchor, workingDirectory)
}

// detectMCDRWrapper detects an MCDR managed directory and returns the MCDR
// version-detection warnings. The marker is the config.yml file. The version
// comes from the mcdreforged command on PATH. Relative plugin directories
// resolve against dir.
func detectMCDRWrapper(ctx context.Context, dir string) (*MCDREnv, []error) {
	configPath := filepath.Join(dir, mcdrConfigFileName)
	if _, err := os.Stat(configPath); os.IsNotExist(err) {
		return nil, nil
	}
	config, err := readMCDRConfig(configPath)
	if err != nil {
		return nil, []error{err}
	}
	for i, pluginDir := range config.PluginDirectories {
		if !filepath.IsAbs(pluginDir) {
			config.PluginDirectories[i] = filepath.Join(dir, pluginDir)
		}
	}
	detected := versionpkg.Unknown
	probeCtx, cancel := context.WithTimeout(ctx, mcdrVersionProbeTimeout)
	defer cancel()
	if output, err := exec.CommandContext(probeCtx, "mcdreforged", "--version").Output(); err == nil {
		// An unparsable reply leaves the version unknown, which the observation
		// already records. No user action can change it.
		if fields := strings.Fields(string(output)); len(fields) > 1 {
			detected = versionpkg.Version(fields[1])
		}
	}
	return &MCDREnv{Version: detected, Config: config}, nil
}
