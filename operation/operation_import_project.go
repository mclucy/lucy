package operation

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/mclucy/lucy/bootstrap"
	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/install"
	"github.com/mclucy/lucy/receipt"
	"go.yaml.in/yaml/v4"
	"go.yaml.in/yaml/v4/plugin/aliasdata"
)

// inspect stops at the first payload entry. A preview needs neither a staging
// directory nor access to a registry, an artifact store or a runtime.
func (a *projectArchive) inspect(opts ImportOptions, source string) error {
	if err := a.readIndex(); err != nil {
		return err
	}
	var err error
	a.manifest, err = a.metadata(document.ManifestFilename, a.index.Bytes)
	if err != nil {
		return err
	}
	a.lock, err = a.metadata(document.LockFilename, a.index.Bytes-int64(len(a.manifest)))
	if err != nil {
		return err
	}
	a.payloadBytes = a.index.Bytes - int64(len(a.manifest)+len(a.lock))
	if a.index.Entries == 2 && a.payloadBytes != 0 {
		return errors.New("impossible file sizes in Lucy project index")
	}
	manifest, lock := new(document.Manifest), new(document.Lock)
	if err := a.decodeDocuments(manifest, lock); err != nil {
		// A decoder error can include the offending scalar or key.
		if !printableProjectText(err.Error()) {
			return errors.New("non-printable characters in Lucy project metadata")
		}
		return fmt.Errorf("invalid Lucy project: %w", err)
	}
	if len(lock.Files) > a.index.Entries-2 {
		return errors.New("Lucy project has fewer payloads than tracked files")
	}
	if err := checkProjectExpectations(opts, lock); err != nil {
		return err
	}
	name, err := document.NormalizeName(cmp.Or(opts.Name, manifest.Name, "server"))
	if err != nil {
		return fmt.Errorf("invalid workspace name: %w; use --name", err)
	}
	a.imported = &Imported{
		Workspace:   opts.Directory,
		Source:      source,
		Format:      "lucy",
		Name:        name,
		ServerFiles: a.index.Entries - 2,
		Minecraft:   string(lock.Server.Minecraft),
		Product:     string(lock.Server.Product),
		CoreVersion: string(lock.Server.CoreVersion),
		Core: &ImportCore{
			Filename:     lock.Server.Artifact.Filename,
			URL:          lock.Server.Artifact.URL,
			ExecutesCode: bootstrap.ExecutesCode(lock.Server.Bootstrap),
		},
		ManagedPackages: len(lock.Packages),
		DryRun:          opts.DryRun,
		NoInstall:       opts.NoInstall,
		Worlds:          a.index.Worlds,
		Manifest:        manifest,
		Lock:            lock,
	}
	if err := a.reservePaths(); err != nil {
		return err
	}
	// A workspace name is not part of the manifest fingerprint. No other
	// import option may change what the supplied lock answers.
	rename := manifest.Name != name
	manifest.Name = name
	if rename && !opts.DryRun {
		a.manifest, err = document.MergeYAML(a.manifest, manifest)
		if err != nil {
			return fmt.Errorf("name restored workspace: %w", err)
		}
	}
	return nil
}

// Reject aliases during YAML composition, before even a custom UnmarshalYAML
// method can decode a subtree with its own options. Load requires one document.
func (a *projectArchive) decodeDocuments(manifest *document.Manifest, lock *document.Lock) error {
	aliases, err := aliasdata.New(aliasdata.WithDisable(true))
	if err != nil {
		return err
	}
	strict := yaml.Options(yaml.WithKnownFields(), yaml.WithPlugin(aliases))
	if err := yaml.Load(a.manifest, manifest, strict); err != nil {
		return fmt.Errorf("read project manifest: %w", err)
	}
	// Normalization trims whitespace, including some terminal controls.
	for _, packages := range manifest.Server.Packages {
		if err := checkProjectReferences(packages); err != nil {
			return err
		}
	}
	if manifest.MCDR != nil {
		if err := checkProjectReferences(manifest.MCDR.Packages); err != nil {
			return err
		}
	}
	for _, file := range manifest.Files {
		if !printableProjectText(file.Path) {
			return errors.New("non-printable characters in tracked file path")
		}
	}
	if err := manifest.Normalize(); err != nil {
		return fmt.Errorf("read project manifest: %w", err)
	}
	if err := yaml.Load(a.lock, lock, strict); err != nil {
		return fmt.Errorf("read project lock: %w", err)
	}
	core := &lock.Server
	if !printableProjectText(string(core.Product), string(core.Minecraft), string(core.CoreVersion), core.Filename, core.URL) ||
		lock.MCDR != nil && !printableProjectText(string(lock.MCDR.Version)) {
		return errors.New("non-printable characters in project server metadata")
	}
	if err := lock.Validate(); err != nil {
		return fmt.Errorf("read project lock: %w", err)
	}
	return validateExportDocuments(manifest, lock)
}

func checkProjectExpectations(opts ImportOptions, lock *document.Lock) error {
	if want := opts.Expectation; want != nil {
		if want.Minecraft != "" && want.Minecraft != lock.Server.Minecraft {
			return errors.New("--minecraft does not match the Lucy project lock")
		}
		if want.Product != "" && want.Product != lock.Server.Product {
			return errors.New("--core does not match the Lucy project lock")
		}
		if want.CoreVersion != "" && want.CoreVersion != lock.Server.CoreVersion {
			return errors.New("--core-version does not match the Lucy project lock")
		}
	}
	if opts.MCDRVersion != "" && (lock.MCDR == nil || opts.MCDRVersion != string(lock.MCDR.Version)) {
		return errors.New("--mcdr-version does not match the Lucy project lock")
	}
	return nil
}

func checkProjectReferences(packages map[string]document.Requirement) error {
	for ref := range packages {
		if !printableProjectText(ref) {
			return errors.New("non-printable characters in project package reference")
		}
	}
	return nil
}

func (a *projectArchive) reservePaths() error {
	lock := a.imported.Lock
	outputs, err := receipt.ManagedPaths(lock)
	if err != nil {
		return err
	}
	a.paths = make(projectPaths, len(outputs)+len(lock.Files))
	for _, name := range outputs {
		if err := a.paths.add(name); err != nil {
			return err
		}
	}
	for _, file := range lock.Files {
		if err := a.addPayload(file.Path); err != nil {
			return err
		}
	}
	return nil
}

func (a *projectArchive) addPayload(name string) error {
	if err := validateProjectPath(name); err != nil {
		return err
	}
	if projectPackagePath(a.imported.Lock, name) {
		return fmt.Errorf("Lucy project contains an unmanaged package %q", name)
	}
	return a.paths.add(name)
}

func (s *Service) restoreProject(
	ctx context.Context,
	stage string,
	archive *projectArchive,
	opts ImportOptions,
) error {
	started := time.Now()
	opts.Trace.ReportPhaseStarted(importFilesPhase)
	names, err := archive.extract(ctx, stage)
	if err != nil {
		return fmt.Errorf("extract Lucy project: %w", err)
	}
	result := archive.imported
	opts.Trace.ReportPhase(install.PhaseInfo{
		Name:    importFilesPhase,
		Elapsed: time.Since(started),
		Count:   result.ServerFiles,
	})
	if opts.NoInstall {
		return ctx.Err()
	}
	mode := install.Converge{
		Manifest:     result.Manifest,
		Previous:     result.Lock,
		Trace:        opts.Trace,
		Locking:      install.LockedRefused,
		AllowPartial: opts.AllowPartial,
		Registration: install.Unregistered,
	}
	if err := pinWorkspaceDocuments(&mode.Basis, result.Manifest, result.Lock); err != nil {
		return err
	}
	if opts.BeforeInstall != nil {
		if err := opts.BeforeInstall(*result.Core); err != nil {
			return err
		}
	}
	installed, err := s.install.Sync(ctx, stage, mode)
	if err != nil {
		return fmt.Errorf("install locked Lucy project: %w", err)
	}
	result.Missing = installed.Missing
	result.Warnings = installed.Warnings
	for _, diagnostic := range installed.Diagnostics {
		result.Warnings = append(result.Warnings, diagnostic.Path+": "+diagnostic.Message)
	}
	if installed.PublishedLock {
		// Acquisition can add SHA-256 to a runtime pinned by another digest.
		result.Lock, err = document.LockFile(stage).Read()
		if err != nil {
			return err
		}
	}
	// Some bootstrap outputs are known only after installation. Check the
	// committed ownership before the stage becomes visible to the operator.
	recorded, err := receipt.Read(stage)
	if err != nil {
		return err
	}
	clear(archive.paths)
	for _, entry := range recorded.Entries {
		if err := archive.paths.add(entry.Path); err != nil {
			return err
		}
	}
	for _, name := range names {
		if err := archive.paths.add(name); err != nil {
			return err
		}
	}
	return ctx.Err()
}
