// Package config manages machine-local global and workspace configuration.
package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/log"
)

const WorkspaceFilename = ".lucy/config.yaml"

type Scope uint8

const (
	WorkspaceScope Scope = iota
	GlobalScope
)

// layer is one configuration file, loaded once when the service opens.
type layer struct {
	path    string
	values  *Values
	exists  bool
	pathErr error
	readErr error
}

// Service holds the effective configuration loaded when it opened. Reads use
// that view; a successful write replaces the loaded layer in memory.
type Service struct {
	root            string
	logger          *log.Logger
	global          layer
	workspace       layer
	effective       *Values
	globalEffective *Values
}

type WriteResult struct {
	Path    string `json:"path"`
	Created bool   `json:"created"`
}

// Open builds the service from explicit configuration paths. An empty global
// path disables the global scope, so workspace settings and Java selection
// still work without a user configuration directory.
func Open(workspaceRoot, globalPath string, logger *log.Logger) (*Service, error) {
	absolute, err := filepath.Abs(workspaceRoot)
	if err != nil {
		return nil, fmt.Errorf("resolve workspace directory: %w", err)
	}
	service := &Service{root: absolute, logger: logger}
	if globalPath == "" {
		service.global = layer{
			values:  &Values{},
			pathErr: errors.New("global configuration path is unavailable"),
		}
	} else {
		service.global = loadLayer(globalPath)
	}
	service.workspace = loadLayer(filepath.Join(absolute, filepath.FromSlash(WorkspaceFilename)))
	service.refresh()
	return service, nil
}

// New opens configuration at the default user and workspace paths. An
// unavailable user directory does not disable workspace settings.
func New(root string, logger *log.Logger) (*Service, error) {
	directory, err := os.UserConfigDir()
	if err != nil {
		return Open(root, "", logger)
	}
	return Open(root, filepath.Join(directory, "lucy", "config.yaml"), logger)
}

func loadLayer(path string) layer {
	values, err := configFile(path).Read()
	switch {
	case err == nil:
		return layer{path: path, values: values, exists: true}
	case errors.Is(err, os.ErrNotExist):
		return layer{path: path, values: &Values{}}
	default:
		return layer{
			path:    path,
			values:  &Values{},
			readErr: fmt.Errorf("read config %s: %w", path, err),
		}
	}
}

func (s *Service) refresh() {
	s.effective = overlay(s.global.values, s.workspace.values)
	s.globalEffective = overlay(s.global.values, nil)
}

func (s *Service) remember(scope Scope, values *Values) {
	loaded := &s.workspace
	if scope == GlobalScope {
		loaded = &s.global
	}
	loaded.values = values
	loaded.exists = true
	loaded.readErr = nil
	s.refresh()
}

func configFile(path string) document.Service[Values] {
	return document.NewService(path, document.Codec[Values]{
		Decode: decodeValues,
		Encode: encodeValues,
		Merge:  mergeConfigBytes,
	}).WithMode(0o600)
}

func (s *Service) file(scope Scope) (document.Service[Values], error) {
	switch scope {
	case WorkspaceScope:
		return configFile(s.workspace.path), nil
	case GlobalScope:
		if s.global.pathErr != nil {
			return document.Service[Values]{}, s.global.pathErr
		}
		return configFile(s.global.path), nil
	}
	return document.Service[Values]{}, fmt.Errorf("unknown config scope")
}

// view returns the effective configuration of scope. A global view excludes
// workspace overrides.
func (s *Service) view(scope Scope) (*Values, error) {
	switch scope {
	case GlobalScope:
		if s.global.pathErr != nil {
			return nil, s.global.pathErr
		}
		if s.global.readErr != nil {
			return nil, s.global.readErr
		}
		if !s.global.exists {
			return nil, missingConfigError(s.global.path, scope)
		}
		return s.globalEffective, nil
	case WorkspaceScope:
		if s.workspace.readErr != nil {
			return nil, s.workspace.readErr
		}
		if !s.workspace.exists {
			return nil, missingConfigError(s.workspace.path, scope)
		}
		if s.global.pathErr == nil && s.global.readErr != nil {
			return nil, s.global.readErr
		}
		return s.effective, nil
	}
	return nil, fmt.Errorf("unknown config scope")
}

func missingConfigError(path string, scope Scope) error {
	command := "lucy config create"
	if scope == GlobalScope {
		command += " --global"
	}
	return fmt.Errorf(
		"config %s does not exist; run `%s` to create it: %w",
		path,
		command,
		os.ErrNotExist,
	)
}

func (s *Service) readable() error {
	if s.global.readErr != nil {
		return s.global.readErr
	}
	return s.workspace.readErr
}

func (s *Service) Get(key string, scope Scope) (any, error) {
	values, err := s.view(scope)
	if err != nil {
		return nil, err
	}
	values = copyValues(values)
	switch key {
	case "":
		return values, nil
	case "java":
		return values.Java, nil
	case "github":
		return values.GitHub, nil
	case "curseforge":
		return values.CurseForge, nil
	case "store":
		return values.Store, nil
	}
	item, ok := settingFor(key)
	if !ok {
		return nil, fmt.Errorf("unknown config key %q", key)
	}
	return item.value(values), nil
}

// Setting returns one effective string setting. Missing layers are empty, and
// a workspace value overrides a global one.
func (s *Service) Setting(key string) (string, error) {
	if err := s.readable(); err != nil {
		return "", err
	}
	item, ok := settingFor(key)
	if !ok {
		return "", fmt.Errorf("unknown config key %q", key)
	}
	return item.value(s.effective), nil
}

// GitHubProxy returns the configured prefix proxy for GitHub release
// downloads. An empty prefix downloads directly. A hand-edited value must be
// an absolute HTTP(S) URL so an invalid value fails as an error up front.
func (s *Service) GitHubProxy() (string, error) {
	value, err := s.Setting("github.proxy")
	if err != nil {
		return "", err
	}
	value = strings.TrimSpace(value)
	if err := validateProxyURL(value); err != nil {
		return "", err
	}
	return value, nil
}

// CurseForgeAPIKey returns the configured CurseForge API key. An empty key
// lets the provider use the key embedded in this build.
func (s *Service) CurseForgeAPIKey() (string, error) {
	return s.Setting("curseforge.api_key")
}

// JavaHome resolves the selected path against the directory of its source
// scope. Missing config files still allow automatic runtime selection.
func (s *Service) JavaHome() (home string, sourcePath string, err error) {
	if err := s.readable(); err != nil {
		return "", "", err
	}
	selected := s.effective.Java.Home
	if selected == nil || *selected == "" {
		return "", "", nil
	}
	base, source := filepath.Dir(s.global.path), s.global.path
	if s.workspace.values.Java.Home != nil {
		base, source = s.root, s.workspace.path
	}
	home = *selected
	if !filepath.IsAbs(home) {
		home = filepath.Join(base, home)
	}
	if info, statErr := os.Stat(home); statErr == nil && !info.IsDir() {
		home = filepath.Dir(filepath.Dir(home))
	}
	return filepath.Clean(home), source, nil
}
