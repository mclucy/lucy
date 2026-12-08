// Package workspace observes a Minecraft server directory (i.e., a workspace).
//
// The package collects the following information:
//
//   - the server runtime that runs in the directory
//   - the directories that hold content packages
//   - the content packages that are installed
//   - the running state of the server process
//
// Observe returns a Workspace pointer. A Workspace is one local observation:
// ServerDir, Wrappers, Discovery, Packages, UnidentifiedPackageFiles, and
// Warnings store the facts, and every other member is a method over them.
//
// Observation is local-only: the package reads the server directory and the
// installed artifacts, and never contacts upstream services. Resolving the
// upstream identity of a package is a separate step.
package workspace

import (
	"context"
	"errors"
	"path/filepath"

	"github.com/mclucy/lucy/artifact"
	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/document"
	versionpkg "github.com/mclucy/lucy/version"
	"github.com/mclucy/lucy/workspace/discovery"
)

const sessionLockName = "session.lock"

// Workspace is one consistent observation of a server directory.
type Workspace struct {
	// ServerDir is the server directory that the observation describes.
	// If MCDR manages the anchor, then ServerDir is the MCDR working
	// directory.
	ServerDir string   `json:"root"`
	Wrappers  *MCDREnv `json:"wrappers"`

	// Warnings records the recoverable problems seen while observing the
	// directory, such as MCDR version-detection failures. It stays out of
	// the JSON wire format; CLI presentation reports the entries once per
	// consumed observation.
	Warnings []error `json:"-"`

	// Discovery holds the observed installations, ownership diagnostics,
	// and the runtime selected from the request and the applicable
	// declaration. Presentation projects this result explicitly.
	Discovery discovery.Result `json:"-"`

	// Packages contains identities associated with installed package files.
	// Observation fills it from descriptors; identification can add hash matches.
	Packages []DiscoveredPackage `json:"packages"`

	// UnidentifiedPackageFiles lists JAR paths without a known package identity.
	// A missing or unreadable descriptor does not establish that a file is a
	// valid package.
	UnidentifiedPackageFiles []string `json:"-"`

	analyses *artifact.Analyses

	// declared is the applicable declaration derived from the manifest and
	// lock, if any. Later selections keep its authority.
	declared *discovery.Expectation

	// locked is the lock snapshot this observation derived declared from, if
	// any. Reporters read locked facts from it instead of the files on disk,
	// which may have changed since the observation.
	locked *document.Lock

	// selectionErr records why the current selection is not valid. A nil
	// error means the observation selected a runtime.
	selectionErr error
}

// Observe builds one observation of root. The request carries an explicit
// entry point or selection policy; analyses optionally reuses package evidence
// from an enclosing operation. Observe derives the applicable declaration from
// the local manifest and lock itself, discovers installations, verifies receipt
// ownership, selects a runtime, and then observes the package directories of
// the selected runtime.
//
// Selection happens before package observation so package directories always
// belong to the runtime that the observation reports.
func Observe(
	ctx context.Context,
	root string,
	request discovery.Request,
	analyses *artifact.Analyses,
) *Workspace {
	anchor, err := filepath.Abs(root)
	if err != nil {
		return &Workspace{}
	}
	wrappers, warnings := detectMCDRWrapper(ctx, anchor)
	declaration, locked := applicableDeclaration(anchor)

	ws := &Workspace{
		ServerDir: resolveServerDir(anchor, wrappers),
		Wrappers:  wrappers,
		Warnings:  warnings,
		declared:  declaration,
		locked:    locked,
		analyses:  analyses,
	}
	if locked != nil {
		ws.ServerDir = filepath.Join(
			anchor,
			filepath.FromSlash(locked.Server.Directory),
		)
	}
	ws.Discovery = discovery.Discover(ws.ServerDir)
	ws.Discovery.ObserveOwnership(anchor)

	ws.selectionErr = ws.Discovery.Select(withDeclaration(request, declaration))
	ws.observePackages()
	return ws
}

// withDeclaration applies the persisted declaration when the caller asked for
// inference. An explicit installation or invocation filter keeps precedence.
func withDeclaration(
	request discovery.Request,
	declaration *discovery.Expectation,
) discovery.Request {
	if request == nil {
		request = discovery.InferredRequest{}
	}
	if declaration == nil {
		return request
	}
	if _, inferred := request.(discovery.InferredRequest); inferred {
		return discovery.DeclarationRequest{Expectation: *declaration}
	}
	return request
}

// PackageAnalysis returns local evidence for a path in this observation.
func (ws *Workspace) PackageAnalysis(path string) *artifact.Analysis {
	return ws.analyses.File(path)
}

// Select changes the runtime selection of this observation and replaces the
// package observation with the directories that the resulting selection names.
// Package data therefore never describes another selection, including when the
// attempt selects no runtime. Select preserves the declaration derived during
// observation and never rescans installations.
func (ws *Workspace) Select(request discovery.Request) error {
	if ws == nil {
		return errors.New("workspace: no observation")
	}
	ws.selectionErr = ws.Discovery.Select(
		withDeclaration(request, ws.declared),
	)
	ws.observePackages()
	return ws.selectionErr
}

// SelectionError reports why this observation has no valid runtime selection.
// It is nil when a runtime was selected.
func (ws *Workspace) SelectionError() error {
	if ws == nil {
		return nil
	}
	return ws.selectionErr
}

// observePackages observes the package directories of the current selection
// and replaces Packages and UnidentifiedPackageFiles. An unresolved selection
// leaves only the wrapper-owned package directories.
func (ws *Workspace) observePackages() {
	if ws == nil {
		return
	}
	runtime := catalog.EcosystemUnspecified
	if selection := ws.Runtime(); selection != nil {
		runtime = selection.Ecosystem()
	}
	packages, unidentified, warnings := discoverPackages(
		ws.PackageDirs(),
		mcdrPluginDirs(ws.Wrappers),
		runtime,
		ws.analyses,
	)
	ws.Packages, ws.UnidentifiedPackageFiles = packages, unidentified
	ws.Warnings = append(ws.Warnings, warnings...)
}

// applicableDeclaration builds the runtime declaration from a readable
// manifest and a valid lock whose runtime identity agrees with the manifest.
// Package-only intent changes do not invalidate runtime authority.
func applicableDeclaration(
	root string,
) (*discovery.Expectation, *document.Lock) {
	declared, err := document.ManifestFile(root).Read()
	if err != nil {
		return nil, nil
	}
	locked, err := document.LockFile(root).Read()
	if err != nil {
		return nil, nil
	}
	if declared.Server.Directory != locked.Server.Directory ||
		declared.Server.Minecraft != locked.Server.Minecraft ||
		declared.Server.Core.Product != locked.Server.Product ||
		(concreteRuntimeVersion(declared.Server.Core.ProductVersion) &&
			declared.Server.Core.ProductVersion != locked.Server.CoreVersion) {
		return nil, nil
	}
	return &discovery.Expectation{
		Product:     locked.Server.Product,
		Minecraft:   locked.Server.Minecraft,
		CoreVersion: locked.Server.CoreVersion,
	}, locked
}

// ApplicableLock returns the lock snapshot whose declaration this observation
// applied, or nil when no lock applied. Callers that borrow a locked fact for
// an observed runtime read it here so they never combine facts from the
// manifest and lock as they stand on disk.
func (ws *Workspace) ApplicableLock() *document.Lock {
	if ws == nil {
		return nil
	}
	return ws.locked
}

// resolveServerDir returns the directory that holds the server. Only MCDR
// moves the server away from the anchor. MCDR uses its configured working
// directory.
func resolveServerDir(anchor string, wrappers *MCDREnv) string {
	if wrappers != nil {
		return wrappers.Config.workingDirectory(anchor)
	}
	return anchor
}

func concreteRuntimeVersion(version versionpkg.Version) bool {
	switch version {
	case "", versionpkg.None, versionpkg.Unknown, versionpkg.Any,
		versionpkg.Stable, versionpkg.Beta:
		return false
	default:
		return true
	}
}

func mcdrPluginDirs(wrappers *MCDREnv) []string {
	if wrappers == nil || wrappers.Config == nil {
		return nil
	}
	return wrappers.Config.PluginDirectories
}

// Runtime returns the selected runtime, or nil when the observation did not
// settle on one. Every non-nil result satisfies IsValid.
func (ws *Workspace) Runtime() *discovery.Selected {
	if ws == nil {
		return nil
	}
	return ws.Discovery.Selected()
}

// Running reports whether the server runs at this moment. The check probes
// an exclusive lock on the session file. Running performs I/O on every call,
// because activity changes over time. Running returns false when no single
// runtime exists, or when the save location is unknown.
func (ws *Workspace) Running() bool {
	if ws == nil || ws.Runtime() == nil {
		return false
	}
	saveDir := ws.SaveDir()
	if saveDir == "" {
		return false
	}
	return checkSessionLock(filepath.Join(saveDir, sessionLockName))
}
