package workspace

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"

	"go.yaml.in/yaml/v4"
)

// WorldContainer returns settings.world-container from bukkit.yml, or "." for
// the server directory. The configured path is not cleaned or confined.
func WorldContainer(data []byte) (string, error) {
	if len(data) == 0 {
		return ".", nil
	}
	var config struct {
		Settings struct {
			Container string `yaml:"world-container"`
		} `yaml:"settings"`
	}
	loader, err := yaml.NewLoader(bytes.NewReader(data))
	if err != nil {
		return "", fmt.Errorf("parse bukkit.yml: %w", err)
	}
	if err := loader.Load(&config); errors.Is(err, io.EOF) {
		return ".", nil
	} else if err != nil {
		return "", fmt.Errorf("parse bukkit.yml: %w", err)
	}
	if err := loader.Load(&struct{}{}); !errors.Is(err, io.EOF) {
		return "", errors.New("expected a single YAML document in bukkit.yml")
	}
	if config.Settings.Container == "" {
		return ".", nil
	}
	return config.Settings.Container, nil
}

func readWorldContainer(server string) (string, error) {
	data, err := liveWorldConfig(server, "bukkit.yml")
	if err != nil {
		return "", err
	}
	return WorldContainer(data)
}

// StrictWorldContainer returns the server-relative save directory and rejects
// parent steps, symlinks and paths outside the server root.
func StrictWorldContainer(root *os.Root) (string, error) {
	data, err := strictWorldConfig(root, "bukkit.yml")
	if err != nil {
		return "", err
	}
	container, err := WorldContainer(data)
	if err != nil {
		return "", err
	}
	// Cleaning a parent step could hide a symlink that changes its meaning.
	for component := range strings.SplitSeq(container, "/") {
		if component == ".." {
			return "", fmt.Errorf("unsafe world-container in bukkit.yml: %q", container)
		}
	}
	dir := path.Clean(container)
	if dir == "." {
		return dir, nil
	}
	if !validWorldName(dir) {
		return "", fmt.Errorf("unsafe world-container in bukkit.yml: %q", container)
	}
	if _, err := worldDirectory(root, dir); err != nil {
		return "", err
	}
	return dir, nil
}
