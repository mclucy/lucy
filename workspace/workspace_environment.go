package workspace

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	versionpkg "github.com/mclucy/lucy/version"
)

const (
	mcdrConfigFileName      = "config.yml"
	mcdrVersionProbeTimeout = 10 * time.Second
)

// detectWrappers reads the MCDR wrapper of a server directory and the
// recoverable warnings seen while reading it. A nil result means no MCDR.
func detectWrappers(ctx context.Context, dir string) (*MCDREnv, []error) {
	return detectMCDRWrapper(ctx, dir)
}

// detectMCDRWrapper detects an MCDR managed directory and returns the MCDR
// version-detection warnings. The marker is the config.yml file. It records
// the wrapper version. The version comes from the mcdreforged command on
// PATH. Relative plugin directories resolve against dir.
//
// MCDR changes the server directory, so later consumers will not depend on
// pwd. Warnings are diagnostics for CLI presentation; the wrapper detection
// itself only logs them.
func detectMCDRWrapper(ctx context.Context, dir string) (*MCDREnv, []error) {
	var warnings []error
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

	version := versionpkg.Unknown
	probeCtx, cancel := context.WithTimeout(ctx, mcdrVersionProbeTimeout)
	defer cancel()
	if output, err := exec.CommandContext(
		probeCtx,
		"mcdreforged",
		"--version",
	).Output(); err == nil {
		// An unparsable reply leaves the version unknown, which the
		// observation already records. No user action can change it.
		if fields := strings.Fields(string(output)); len(fields) > 1 {
			version = versionpkg.Version(fields[1])
		}
	}

	return &MCDREnv{Version: version, Config: config}, warnings
}
