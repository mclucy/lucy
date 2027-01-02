package install

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/mclucy/lucy/bootstrap"
	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/internal/workspacewrite"
	"go.yaml.in/yaml/v4"
)

const mcdrWrapperLauncher = "#!/bin/sh\ncd -- \"$(dirname -- \"$0\")\"\nexec mcdreforged \"$@\"\n"

// MCDReforged before 2.13 requires a permission file and has no --auto-init.
const mcdrPermissions = `default_level: user
owner:
admin:
helper:
user:
guest:
`

func mcdrLaunch(d *document.Lock) (bootstrap.Launch, error) {
	launch := bootstrap.LaunchFor(d.Server)
	if launch.File == "" {
		return launch, fmt.Errorf(
			"cannot generate MCDR start command for %s %q",
			d.Server.Product, d.Server.CoreVersion,
		)
	}
	return launch, nil
}

func writeMCDRWrapper(base string, d *document.Lock) error {
	launch, err := mcdrLaunch(d)
	if err != nil {
		return err
	}
	m := d.MCDR
	wrapper := filepath.Join(base, m.Directory)
	if err := os.MkdirAll(wrapper, 0o755); err != nil {
		return err
	}
	relativeServer, err := filepath.Rel(m.Directory, d.Server.Directory)
	if err != nil {
		return err
	}
	// MCDReforged parses the server log stream through a handler that
	// matches the launcher, so the method selects the parser.
	config := map[string]any{
		"working_directory": filepath.ToSlash(relativeServer),
		"start_command":     launch.Command(),
		"handler":           launch.Handler,
	}
	data, err := yaml.Dump(config, yaml.WithLineWidth(-1))
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(wrapper, "config.yml"), data, 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(wrapper, "permission.yml"), []byte(mcdrPermissions), 0o644); err != nil {
		return err
	}
	return os.WriteFile(
		filepath.Join(wrapper, "run-mcdr.sh"),
		[]byte(mcdrWrapperLauncher),
		0o755,
	)
}

// Capture the seed before staging so a concurrent edit or mode change fails
// the same publication checks as a change to a workspace document.
func planMCDRConfigUpdate(root string, d *document.Lock) (*fileWrite, error) {
	if d.MCDR == nil {
		return nil, nil
	}
	launch, err := mcdrLaunch(d)
	if err != nil {
		return nil, err
	}
	name := cleanWorkspacePath(filepath.Join(d.MCDR.Directory, "config.yml"))
	for _, file := range d.Files {
		if strings.EqualFold(file.Path, name) {
			return nil, nil
		}
	}
	files, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	seed, err := captureWorkspaceDocument(files, root, name)
	if err := errors.Join(err, files.Close()); err != nil {
		return nil, err
	}
	if seed.image == nil {
		return nil, nil
	}

	var config yaml.Node
	if err := yaml.Load(seed.raw, &config); err != nil {
		// Unrecognized YAML belongs to the user, just like a custom command.
		return nil, nil
	}
	command := mcdrStartCommand(&config)
	expected := launch.Command()
	if command == nil || command.Value == expected {
		return nil, nil
	}
	if !bootstrap.IsDefaultLaunchCommand(command.Value) {
		return nil, nil
	}
	command.Value = expected
	data, err := yaml.Dump(&config, yaml.WithLineWidth(-1))
	if err != nil {
		return nil, fmt.Errorf("encode %s: %w", name, err)
	}
	return &fileWrite{
		path:  name,
		data:  data,
		base:  seed.image,
		after: workspacewrite.InstallBytesImage(data, os.FileMode(seed.image.Mode)),
	}, nil
}

// Only a single, direct string is safe to replace. Editing an anchor could
// also change the value of another setting.
func mcdrStartCommand(config *yaml.Node) *yaml.Node {
	if len(config.Content) != 1 || config.Content[0].Kind != yaml.MappingNode {
		return nil
	}
	fields := config.Content[0].Content
	var command *yaml.Node
	for i := 0; i < len(fields); i += 2 {
		key := fields[i]
		if key.Kind != yaml.ScalarNode || key.Value != "start_command" {
			continue
		}
		if command != nil {
			return nil
		}
		command = fields[i+1]
		isString := command.Kind == yaml.ScalarNode && command.Tag == "!!str"
		if !isString || command.Anchor != "" {
			return nil
		}
	}
	return command
}

// mcdrWrapperCurrent reports whether the workspace wrapper already matches
// the launcher and has both user-owned seeds.
func mcdrWrapperCurrent(root string, d *document.Lock) bool {
	if d == nil || d.MCDR == nil {
		return true
	}
	directory := filepath.Join(root, filepath.FromSlash(d.MCDR.Directory))
	for _, name := range []string{"config.yml", "permission.yml"} {
		info, err := os.Stat(filepath.Join(directory, name))
		if err != nil || !info.Mode().IsRegular() {
			return false
		}
	}
	installed, err := os.ReadFile(filepath.Join(directory, "run-mcdr.sh"))
	if err != nil {
		return false
	}
	return bytes.Equal(installed, []byte(mcdrWrapperLauncher))
}
