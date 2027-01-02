// Package app assembles Lucy's machine-scoped services without the CLI. One App
// serves one machine: its network cache, artifact store, server registry,
// upstream router, and managed Java runtimes are shared by every workspace a
// consumer operates on. Operations receive their workspace root explicitly.
package app

import (
	"errors"
	"net/http"
	"path/filepath"
	"sync"

	"github.com/mclucy/lucy/artifactstore"
	"github.com/mclucy/lucy/cache"
	"github.com/mclucy/lucy/config"
	"github.com/mclucy/lucy/filetrack"
	"github.com/mclucy/lucy/install"
	"github.com/mclucy/lucy/javainstall"
	"github.com/mclucy/lucy/linkmode"
	"github.com/mclucy/lucy/log"
	"github.com/mclucy/lucy/operation"
	"github.com/mclucy/lucy/script"
	"github.com/mclucy/lucy/serverregistry"
	"github.com/mclucy/lucy/upstream/routing"
)

// App is one assembled machine scope. Its exported services are read-only
// after construction; consumers call them directly.
type App struct {
	// Paths are the resolved machine roots this App owns.
	Paths Paths
	// SettingsPath is the global configuration file. It is empty when the
	// configuration directory could not be resolved.
	SettingsPath string
	// SettingsError reports why the global configuration file is unavailable.
	// It is data, not a construction failure: workspace settings still work.
	SettingsError error

	// LinkMode is the effective artifact deployment mode.
	LinkMode linkmode.Mode
	// GitHubProxy is the effective GitHub release download prefix.
	GitHubProxy string
	// CurseForgeKey is the effective CurseForge API key.
	CurseForgeKey string

	// Network fetches and caches upstream responses.
	Network *cache.Client
	// Router answers upstream metadata requests.
	Router *routing.Router
	// Files tracks and restores files in a workspace.
	Files *filetrack.Service
	// Registry resolves and records registered server workspaces.
	Registry *serverregistry.Registry
	// Operations runs workspace operations through the configured installer.
	Operations *operation.Service
	// Scripts plans workspace scripts and server launches without executing them.
	Scripts *script.Service
	// JavaHost plans and executes Java installations.
	JavaHost *javainstall.Host

	logger         *log.Logger
	httpClient     *http.Client
	ownsHTTPClient bool

	artifactsMu sync.Mutex
	artifacts   *artifactstore.Store
	closed      bool
	closeOnce   sync.Once
	closeErr    error
}

// New assembles one machine scope. It performs no filesystem mutation and no
// network I/O: the artifact store opens on first use and the network cache
// opens its store on first request. A nil HTTPClient creates one owned by the
// App; Close closes only what the App created.
func New(options Options) (*App, error) {
	paths, err := options.Paths.Resolve()
	if err != nil {
		return nil, err
	}
	httpClient := options.HTTPClient
	ownsHTTPClient := false
	if httpClient == nil {
		transport, ok := http.DefaultTransport.(*http.Transport)
		if !ok {
			transport = &http.Transport{Proxy: http.ProxyFromEnvironment}
		}
		httpClient = &http.Client{Transport: transport.Clone()}
		ownsHTTPClient = true
	}
	settingsPath, settingsErr := paths.GlobalSettingsPath()
	linkMode := options.LinkMode
	if linkMode == "" {
		linkMode = linkmode.Clone
	}
	network := cache.New(paths.Cache, cache.DefaultCacheConfig(), httpClient, options.Logger)
	router := routing.New(network, options.Logger, options.CurseForgeKey)
	files := filetrack.NewService(httpClient, options.Logger)
	registry := serverregistry.NewAt(paths.Data)
	machine := &App{
		Paths:          paths,
		SettingsPath:   settingsPath,
		SettingsError:  settingsErr,
		LinkMode:       linkMode,
		GitHubProxy:    options.GitHubProxy,
		CurseForgeKey:  options.CurseForgeKey,
		Network:        network,
		Router:         router,
		Files:          files,
		Registry:       registry,
		logger:         options.Logger,
		httpClient:     httpClient,
		ownsHTTPClient: ownsHTTPClient,
	}
	installer := install.NewService(install.Dependencies{
		Source:      router,
		Network:     network,
		Tracker:     files,
		Python:      install.NewPythonHost(),
		Registry:    registry,
		Logger:      options.Logger,
		GitHubProxy: options.GitHubProxy,
		Link:        linkMode,
		Artifacts:   machine.ArtifactStore,
		Settings:    machine.Settings,
		JavaRoots:   []string{filepath.Join(paths.Data, "java")},
	})
	machine.Operations = operation.NewService(installer, router, registry, options.Logger)
	machine.Scripts = script.NewService(installer.CheckJava)
	machine.JavaHost = javainstall.NewHost(network, options.Logger, filepath.Join(paths.Data, "java"))
	return machine, nil
}

// ArtifactStore returns the artifact store shared by every operation. It opens
// the store on first use and returns the same store afterwards. A failed open
// leaves the App usable, so a later call retries; after Close it reports the
// App as closed.
func (a *App) ArtifactStore() (*artifactstore.Store, error) {
	a.artifactsMu.Lock()
	defer a.artifactsMu.Unlock()
	if a.artifacts != nil {
		return a.artifacts, nil
	}
	if a.closed {
		return nil, errors.New("app is closed")
	}
	store, err := artifactstore.OpenAt(
		filepath.Join(a.Paths.Data, artifactstore.DirectoryName),
	)
	if err != nil {
		return nil, err
	}
	a.artifacts = store
	return store, nil
}

// Settings opens the workspace-scoped settings that layer over this App's
// global configuration. Each call observes the files as they are then.
func (a *App) Settings(root string) (*config.Service, error) {
	return config.Open(root, a.SettingsPath, a.logger)
}

// Close releases the network cache, the artifact store when it was opened, and
// an owned HTTP client. It is idempotent.
func (a *App) Close() error {
	a.closeOnce.Do(func() {
		var failures []error
		if a.Network != nil {
			failures = append(failures, a.Network.Close())
		}
		a.artifactsMu.Lock()
		a.closed = true
		store := a.artifacts
		a.artifacts = nil
		a.artifactsMu.Unlock()
		if store != nil {
			failures = append(failures, store.Close())
		}
		if a.ownsHTTPClient {
			a.httpClient.CloseIdleConnections()
		}
		a.closeErr = errors.Join(failures...)
	})
	return a.closeErr
}
