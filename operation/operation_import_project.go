package operation

import (
	"cmp"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/mclucy/lucy/bootstrap"
	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/install"
	"github.com/mclucy/lucy/internal/fileidentity"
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
	if a.index.Name != cmp.Or(manifest.Name, "server") || a.index.Packages != len(lock.Packages) ||
		a.index.Tracked != len(manifest.Files) {
		return errors.New("Lucy project index does not match the manifest and lock")
	}
	if err := checkProjectExpectations(opts, lock); err != nil {
		return err
	}
	name, err := document.NormalizeName(cmp.Or(opts.Name, a.index.Name))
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
	if opts.DryRun {
		a.imported.Review = reviewProjectDocuments(a.manifest, a.lock)
	} else if rename {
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
	if !printableProjectText(string(manifest.Server.Core.Product), string(manifest.Server.Minecraft)) {
		return errors.New("non-printable characters in project server product or Minecraft version")
	}
	if err := manifest.Normalize(); err != nil {
		return fmt.Errorf("read project manifest: %w", err)
	}
	if err := yaml.Load(a.lock, lock, strict); err != nil {
		return fmt.Errorf("read project lock: %w", err)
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

// Both sides of the archive boundary require pins that a locked install can
// replay. Embedded inputs obtain their integrity from the pinned parent.
func validateProjectArtifacts(lock *document.Lock) error {
	if !printableProjectText(string(lock.Server.Product), string(lock.Server.Minecraft), string(lock.Server.CoreVersion)) {
		return errors.New("non-printable characters in locked server product or version")
	}
	if lock.MCDR != nil && !printableProjectText(string(lock.MCDR.Version)) {
		return errors.New("non-printable characters in locked MCDR version")
	}
	if err := validateProjectArtifact(&lock.Server.Artifact); err != nil {
		return err
	}
	for i := range lock.Server.Inputs {
		input := &lock.Server.Inputs[i]
		if input.Embedded != "" {
			if !printableProjectText(string(input.Version)) {
				return errors.New("non-printable characters in embedded input version")
			}
			if !fs.ValidPath(input.Embedded) || strings.ContainsAny(input.Embedded, "\\:\x00") {
				return fmt.Errorf("invalid embedded project input %q", input.Embedded)
			}
			continue
		}
		if err := validateProjectArtifact(input); err != nil {
			return err
		}
	}
	for i := range lock.Packages {
		if err := validateProjectArtifact(&lock.Packages[i].Artifact); err != nil {
			return err
		}
	}
	return nil
}

func validateProjectArtifact(artifact *catalog.Artifact) error {
	if !printableProjectText(string(artifact.Version)) {
		return errors.New("non-printable characters in locked artifact version")
	}
	name := artifact.Filename
	if artifact.Embedded != "" || strings.Contains(name, "/") {
		return fmt.Errorf("invalid locked artifact %q", name)
	}
	if err := validateProjectPath(name); err != nil {
		return err
	}
	if artifact.URL != "" {
		if !printableProjectText(artifact.URL) {
			return fmt.Errorf("non-printable characters in download URL for locked artifact %q", name)
		}
		address, err := url.Parse(artifact.URL)
		if err != nil || address.Host == "" || (address.Scheme != "https" && address.Scheme != "http") {
			return fmt.Errorf("invalid download URL for locked artifact %q", name)
		}
	}
	pinned := false
	for algorithm, digest := range artifact.Hashes {
		hasher, err := fileidentity.NewHash(algorithm)
		if err != nil {
			return err
		}
		if digest == "" {
			continue
		}
		if len(digest) != hex.EncodedLen(hasher.Size()) {
			return fmt.Errorf("invalid %s digest for locked artifact %q", algorithm, name)
		}
		if _, err := hex.DecodeString(digest); err != nil {
			return fmt.Errorf("invalid %s digest for locked artifact %q: %w", algorithm, name, err)
		}
		pinned = true
	}
	if !pinned {
		return fmt.Errorf("locked artifact %q has no pinned digest", name)
	}
	return nil
}

func (a *projectArchive) reservePaths() error {
	lock := a.imported.Lock
	outputs, err := bootstrap.Outputs(lock.Server)
	if err != nil {
		return err
	}
	a.paths = make(projectPaths, len(outputs)+len(lock.Packages)+len(lock.Files))
	for _, name := range outputs {
		if err := a.paths.add(path.Join(lock.Server.Directory, name)); err != nil {
			return err
		}
	}
	if lock.MCDR != nil {
		if err := a.paths.add(path.Join(lock.MCDR.Directory, "run-mcdr.sh")); err != nil {
			return err
		}
	}
	for i := range lock.Packages {
		pkg := &lock.Packages[i]
		if !pkg.Enabled() {
			continue
		}
		destination, err := lock.PackageDestination(pkg)
		if err != nil {
			return err
		}
		if err := a.paths.add(filepath.ToSlash(destination)); err != nil {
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
	result.Review, err = reviewProject(ctx, stage, names)
	if err != nil {
		return err
	}
	mode := install.Converge{
		Manifest:     result.Manifest,
		Previous:     result.Lock,
		Trace:        opts.Trace,
		Locking:      install.LockedRefused,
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
