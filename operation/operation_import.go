package operation

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mclucy/lucy/artifact"
	"github.com/mclucy/lucy/bootstrap"
	"github.com/mclucy/lucy/cache"
	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/install"
	"github.com/mclucy/lucy/internal/importpack"
	"github.com/mclucy/lucy/internal/workspacewrite"
	"github.com/mclucy/lucy/receipt"
	"github.com/mclucy/lucy/version"
	"github.com/mclucy/lucy/workspace"
	"github.com/mclucy/lucy/workspace/discovery"
)

// Import stage names the command renders. A remote reference and a direct URL
// both fetch an archive, but only a remote reference is a modpack; a local
// source starts directly with writing files.
const (
	importDownloadPackPhase    = install.PhaseDownloadPack
	importDownloadArchivePhase = install.PhaseDownloadArchive
	importFilesPhase           = install.PhaseWriteFiles
	importClassificationPhase  = install.PhaseClassify
	importLoaderPhase          = install.PhasePrepareLoader
)

// importWarningKind groups file warnings that share one cause so the import
// report can summarize repeats. The zero kind is never summarized.
type importWarningKind uint8

const (
	importWarningNone importWarningKind = iota
	importWarningLoaderMismatch
	importWarningNoProvider
	importWarningNoServerModule
)

// importWarningSubjects names the repeated condition each summarized kind
// reports.
var importWarningSubjects = map[importWarningKind]string{
	importWarningLoaderMismatch: "matched releases that target another loader",
	importWarningNoProvider:     "have no configured provider identity",
	importWarningNoServerModule: "have descriptors that declare no server-side module",
}

// importWarning is one file-level import warning with the cause that lets the
// report summarize several files into one line.
type importWarning struct {
	kind    importWarningKind
	path    string
	message string
}

func (w *importWarning) Error() string {
	return w.message
}

// newImportWarning records a warning whose path is already relative to the
// workspace.
func newImportWarning(kind importWarningKind, path, message string) *importWarning {
	return &importWarning{kind: kind, path: path, message: message}
}

// groupImportWarnings replaces repeated per-file warnings with one line per
// cause. A single warning keeps its exact message so its file-specific detail
// stays visible.
func groupImportWarnings(warnings []error) []error {
	groups := map[importWarningKind][]*importWarning{}
	for _, warning := range warnings {
		if grouped, ok := errors.AsType[*importWarning](warning); ok {
			groups[grouped.kind] = append(groups[grouped.kind], grouped)
		}
	}
	grouped := make([]error, 0, len(warnings))
	emitted := map[importWarningKind]bool{}
	for _, warning := range warnings {
		fileWarning, ok := errors.AsType[*importWarning](warning)
		if !ok || fileWarning.kind == importWarningNone ||
			len(groups[fileWarning.kind]) <= 1 {
			grouped = append(grouped, warning)
			continue
		}
		if emitted[fileWarning.kind] {
			continue
		}
		emitted[fileWarning.kind] = true
		grouped = append(grouped, errors.New(summarizeImportWarnings(
			fileWarning.kind,
			groups[fileWarning.kind],
		)))
	}
	return grouped
}

// summarizeImportWarnings names one repeated cause, its count, and up to three
// example paths.
func summarizeImportWarnings(kind importWarningKind, warnings []*importWarning) string {
	paths := make([]string, 0, len(warnings))
	for _, warning := range warnings {
		if warning.path != "" && !slices.Contains(paths, warning.path) {
			paths = append(paths, warning.path)
		}
	}
	count := len(paths)
	if count == 0 {
		count = len(warnings)
	}
	subject := importWarningSubjects[kind]
	if subject == "" {
		subject = "were reported"
	}
	message := fmt.Sprintf("%s %s", packageCountLabel(count), subject)
	if examples := firstExamples(paths, 3); len(examples) > 0 {
		message += " (examples: " + strings.Join(examples, ", ") + ")"
	}
	return message
}

// addImportWarning appends one message to a finished import result.
func addImportWarning(result ImportResult, message string) {
	if result != nil {
		list := result.warningsList()
		*list = append(*list, message)
	}
}

// finalizeImportResult groups repeated warning causes and records their
// messages on result.
func finalizeImportResult(result ImportResult, warnings []error) {
	if result != nil {
		*result.warningsList() = warningStrings(groupImportWarnings(warnings))
	}
}

// importDownloadPhase names the stage that fetches the source, or PhaseNone
// when the source is already local.
func importDownloadPhase(source ImportSource) install.PhaseKind {
	switch source.(type) {
	case Local:
		return install.PhaseNone
	case URL:
		return importDownloadArchivePhase
	case Pack:
		return importDownloadPackPhase
	}
	return install.PhaseNone
}

// importProgress adapts the operation trace to importpack's download events.
func importProgress(trace *install.Trace) importpack.Progress {
	if trace == nil {
		return nil
	}
	return func(event importpack.Event) {
		switch event := event.(type) {
		case importpack.FileStarted:
			trace.ReportFetchStarted(event.Name, event.Size)
		case importpack.FileProgress:
			trace.ReportFetchProgress(event.Name, event.Read, event.Total)
		case importpack.FileDone:
			trace.ReportFetchDone(event.Name, event.FromCache)
		}
	}
}

// errImportNotInitialized reports an imported tree with no runtime. The tree
// stays extracted in the target, and the operator initializes it once the
// modpack is set up.
var errImportNotInitialized = errors.New(
	"no server detected; the archive was extracted as-is. " +
		"Run `lucy init` once the modpack is set up",
)

// importSourceFormat names the archive layout the import read.
func importSourceFormat(source importpack.Source) string {
	switch source.(type) {
	case importpack.Mrpack:
		return "mrpack"
	case importpack.ServerTree:
		return "tree"
	}
	return ""
}

// importSource adopts an external server archive as a new workspace. The
// archive is materialized and initialized in a private staging directory
// beside the target, so the target is untouched until every check that can
// fail has passed.
func (s *Service) importSource(
	ctx context.Context,
	opts ImportOptions,
	network *cache.Client,
) (result ImportResult, resultErr error) {
	target, err := importTargetPath(opts.Directory)
	if err != nil {
		return nil, err
	}
	if s.registry == nil {
		return nil, errors.New(
			"server registry is unavailable; cannot record the imported workspace",
		)
	}
	lease, err := s.install.AcquireArtifactLease()
	if err != nil {
		return nil, err
	}
	var warnings []error
	defer func() {
		closeErr := lease.Close()
		if closeErr == nil {
			return
		}
		if resultErr == nil && result != nil {
			addImportWarning(result, fmt.Sprintf(
				"release import operation lease: %v", closeErr,
			))
			return
		}
		resultErr = errors.Join(resultErr, closeErr)
	}()

	downloadPhase := importDownloadPhase(opts.Source)
	downloadStarted := time.Now()
	if downloadPhase != install.PhaseNone {
		opts.Trace.ReportPhaseStarted(downloadPhase)
	}
	progress := importProgress(opts.Trace)
	sourcePath, releaseSource, err := s.resolveImportSource(
		ctx, opts.Source, opts.SHA256, network, progress,
	)
	if err != nil {
		return nil, err
	}
	defer releaseSource()
	source := opts.Source.String()
	if downloadPhase != install.PhaseNone {
		opts.Trace.ReportPhase(install.PhaseInfo{
			Name:    downloadPhase,
			Elapsed: time.Since(downloadStarted),
		})
	}

	name := opts.Name
	if name == "" {
		name = filepath.Base(target)
	}
	parent := filepath.Dir(target)
	rollbackParents, err := createImportParents(parent)
	if err != nil {
		return nil, err
	}
	stage := ""
	stageRegistered := false
	published := false
	defer func() {
		if published {
			return
		}
		if stageRegistered {
			resultErr = errors.Join(resultErr, s.unregisterWorkspace(stage))
		}
		if stage != "" {
			resultErr = errors.Join(resultErr, os.RemoveAll(stage))
		}
		rollbackParents()
	}()

	stage, err = os.MkdirTemp(parent, ".lucy-import-*")
	if err != nil {
		return nil, fmt.Errorf("create import staging directory: %w", err)
	}
	if err := os.Chmod(stage, 0o755); err != nil {
		return nil, fmt.Errorf("prepare import staging directory: %w", err)
	}

	filesStarted := time.Now()
	opts.Trace.ReportPhaseStarted(importFilesPhase)
	materialized, err := importpack.Materialize(ctx, sourcePath, stage, network, progress)
	if err != nil {
		return nil, err
	}
	filesElapsed := time.Since(filesStarted)
	analyses := new(artifact.Analyses)
	var loaderWarnings []error
	force := false
	if _, isPack := materialized.Source.(importpack.Mrpack); isPack {
		classificationStarted := time.Now()
		opts.Trace.ReportPhaseStarted(importClassificationPhase)
		removed, classified, err := s.removeClientOnlyMods(
			ctx,
			stage,
			materialized.Product.Ecosystem(),
			materialized.Minecraft,
			analyses,
			opts.Trace,
		)
		if err != nil {
			return nil, err
		}
		materialized.RecordClientOnlyRemoval(removed)
		opts.Trace.ReportPhase(install.PhaseInfo{
			Name:    importClassificationPhase,
			Elapsed: time.Since(classificationStarted),
			Count:   classified - len(removed),
			Total:   classified,
		})
	}
	opts.Trace.ReportPhase(install.PhaseInfo{
		Name:    importFilesPhase,
		Elapsed: filesElapsed,
		Count:   materialized.ServerFiles,
	})
	if _, isPack := materialized.Source.(importpack.Mrpack); isPack {
		loaderStarted := time.Now()
		opts.Trace.ReportPhaseStarted(importLoaderPhase)
		if err := s.installDeclaredLoader(ctx, stage, name, materialized, opts.Trace); err != nil {
			return nil, err
		}
		opts.Trace.ReportPhase(install.PhaseInfo{
			Name:    importLoaderPhase,
			Elapsed: time.Since(loaderStarted),
		})
		force = true
	} else {
		loaderWarnings, err = s.runTreeInstaller(ctx, stage, opts.Trace)
		if err != nil {
			return nil, err
		}
	}

	stageRegistered = true
	initResult, initErr := s.initialize(ctx, stage, InitOptions{
		Name:          name,
		MCDRVersion:   opts.MCDRVersion,
		Force:         force,
		Expectation:   opts.Expectation,
		PromptRuntime: opts.PromptRuntime,
		Trace:         opts.Trace,
	}, analyses)
	uninitialized := errors.Is(initErr, errNoServerDetected)
	if initErr != nil && !uninitialized {
		return nil, initErr
	}
	if uninitialized {
		// applyRuntimeIdentity refuses before registration and document
		// publication, so the stage was never registered.
		stageRegistered = false
		result, err = publishUninitializedImport(
			ctx, stage, target, name, source,
			materialized, loaderWarnings, initResult, analyses,
		)
		if err != nil {
			return nil, err
		}
		published = true
		return result, nil
	}
	manifest := initResult.Document
	lock := initResult.Lock
	observed := workspace.Observe(ctx, stage, discovery.InferredRequest{}, analyses)
	unmanaged, err := unmanagedImportFiles(stage, observed)
	if err != nil {
		return nil, err
	}
	review := importReview(filepath.Join(stage, filepath.FromSlash(manifest.Server.Directory)))

	// Hold the stage's writer lock across publication and registration. The
	// rename moves the lock into the target, so another operation cannot enter
	// between the workspace becoming visible and its registration.
	writer, err := workspacewrite.Lock(stage, s.logger)
	if err != nil {
		return nil, err
	}
	writerHeld := true
	defer func() {
		if writerHeld {
			resultErr = errors.Join(resultErr, writer.Close())
		}
	}()
	publication, err := publishImportStage(stage, target)
	if err != nil {
		return nil, err
	}
	published = true

	imported := &Imported{
		ImportFacts: ImportFacts{
			Workspace:     target,
			Source:        source,
			Format:        importSourceFormat(materialized.Source),
			Name:          manifest.Name,
			ServerFiles:   materialized.ServerFiles,
			SkippedClient: materialized.SkippedClient,
			Overrides:     materialized.Overrides,
			Skipped:       materialized.Skipped,
			Unmanaged:     unmanaged,
			Review:        review,
			Discovery:     rebaseDiscovery(initResult.Discovery, stage, target),
		},
		Minecraft:   string(manifest.Server.Minecraft),
		Product:     string(manifest.Server.Core.Product),
		CoreVersion: string(manifest.Server.Core.ProductVersion),
		Manifest:    manifest,
		Lock:        lock,
	}
	if lock != nil {
		imported.ManagedPackages = len(lock.Packages)
	}
	warnings = append(warnings, initResult.Warnings...)
	warnings = append(warnings, loaderWarnings...)
	result = imported
	finalizeImportResult(result, warnings)

	duplicates, regErr := s.registerWorkspace(target)
	if regErr != nil {
		rollbackErr := publication.rollback()
		closeErr := writer.Close()
		writerHeld = false
		if rollbackErr != nil {
			return result, errors.Join(
				fmt.Errorf("register imported workspace: %w", regErr),
				fmt.Errorf("rollback published workspace: %w", rollbackErr),
			)
		}
		published = false
		return result, errors.Join(
			fmt.Errorf("register imported workspace: %w", regErr),
			closeErr,
		)
	}
	closeErr := writer.Close()
	writerHeld = false
	if closeErr != nil {
		return result, fmt.Errorf("release imported workspace lock: %w", closeErr)
	}
	if err := s.unregisterWorkspace(stage); err != nil {
		warnings = append(warnings, fmt.Errorf(
			"remove import staging registration: %w", err,
		))
	}
	stageRegistered = false
	if err := os.RemoveAll(stage); err != nil {
		warnings = append(warnings, fmt.Errorf(
			"remove import staging directory: %w", err,
		))
	}
	for _, duplicate := range duplicates {
		warnings = append(warnings, fmt.Errorf(
			"server name %q is already used by %s; --server cannot choose between them",
			duplicate.Name,
			duplicate.Path,
		))
	}
	finalizeImportResult(result, warnings)
	return result, nil
}

// publishUninitializedImport publishes the stage of a source that declares no
// loader and ships no usable installer. The tree has no runtime, so it is
// extracted as-is: generated workspace documents are removed, nothing is
// registered, and the result carries a warning to initialize once the modpack
// is set up. The stage is private and unpublished, so no writer lock is
// required.
func publishUninitializedImport(
	ctx context.Context,
	stage, target, name, source string,
	materialized *importpack.Result,
	loaderWarnings []error,
	initResult *InitResult,
	analyses *artifact.Analyses,
) (*Extracted, error) {
	observed := workspace.Observe(ctx, stage, discovery.InferredRequest{}, analyses)
	unmanaged, err := importUnmanagedPaths(stage, observed, nil)
	if err != nil {
		return nil, err
	}
	review := importReview(stage)
	if err := removeGeneratedImportArtifacts(stage); err != nil {
		return nil, err
	}
	if _, err := publishImportStage(stage, target); err != nil {
		return nil, err
	}
	result := &Extracted{ImportFacts: ImportFacts{
		Workspace:     target,
		Source:        source,
		Format:        importSourceFormat(materialized.Source),
		Name:          name,
		ServerFiles:   materialized.ServerFiles,
		SkippedClient: materialized.SkippedClient,
		Overrides:     materialized.Overrides,
		Skipped:       materialized.Skipped,
		Unmanaged:     unmanaged,
		Review:        review,
		Warnings: warningStrings(append(
			append([]error(nil), loaderWarnings...),
			errImportNotInitialized,
		)),
	}}
	if initResult != nil {
		result.Discovery = rebaseDiscovery(initResult.Discovery, stage, target)
	}
	return result, nil
}

// removeGeneratedImportArtifacts deletes the workspace documents that
// initialization created in the stage. importpack rejects archive entries with
// these names, so only generated artifacts can exist.
func removeGeneratedImportArtifacts(stage string) error {
	for _, name := range []string{
		document.ManifestFilename,
		document.LockFilename,
	} {
		if err := os.Remove(filepath.Join(stage, name)); err != nil &&
			!errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove generated %s: %w", name, err)
		}
	}
	if err := os.RemoveAll(filepath.Join(stage, ".lucy")); err != nil {
		return fmt.Errorf("remove generated workspace state: %w", err)
	}
	return nil
}

// runTreeInstaller runs the loader installer that a source shipping its own
// tree carries. It returns the warnings that leave the extracted files
// uninstalled; any other failure aborts the import.
func (s *Service) runTreeInstaller(
	ctx context.Context,
	stage string,
	trace *install.Trace,
) ([]error, error) {
	installers, err := s.findImportInstallers(ctx, stage)
	if err != nil {
		return nil, err
	}
	switch len(installers) {
	case 0:
		return nil, nil
	case 1:
	default:
		return []error{
			errors.New("multiple loader installers found; none was run"),
		}, nil
	}
	installer := installers[0]
	if !bootstrap.InstallerSupported(installer.Kind) {
		// An unsupported installer is never executed, so importing it must
		// not require a Java runtime.
		return []error{unsupportedInstallerWarning(installer.Kind)}, nil
	}
	advisory := bootstrap.InstallerJavaAdvisory(installer)
	lock := &document.Lock{Server: document.LockedServer{
		Minecraft: installer.Minecraft,
		Java:      document.LockedJava{Advisory: advisory},
	}}
	check, err := s.install.CheckJava(ctx, stage, lock)
	if err != nil {
		return nil, err
	}
	if !check.Satisfied() {
		return nil, fmt.Errorf(
			"run the %s installer: %s",
			installer.Kind,
			strings.Join(check.Problems(), "; "),
		)
	}
	const phase = install.PhaseRunLoader
	root := importServerRoot(stage)
	if err := os.MkdirAll(root, 0o755); err != nil {
		return nil, fmt.Errorf(
			"create the installer working directory %s: %w",
			root,
			err,
		)
	}
	started := time.Now()
	trace.ReportPhaseStarted(phase)
	err = bootstrap.RunInstaller(
		ctx, root, installer, check.Executable(), importProcessOutput(trace),
	)
	trace.ReportPhase(install.PhaseInfo{
		Name:    phase,
		Elapsed: time.Since(started),
	})
	if err != nil {
		if errors.Is(err, bootstrap.ErrInstallerUnsupported) {
			return []error{unsupportedInstallerWarning(installer.Kind)}, nil
		}
		return nil, err
	}
	return nil, nil
}

// unsupportedInstallerWarning reports an installer that was found but cannot
// be executed yet. Its extracted files remain untouched.
func unsupportedInstallerWarning(kind artifact.InstallerKind) error {
	return fmt.Errorf(
		"%s was found but is not supported yet; "+
			"its files were extracted without running it",
		kind,
	)
}

// importServerRoot returns the directory a bundled installer must provision.
// MCDR moves the server into its configured working directory, and
// initialization observes only that directory. A working directory outside the
// staging tree is not trusted, so the stage root answers instead.
func importServerRoot(stage string) string {
	root := workspace.ServerDirectory(stage)
	relative, err := filepath.Rel(stage, root)
	if err != nil || relative == ".." ||
		strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return stage
	}
	return root
}

// findImportInstallers lists the loader installers a tree ships. A pack may
// nest an installer under any directory. A failed read is reported at debug
// and does not fail the import.
func (s *Service) findImportInstallers(
	ctx context.Context,
	stage string,
) ([]artifact.Installer, error) {
	var installers []artifact.Installer
	err := filepath.WalkDir(
		stage,
		func(path string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if !entry.Type().IsRegular() {
				return nil
			}
			installer, found, err := artifact.ReadInstaller(path)
			if err != nil {
				s.logger.Debug("read loader installer", "path", path, "error", err)
				return nil
			}
			if found {
				installers = append(installers, installer)
			}
			return nil
		},
	)
	if err != nil {
		return nil, err
	}
	return installers, nil
}

// importProcessOutput returns the writer that receives installer output. A nil
// trace has none.
func importProcessOutput(trace *install.Trace) io.Writer {
	if trace == nil {
		return nil
	}
	return trace.ProcessOutput
}

// importUnmanagedPaths lists observed package files that owned (nil for none)
// does not contain. A readable descriptor alone does not make a file managed.
func importUnmanagedPaths(
	root string,
	observed *workspace.Workspace,
	owned map[string]struct{},
) ([]string, error) {
	paths := make(
		[]string,
		0,
		len(observed.Packages)+len(observed.UnidentifiedPackageFiles),
	)
	for _, pkg := range observed.Packages {
		if pkg.Path != "" {
			paths = append(paths, pkg.Path)
		}
	}
	paths = append(paths, observed.UnidentifiedPackageFiles...)
	relative, err := relativeImportPaths(root, paths)
	if err != nil {
		return nil, err
	}
	unmanaged := relative[:0]
	for _, file := range relative {
		if _, ok := owned[file]; !ok {
			unmanaged = append(unmanaged, file)
		}
	}
	slices.Sort(unmanaged)
	return slices.Compact(unmanaged), nil
}

// installDeclaredLoader installs the loader an mrpack declares into the
// private stage. The temporary manifest exists only in the stage; Initialize
// replaces it with the adopted manifest.
func (s *Service) installDeclaredLoader(
	ctx context.Context,
	stage, name string,
	source *importpack.Result,
	trace *install.Trace,
) error {
	manifest := &document.Manifest{
		SchemaVersion: document.ManifestSchemaVersion,
		Name:          name,
		Server: document.ManifestServer{
			Minecraft: version.Version(source.Minecraft),
			Core: document.ManifestCore{
				Product:        source.Product,
				ProductVersion: version.Version(source.CoreVersion),
			},
			Packages: map[catalog.Ecosystem]map[string]document.Requirement{},
		},
	}
	if err := manifest.Normalize(); err != nil {
		return err
	}
	_, err := s.install.Sync(ctx, stage, install.Converge{
		Basis: install.Basis{
			Manifest:    manifest,
			Acquisition: install.Acquisition{Trace: trace},
		},
		Registration:    install.Unregistered,
		PublishManifest: true,
	})
	return err
}

// unregisterWorkspace removes the registry entry for root under the
// workspace's writer lock, as the registry requires.
func (s *Service) unregisterWorkspace(root string) error {
	lock, err := workspacewrite.Lock(root, s.logger)
	if err != nil {
		return err
	}
	return errors.Join(s.registry.Unregister(root), lock.Close())
}

// importTargetPath validates the requested target. The target must be an
// absolute path that is absent or an empty directory.
func importTargetPath(directory string) (string, error) {
	if !filepath.IsAbs(directory) {
		return "", fmt.Errorf("import target must be an absolute directory path: %q", directory)
	}
	target := filepath.Clean(directory)
	info, err := os.Lstat(target)
	if errors.Is(err, os.ErrNotExist) {
		return target, nil
	}
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("import target is not a directory: %s", target)
	}
	entries, err := os.ReadDir(target)
	if err != nil {
		return "", err
	}
	if len(entries) > 0 {
		return "", fmt.Errorf("import target is not empty: %s", target)
	}
	return target, nil
}

// createImportParents creates parent and returns a rollback that removes only
// the directories it created, deepest first.
func createImportParents(parent string) (func(), error) {
	var missing []string
	for dir := parent; ; {
		info, err := os.Lstat(dir)
		if err == nil {
			if !info.IsDir() {
				return nil, fmt.Errorf("import parent is not a directory: %s", dir)
			}
			break
		}
		if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		missing = append(missing, dir)
		if next := filepath.Dir(dir); next == dir {
			break
		}
		dir = filepath.Dir(dir)
	}
	created := make([]string, 0, len(missing))
	rollback := func() {
		for i := len(created) - 1; i >= 0; i-- {
			_ = os.Remove(created[i])
		}
	}
	for i := len(missing) - 1; i >= 0; i-- {
		if err := os.Mkdir(missing[i], 0o755); err != nil {
			rollback()
			return nil, err
		}
		created = append(created, missing[i])
	}
	return rollback, nil
}

// importPublication records how publishImportStage moved the staged tree into
// the target, so rollback can put it back. The caller holds the stage's writer
// lock, which travels with the moved entries, so a published workspace stays
// exclusively owned until registration finishes.
type importPublication struct {
	stage  string
	target string
	// inPlace records that target was an existing empty directory. Publication
	// moved the stage's top-level entries into it, so rollback moves them back
	// and leaves the directory itself, and its inode, in place.
	inPlace bool
	// moved lists the top-level entry names moved into target, in move order.
	moved []string
}

func (p *importPublication) rollback() error {
	if p == nil {
		return nil
	}
	if !p.inPlace {
		return os.Rename(p.target, p.stage)
	}
	var errs []error
	for i := len(p.moved) - 1; i >= 0; i-- {
		name := p.moved[i]
		if err := os.Rename(filepath.Join(p.target, name), filepath.Join(p.stage, name)); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// publishImportStage publishes a staged tree into target. An absent target is
// created by renaming the stage into place. An existing empty directory is kept
// and receives the stage's top-level entries, so its inode and the invoking
// shell's working directory remain valid. The target must be absent or an empty
// directory, rechecked after staging. The caller must hold the stage's writer
// lock.
func publishImportStage(stage, target string) (*importPublication, error) {
	publication := &importPublication{stage: stage, target: target}
	info, err := os.Lstat(target)
	switch {
	case errors.Is(err, os.ErrNotExist):
		if err := os.Rename(stage, target); err != nil {
			return nil, fmt.Errorf("publish import stage: %w", err)
		}
		return publication, nil
	case err != nil:
		return nil, fmt.Errorf("inspect import target: %w", err)
	case !info.IsDir():
		return nil, fmt.Errorf("import target is not a directory: %s", target)
	}
	entries, err := os.ReadDir(target)
	if err != nil {
		return nil, fmt.Errorf("inspect import target: %w", err)
	}
	if len(entries) > 0 {
		return nil, fmt.Errorf("import target is not empty: %s", target)
	}
	staged, err := os.ReadDir(stage)
	if err != nil {
		return nil, fmt.Errorf("read import stage: %w", err)
	}
	publication.inPlace = true
	for _, entry := range staged {
		name := entry.Name()
		dst := filepath.Join(target, name)
		if _, err := os.Lstat(dst); err == nil {
			return nil, errors.Join(fmt.Errorf("import target gained entry: %s", dst), publication.rollback())
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, errors.Join(fmt.Errorf("inspect import target: %w", err), publication.rollback())
		}
		if err := os.Rename(filepath.Join(stage, name), dst); err != nil {
			return nil, errors.Join(fmt.Errorf("publish import stage: %w", err), publication.rollback())
		}
		publication.moved = append(publication.moved, name)
	}
	return publication, nil
}

// The pack format has already excluded client entries. For the remaining
// jars, only the declared loader can prove a file is client-only.
func (s *Service) removeClientOnlyMods(
	ctx context.Context,
	stage string,
	loader catalog.Ecosystem,
	minecraft string,
	analyses *artifact.Analyses,
	trace *install.Trace,
) ([]string, int, error) {
	modsDir := filepath.Join(stage, "mods")
	entries, err := os.ReadDir(modsDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, 0, nil
	}
	if err != nil {
		return nil, 0, fmt.Errorf("read imported mod directory: %w", err)
	}
	paths := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.EqualFold(filepath.Ext(entry.Name()), ".jar") {
			continue
		}
		paths = append(paths, filepath.Join(modsDir, entry.Name()))
	}
	clientOnly := make([]bool, len(paths))
	var progress sync.Mutex
	completed := 0
	parallelPackageProbes(ctx, len(paths), func(i int) {
		view, err := analyses.File(paths[i]).Descriptor(ctx, loader, minecraft)
		if err != nil {
			s.logger.Debug("keeping mod with unreadable descriptor", "path", paths[i], "error", err)
		} else {
			clientOnly[i] = view.Known && view.ClientOnly
		}
		progress.Lock()
		completed++
		trace.ReportPhaseProgress(importClassificationPhase, completed, len(paths))
		progress.Unlock()
	})
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}

	var removed []string
	for i, path := range paths {
		if !clientOnly[i] {
			continue
		}
		relative := "mods/" + filepath.Base(path)
		if err := os.Remove(path); err != nil {
			return nil, 0, fmt.Errorf("remove client-only mod %s: %w", relative, err)
		}
		s.logger.Debug("removed client-only mod", "path", relative, "loader", loader)
		removed = append(removed, relative)
	}
	return removed, len(paths), nil
}

// relativeImportPaths reports files relative to root, slash-separated, so no
// staging path leaks into the result.
func relativeImportPaths(root string, files []string) ([]string, error) {
	relative := make([]string, 0, len(files))
	for _, file := range files {
		rel := file
		if filepath.IsAbs(file) {
			var err error
			rel, err = filepath.Rel(root, file)
			if err != nil {
				return nil, fmt.Errorf("relativize %s: %w", file, err)
			}
		}
		relative = append(relative, filepath.ToSlash(rel))
	}
	return relative, nil
}

// unmanagedImportFiles lists observed package files that the committed receipt
// does not own. Adoption leaves packages without a matching release unmanaged.
func unmanagedImportFiles(
	root string,
	observed *workspace.Workspace,
) ([]string, error) {
	committed, err := receipt.Read(root)
	if err != nil {
		return nil, fmt.Errorf("read imported installation receipt: %w", err)
	}
	owned := make(map[string]struct{}, len(committed.Entries))
	for _, entry := range committed.Entries {
		owned[entry.Path] = struct{}{}
	}
	return importUnmanagedPaths(root, observed, owned)
}

// importReview reports server settings and grants that the operator should
// check before the imported server is run. A metadata file that cannot be read
// within importMetadataMaxBytes is reported as unreadable instead of failing
// the import.
func importReview(serverDir string) []string {
	var review []string
	props, err := importPropertyValues(
		filepath.Join(serverDir, "server.properties"),
		"online-mode",
		"enable-rcon",
	)
	if err != nil {
		review = append(review, "server.properties: unreadable metadata")
	}
	if strings.EqualFold(props["online-mode"], "false") {
		review = append(review, "server.properties: online-mode=false; players are not authenticated with Mojang")
	}
	if strings.EqualFold(props["enable-rcon"], "true") {
		review = append(review, "server.properties: enable-rcon=true; remote console access is enabled")
	}
	eula, err := importPropertyValues(filepath.Join(serverDir, "eula.txt"), "eula")
	if err != nil {
		review = append(review, "eula.txt: unreadable metadata")
	}
	if strings.EqualFold(eula["eula"], "true") {
		review = append(review, "eula.txt: eula=true; the Minecraft EULA was accepted in the source")
	}
	ops, err := importOperatorCount(filepath.Join(serverDir, "ops.json"))
	if err != nil {
		review = append(review, "ops.json: unreadable operator list")
	} else if ops > 0 {
		review = append(review, fmt.Sprintf("ops.json: %d operator(s) granted", ops))
	}
	return review
}

// errImportMetadataTooLarge reports a metadata file larger than
// importMetadataMaxBytes.
var errImportMetadataTooLarge = errors.New("import metadata exceeds size limit")

// importMetadataMaxBytes caps the review metadata Lucy reads from a server
// directory. Operator lists are small; a larger file is reported as unreadable
// instead of being loaded.
const importMetadataMaxBytes = 1 << 20

// readImportMetadata reads file, rejecting one above the cap before loading
// it, so a sparse over-cap file costs no memory.
func readImportMetadata(file string) ([]byte, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if info.Size() > importMetadataMaxBytes {
		return nil, importMetadataTooLarge(file)
	}
	// One byte past the cap lets a file that grows after Stat be detected.
	data, err := io.ReadAll(io.LimitReader(f, importMetadataMaxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > importMetadataMaxBytes {
		return nil, importMetadataTooLarge(file)
	}
	return data, nil
}

// importPropertyValues returns the last value of each requested key in a
// key=value file. Keys absent from the file are absent from the result, and a
// missing file is not an error.
func importPropertyValues(file string, keys ...string) (map[string]string, error) {
	values := make(map[string]string, len(keys))
	data, err := readImportMetadata(file)
	if errors.Is(err, os.ErrNotExist) {
		return values, nil
	}
	if err != nil {
		return nil, err
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || line[0] == '#' || line[0] == '!' {
			continue
		}
		name, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		name = strings.TrimSpace(name)
		if slices.Contains(keys, name) {
			values[name] = strings.TrimSpace(value)
		}
	}
	return values, nil
}

// importMetadataTooLarge describes a metadata file over importMetadataMaxBytes.
func importMetadataTooLarge(file string) error {
	return fmt.Errorf("%s exceeds %d bytes: %w", file, importMetadataMaxBytes, errImportMetadataTooLarge)
}

// importOperatorCount counts entries in ops.json. A missing file has none.
func importOperatorCount(file string) (int, error) {
	data, err := readImportMetadata(file)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	var ops []any
	if err := json.Unmarshal(data, &ops); err != nil {
		return 0, err
	}
	return len(ops), nil
}

// rebaseDiscovery repoints every absolute path under from to to, so a staged
// tree reports the paths it is published at.
func rebaseDiscovery(result discovery.Result, from, to string) discovery.Result {
	from, to = filepath.Clean(from), filepath.Clean(to)
	if from == to || from == "." || !filepath.IsAbs(from) {
		return result
	}
	rebase := func(value string) string {
		if value == "" {
			return ""
		}
		relative, err := filepath.Rel(from, value)
		if err != nil || relative == ".." ||
			strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
			return value
		}
		return filepath.Join(to, relative)
	}
	for i := range result.Installations {
		rebaseInstallation(&result.Installations[i], rebase)
	}
	for i, finding := range result.Diagnostics {
		result.Diagnostics[i] = rebaseFinding(finding, rebase)
	}
	switch selection := result.Selection.(type) {
	case discovery.Selected:
		// A selection into the rebased slice is already correct in place.
		if selection.Installation != nil &&
			!installationIn(result.Installations, selection.Installation) {
			installation := *selection.Installation
			rebaseInstallation(&installation, rebase)
			selection.Installation = &installation
			result.Selection = selection
		}
	case discovery.AmbiguousSelection:
		for i := range selection.Matches {
			rebaseInstallation(&selection.Matches[i], rebase)
		}
		result.Selection = selection
	case discovery.UnmatchedSelection:
		for i := range selection.Observed {
			rebaseInstallation(&selection.Observed[i], rebase)
		}
		result.Selection = selection
	case discovery.MissingDeclaredSelection:
		for i := range selection.Installed {
			rebaseInstallation(&selection.Installed[i], rebase)
		}
		result.Selection = selection
	case discovery.InvalidSelection:
		for i := range selection.Candidates {
			rebaseInstallation(&selection.Candidates[i], rebase)
		}
		result.Selection = selection
	case nil, discovery.NoSelection, discovery.UnsupportedSelection:
	}
	return result
}

// installationIn reports whether target points into installations.
func installationIn(installations []discovery.Installation, target *discovery.Installation) bool {
	for i := range installations {
		if &installations[i] == target {
			return true
		}
	}
	return false
}

func rebaseInstallation(installation *discovery.Installation, rebase func(string) string) {
	installation.CorePath = rebase(installation.CorePath)
	for i := range installation.Files {
		installation.Files[i].Path = rebase(installation.Files[i].Path)
	}
}

func rebaseFinding(finding discovery.Finding, rebase func(string) string) discovery.Finding {
	switch typed := finding.(type) {
	case discovery.UnreadableFile:
		typed.Path = rebase(typed.Path)
		return typed
	case discovery.ConflictingIdentities:
		typed.Path = rebase(typed.Path)
		for i := range typed.Paths {
			typed.Paths[i] = rebase(typed.Paths[i])
		}
		return typed
	case discovery.InvalidIdentity:
		typed.Path = rebase(typed.Path)
		return typed
	case discovery.UnknownArtifact:
		typed.Path = rebase(typed.Path)
		return typed
	case discovery.ReceiptError:
		typed.Path = rebase(typed.Path)
		return typed
	case discovery.OwnershipError:
		typed.Path = rebase(typed.Path)
		return typed
	case discovery.ModifiedFile:
		typed.Path = rebase(typed.Path)
		return typed
	case discovery.AmbiguousInstallations, discovery.AutomaticSelection,
		discovery.MissingDeclaredInstallation, discovery.UnmanagedInstallation,
		discovery.UnmatchedInstallations:
	}
	return finding
}
