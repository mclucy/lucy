package install

import (
	"bytes"
	"os"
	"path/filepath"

	"github.com/mclucy/lucy/bootstrap"
	"github.com/mclucy/lucy/document"
	"go.yaml.in/yaml/v4"
)

const mcdrWrapperLauncher = "#!/bin/sh\ncd -- \"$(dirname -- \"$0\")\"\nexec mcdreforged \"$@\"\n"

func writeMCDRWrapper(base string, d *document.Lock) error {
	m := d.MCDR
	wrapper := filepath.Join(base, m.Directory)
	if err := os.MkdirAll(wrapper, 0o755); err != nil {
		return err
	}
	launch := bootstrap.LaunchFor(d.Server.Bootstrap)
	relativeServer, err := filepath.Rel(m.Directory, d.Server.Directory)
	if err != nil {
		return err
	}
	// MCDReforged parses the server log stream through a handler that
	// matches the launcher, so the method selects the parser.
	config := map[string]any{
		"working_directory": filepath.ToSlash(relativeServer),
		"start_command":     launch.Command,
		"handler":           launch.Handler,
	}
	data, err := yaml.Dump(config)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(wrapper, "config.yml"), data, 0o644); err != nil {
		return err
	}
	return os.WriteFile(
		filepath.Join(wrapper, "run-mcdr.sh"),
		[]byte(mcdrWrapperLauncher),
		0o755,
	)
}

// mcdrWrapperCurrent reports whether the workspace wrapper already matches
// the launcher and seed the current lock would stage.
func mcdrWrapperCurrent(root string, d *document.Lock) bool {
	if d == nil || d.MCDR == nil {
		return true
	}
	directory := filepath.Join(root, filepath.FromSlash(d.MCDR.Directory))
	configInfo, err := os.Stat(filepath.Join(directory, "config.yml"))
	if err != nil || !configInfo.Mode().IsRegular() {
		return false
	}
	installed, err := os.ReadFile(filepath.Join(directory, "run-mcdr.sh"))
	if err != nil {
		return false
	}
	return bytes.Equal(installed, []byte(mcdrWrapperLauncher))
}
