package operation

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/mclucy/lucy/artifact"
	"github.com/mclucy/lucy/catalog"
	documentpkg "github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/install"
	serverpkg "github.com/mclucy/lucy/server"
	"github.com/mclucy/lucy/version"
)

// CreateKind identifies the machine-readable document this operation emits.
const CreateKind = "create"

// CreateOptions describes a new workspace declaration and the installation
// that may follow it. Directory names the workspace root; the server occupies
// that directory directly.
type CreateOptions struct {
	Directory      string
	Name           string
	Minecraft      string
	Product        string
	ProductVersion string
	MCDRVersion    string
	Force          bool
	Install        bool
	InstallOptions install.Converge
	Trace          *install.Trace
	// Materialize supplies artifact bytes for planning and the optional
	// installation. Nil uses the configured cache and network.
	Materialize artifact.Materializer
}

// CreateTarget is the result of observing a directory before creation. It
// writes nothing.
type CreateTarget struct {
	Path             string
	Exists           bool
	NonEmpty         bool
	ManifestExists   bool
	DeclaredPackages int
	Entries          []string
}

// CreateResult projects the resolution and optional installation into one
// document. The embedded result carries the shared operation facts; the
// surrounding fields describe the workspace itself.
type CreateResult struct {
	install.Result
	Workspace        string                `json:"workspace"`
	NonEmpty         bool                  `json:"non_empty"`
	ReplacedManifest bool                  `json:"replaced_manifest,omitempty"`
	Installed        bool                  `json:"installed"`
	Manifest         *documentpkg.Manifest `json:"-"`
	Lock             *documentpkg.Lock     `json:"-"`
}

// CreateFailure is the sealed union of creation stage failures. The variant
// names the stage and the state that stage left behind.
//
//sumtype:decl
type CreateFailure interface {
	error
	isCreateFailure()
}

// CreateResolveFailure reports a failure before any workspace document was
// written. Workspace may already exist because resolution needs its download
// store.
type CreateResolveFailure struct {
	Workspace string
	Product   serverpkg.Product
	Minecraft version.Version
	Selector  version.Version
	Err       error
}

func (e *CreateResolveFailure) Error() string { return e.Err.Error() }

func (e *CreateResolveFailure) Unwrap() error { return e.Err }

func (e *CreateResolveFailure) isCreateFailure() {}

// CreatePublishFailure reports a failure while publishing the manifest and
// lock.
type CreatePublishFailure struct {
	Workspace       string
	ManifestWritten bool
	Err             error
}

func (e *CreatePublishFailure) Error() string { return e.Err.Error() }

func (e *CreatePublishFailure) Unwrap() error { return e.Err }

func (e *CreatePublishFailure) isCreateFailure() {}

// CreateRegistrationFailure reports that the manifest and lock were published
// but the workspace could not be recorded for the artifact store's retention
// sweep. The documents stay in place so a later attempt can register them.
type CreateRegistrationFailure struct {
	Workspace string
	Err       error
}

func (e *CreateRegistrationFailure) Error() string { return e.Err.Error() }

func (e *CreateRegistrationFailure) Unwrap() error { return e.Err }

func (e *CreateRegistrationFailure) isCreateFailure() {}

// CreateInstallFailure reports a failure after the workspace was published.
// The manifest and lock stay in place so the installation can be retried.
type CreateInstallFailure struct {
	Workspace string
	Err       error
}

func (e *CreateInstallFailure) Error() string { return e.Err.Error() }

func (e *CreateInstallFailure) Unwrap() error { return e.Err }

func (e *CreateInstallFailure) isCreateFailure() {}

// InspectCreateTarget observes an absolute path without creating it. Entries
// carries at most five names so a later warning can name what is already there.
func InspectCreateTarget(path string) (CreateTarget, error) {
	absolute, err := absoluteRoot(path)
	if err != nil {
		return CreateTarget{}, err
	}
	target := CreateTarget{Path: absolute}
	info, err := os.Stat(absolute)
	if errors.Is(err, os.ErrNotExist) {
		return target, nil
	}
	if err != nil {
		return target, err
	}
	if !info.IsDir() {
		return target, fmt.Errorf("creation target is not a directory: %s", absolute)
	}
	target.Exists = true
	directory, err := os.Open(absolute)
	if err != nil {
		return target, err
	}
	entries, readErr := directory.ReadDir(5)
	closeErr := directory.Close()
	if readErr != nil && !errors.Is(readErr, io.EOF) && !errors.Is(readErr, os.ErrNotExist) {
		return target, errors.Join(readErr, closeErr)
	}
	if closeErr != nil {
		return target, closeErr
	}
	target.NonEmpty = len(entries) > 0
	for _, entry := range entries {
		target.Entries = append(target.Entries, entry.Name())
	}
	_, err = os.Stat(filepath.Join(absolute, documentpkg.ManifestFilename))
	switch {
	case err == nil:
		target.ManifestExists = true
		if document, readErr := documentpkg.ManifestFile(absolute).Read(); readErr == nil {
			target.DeclaredPackages = declaredPackageCount(document)
		}
	case errors.Is(err, os.ErrNotExist):
	default:
		return target, err
	}
	return target, nil
}

// Create writes a new manifest and lock in opts.Directory, then optionally
// installs the server. It does not prompt; the command boundary owns choices.
func (s *Service) Create(ctx context.Context, opts CreateOptions) (result *CreateResult, resultErr error) {
	root, err := absoluteRoot(opts.Directory)
	if err != nil {
		return nil, err
	}
	target, err := InspectCreateTarget(root)
	if err != nil {
		return nil, err
	}
	if target.ManifestExists && !opts.Force {
		return nil, fmt.Errorf(
			"lucy.yaml exists in %s; pass --force to replace declared intent",
			target.Path,
		)
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return nil, err
	}
	lease, err := s.install.AcquireArtifactLease()
	if err != nil {
		return nil, err
	}
	defer func() { resultErr = errors.Join(resultErr, lease.Close()) }()
	err = s.withWorkspace(root, func(w *workspaceSession) error {
		manifest, manifestErr := w.manifestDocument()
		if manifestErr != nil && !opts.Force {
			return manifestErr
		}
		previous, err := w.previousDocument()
		if err != nil {
			return err
		}
		if manifest != nil && !opts.Force {
			return fmt.Errorf(
				"lucy.yaml exists in %s; pass --force to replace declared intent",
				w.Root,
			)
		}
		name := strings.TrimSpace(opts.Name)
		if name == "" {
			name = filepath.Base(w.Root)
		}
		document := newCreateDocument(opts, name)
		if err := document.Normalize(); err != nil {
			return newCreateResolveFailure(w.Root, document, err)
		}
		resolution, err := s.install.Sync(ctx, w.Root, install.Resolve{
			Basis: install.Basis{
				Manifest:    document,
				Previous:    previous,
				Acquisition: install.Acquisition{Trace: opts.Trace, Materialize: opts.Materialize},
			},
		})
		if err != nil {
			return newCreateResolveFailure(w.Root, document, err)
		}
		resolved := resolution.Resolved
		manifestFile := documentpkg.ManifestFile(w.Root)
		writeManifest := manifestFile.Write
		if opts.Force {
			writeManifest = manifestFile.Replace
		}
		if err := writeManifest(document); err != nil {
			return &CreatePublishFailure{Workspace: w.Root, Err: err}
		}
		publishedLock := resolved != previous
		if publishedLock {
			if err := documentpkg.LockFile(w.Root).Write(resolved); err != nil {
				return &CreatePublishFailure{
					Workspace:       w.Root,
					ManifestWritten: true,
					Err:             err,
				}
			}
		}
		result = &CreateResult{
			Workspace:        w.Root,
			NonEmpty:         target.NonEmpty,
			ReplacedManifest: target.ManifestExists || manifest != nil,
			Manifest:         document,
			Lock:             resolved,
		}
		if resolution != nil {
			result.Result = *resolution
		}
		result.Schema = install.ResultSchema
		result.Outcome = install.Resolved{Reason: "new workspace"}
		result.Server = install.ServerChange{
			Change:    install.Added{},
			Product:   resolved.Server.Product,
			Minecraft: resolved.Server.Minecraft,
			Version:   resolved.Server.CoreVersion,
		}
		result.TotalPackages = len(resolved.Packages)
		result.PublishedManifest = true
		result.PublishedLock = publishedLock
		if manifest != nil {
			if count := declaredPackageCount(manifest); count > 0 {
				result.Warnings = append(result.Warnings, fmt.Sprintf(
					"replaced an existing manifest that declared %s",
					packageCountLabel(count),
				))
			}
		}
		duplicates, err := s.registerWorkspace(w.Root)
		if err != nil {
			result.finalizeWarnings()
			return &CreateRegistrationFailure{
				Workspace: w.Root,
				Err:       fmt.Errorf("register server: %w", err),
			}
		}
		for _, duplicate := range duplicates {
			result.Warnings = append(result.Warnings, fmt.Sprintf(
				"server name %q is already used by %s; --server cannot choose between them",
				duplicate.Name,
				duplicate.Path,
			))
		}
		if !opts.Install {
			result.finalizeWarnings()
			return nil
		}
		// Installation acquires the workspace writer lock itself.
		if err := w.release(); err != nil {
			return err
		}
		installMode := opts.InstallOptions
		installMode.Basis.Manifest = document
		installMode.Basis.Previous = resolved
		installMode.Acquisition.Trace = opts.Trace
		if opts.Materialize != nil {
			installMode.Acquisition.Materialize = opts.Materialize
		}
		if err := pinWorkspaceDocuments(&installMode.Basis, document, resolved); err != nil {
			return err
		}
		installed, installErr := s.install.Sync(ctx, w.Root, installMode)
		if installed != nil {
			result.Files = installed.Files
			result.Fetch.Cached += installed.Fetch.Cached
			result.Fetch.Downloaded += installed.Fetch.Downloaded
			result.Fetch.Bytes += installed.Fetch.Bytes
			result.Phases = append(result.Phases, installed.Phases...)
			result.Diagnostics = append(result.Diagnostics, installed.Diagnostics...)
			result.Java = installed.Java
			result.Packages = installed.Packages
			result.Warnings = append(result.Warnings, installed.Warnings...)
			result.PublishedManifest = result.PublishedManifest || installed.PublishedManifest
			result.PublishedLock = result.PublishedLock || installed.PublishedLock
		}
		if installErr != nil {
			if _, committed := errors.AsType[*install.CommittedError](installErr); committed {
				result.Installed = true
			}
			result.finalizeWarnings()
			return &CreateInstallFailure{Workspace: w.Root, Err: installErr}
		}
		result.Installed = true
		result.finalizeWarnings()
		return nil
	})
	if err != nil {
		return result, err
	}
	return result, nil
}

func (r *CreateResult) finalizeWarnings() {
	seen := make(map[string]struct{}, len(r.Warnings))
	unique := r.Warnings[:0]
	for _, warning := range r.Warnings {
		if _, duplicate := seen[warning]; duplicate {
			continue
		}
		seen[warning] = struct{}{}
		unique = append(unique, warning)
	}
	r.Warnings = unique
	if r.NonEmpty {
		r.Warnings = append(
			r.Warnings,
			"the target directory was not empty; existing files are left in place",
		)
	}
}

func newCreateResolveFailure(
	root string,
	document *documentpkg.Manifest,
	err error,
) *CreateResolveFailure {
	return &CreateResolveFailure{
		Workspace: root,
		Product:   document.Server.Core.Product,
		Minecraft: document.Server.Minecraft,
		Selector:  document.Server.Core.ProductVersion,
		Err:       err,
	}
}

func newCreateDocument(opts CreateOptions, name string) *documentpkg.Manifest {
	product := serverpkg.ProductMinecraft
	if productName := strings.TrimSpace(opts.Product); productName != "" {
		if parsed, known := serverpkg.ParseProduct(productName); known {
			product = parsed
		} else {
			product = serverpkg.Product(strings.ToLower(productName))
		}
	}
	document := &documentpkg.Manifest{
		SchemaVersion: documentpkg.ManifestSchemaVersion,
		Name:          name,
		Server: documentpkg.ManifestServer{
			Minecraft: version.Version(strings.TrimSpace(opts.Minecraft)),
			Directory: ".",
			Core: documentpkg.ManifestCore{
				Product:        product,
				ProductVersion: version.Version(strings.TrimSpace(opts.ProductVersion)),
			},
			Packages: map[catalog.Ecosystem]map[string]documentpkg.Requirement{},
		},
	}
	if opts.MCDRVersion != "" {
		document.MCDR = &documentpkg.ManifestMCDR{
			Directory: ".",
			Version:   version.Version(strings.TrimSpace(opts.MCDRVersion)),
			Packages:  map[string]documentpkg.Requirement{},
		}
	}
	return document
}

func declaredPackageCount(document *documentpkg.Manifest) int {
	if document == nil {
		return 0
	}
	count := 0
	for _, packages := range document.Server.Packages {
		count += len(packages)
	}
	if document.MCDR != nil {
		count += len(document.MCDR.Packages)
	}
	return count
}

func warningStrings(warnings []error) []string {
	messages := make([]string, 0, len(warnings))
	for _, warning := range warnings {
		if warning != nil {
			messages = append(messages, warning.Error())
		}
	}
	return messages
}

func packageCountLabel(count int) string {
	if count == 1 {
		return "1 package"
	}
	return fmt.Sprintf("%d packages", count)
}
