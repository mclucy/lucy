package install

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/mclucy/lucy/bootstrap"
	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/internal/fileidentity"
	"github.com/mclucy/lucy/internal/workspacewrite"
	"github.com/mclucy/lucy/log"
	"github.com/mclucy/lucy/receipt"
)

// commitMode names how a commit reconciles the receipt with the transaction.
//
//sumtype:decl
type commitMode interface{ isCommitMode() }

type (
	// reconcileCommit applies a staged tree, updates both fingerprints, and
	// prunes outputs the resolution no longer needs.
	reconcileCommit struct{}
	// metadataCommit publishes documents and carries the accepted ownership
	// ledger forward without walking a stage or pruning.
	metadataCommit struct{}
	// overlayCommit applies staged paths over the existing ledger, preserving
	// entries the stage does not mention.
	overlayCommit struct{}
)

func (reconcileCommit) isCommitMode() {}
func (metadataCommit) isCommitMode()  {}
func (overlayCommit) isCommitMode()   {}

var (
	commitReconcile = reconcileCommit{}
	commitMetadata  = metadataCommit{}
	commitOverlay   = overlayCommit{}
)

// stagedOutputPreserved reports whether a staged classification leaves any
// existing workspace file user-owned. Seeds and bootstrap-only tools never
// grant pruning authority.
func stagedOutputPreserved(out bootstrap.Output) bool {
	return out.Zone != bootstrap.ZoneManaged
}

// prunable reports whether reconcile may remove an accepted entry: the file
// was not restaged, is not tracked, carries no preserved policy, and belongs
// to an origin this commit governs.
func prunable(
	entry receipt.Entry,
	tracked map[string]bool,
	staged map[string]fileWrite,
	stagedOutputs map[string]bootstrap.Output,
	stagedBootstrap bool,
) (bool, error) {
	if tracked[strings.ToLower(entry.Path)] {
		return false, nil
	}
	if _, restaged := staged[entry.Path]; restaged {
		return false, nil
	}
	if out, classified := stagedOutputs[entry.Path]; classified &&
		stagedOutputPreserved(out) {
		return false, nil
	}
	switch entry.Origin.(type) {
	case receipt.Bootstrap:
		return stagedBootstrap, nil
	case receipt.Package, receipt.MCDR:
		return true, nil
	case nil:
		return false, fmt.Errorf(
			"missing entry origin for path %s; refusing implicit prune",
			entry.Path,
		)
	}
	return false, nil
}

// pruneTargets plans the accepted entries a reconcile removes. An entry whose
// file is already absent maps to nil. That absence stays a precondition: the
// journal plan and the pre-commit check fail if the path reappears, so a file
// that appears after planning is never silently dropped from the ledger. A
// present entry maps to the image observed now, which later steps recheck
// before the journal captures its before image.
func pruneTargets(
	root string,
	previous []receipt.Entry,
	tracked map[string]bool,
	staged map[string]fileWrite,
	stagedOutputs map[string]bootstrap.Output,
	stagedBootstrap bool,
	memo *fileidentity.Memo,
) (map[string]*workspacewrite.InstallImage, error) {
	files, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer files.Close()
	targets := make(map[string]*workspacewrite.InstallImage)
	for _, old := range previous {
		shouldPrune, err := prunable(
			old,
			tracked,
			staged,
			stagedOutputs,
			stagedBootstrap,
		)
		if err != nil {
			return nil, err
		}
		if !shouldPrune {
			continue
		}
		current, err := workspacewrite.ObserveInstallImageCached(files, old.Path, memo)
		if err != nil {
			if info, statErr := files.Lstat(old.Path); statErr == nil &&
				!info.Mode().IsRegular() {
				return nil, fmt.Errorf("owned output is not a regular file: %s", old.Path)
			}
			return nil, err
		}
		if current == nil {
			targets[old.Path] = nil
			continue
		}
		if !matchesReceipt(old, current) {
			return nil, fmt.Errorf("modified owned output cannot be pruned: %s", old.Path)
		}
		targets[old.Path] = current
	}
	return targets, nil
}

// installOutputExpectation is the image one path must hold at the commit
// point. compareMode is false when the receipt does not record permissions.
type installOutputExpectation struct {
	image       *workspacewrite.InstallImage
	compareMode bool
}

// verifyInstallOutputs checks the workspace at the commit point. A journaled
// write must hold its after image and a journaled prune must stay absent, so a
// path edited while the executor wrote another file is not mistaken for the
// bytes the transaction published. A path the executor skipped because it
// already matched is checked against its planned image. Entries the published
// receipt carries forward are checked against their accepted baselines. A
// restaged or pruned path is never compared with the baseline it replaced.
func verifyInstallOutputs(
	files *os.Root,
	entries []workspacewrite.JournalEntry,
	staged map[string]fileWrite,
	pruneExpected map[string]*workspacewrite.InstallImage,
	retained []receipt.Entry,
	memo *fileidentity.Memo,
) error {
	mutated := make(map[string]*workspacewrite.InstallImage, len(entries))
	for _, entry := range entries {
		// A nil after image records a journaled prune, so the same table
		// expresses "must hold these bytes" and "must stay absent".
		switch effect := entry.Effect.(type) {
		case workspacewrite.Replace:
			mutated[entry.Path] = workspacewrite.InstallImageOf(effect.After)
		case workspacewrite.Remove:
			mutated[entry.Path] = nil
		case workspacewrite.Append:
		case workspacewrite.Keep:
		}
	}
	expected := make(
		map[string]installOutputExpectation,
		len(staged)+len(pruneExpected)+len(retained),
	)
	for name, write := range staged {
		expected[name] = installOutputExpectation{
			image:       write.after,
			compareMode: true,
		}
	}
	for name, image := range pruneExpected {
		expected[name] = installOutputExpectation{
			image:       image,
			compareMode: true,
		}
	}
	for _, entry := range retained {
		if _, planned := expected[entry.Path]; planned {
			continue
		}
		expected[entry.Path] = installOutputExpectation{
			image:       receiptImage(entry),
			compareMode: entry.Mode != 0,
		}
	}
	names := make([]string, 0, len(expected))
	for name := range expected {
		names = append(names, name)
	}
	slices.Sort(names)
	_, err := runPool(context.Background(), len(names), installFileWorkers, func(index int) (bool, error) {
		name := names[index]
		want := expected[name]
		if after, journaled := mutated[name]; journaled {
			want = installOutputExpectation{image: after, compareMode: true}
		}
		current, err := workspacewrite.ObserveInstallImageCached(files, name, memo)
		if err != nil {
			return false, fmt.Errorf(
				"inspect installation output %s before commit: %w",
				name,
				err,
			)
		}
		if !workspacewrite.InstallImagesMatch(
			current,
			want.image,
			want.compareMode,
		) {
			return false, fmt.Errorf(
				"installation output %s changed before commit",
				name,
			)
		}
		return false, nil
	})
	return err
}

// commitInput is the state one installation commit reconciles.
type commitInput struct {
	root                string
	stage               string
	manifest            *document.Manifest
	lock                *document.Lock
	publishManifest     bool
	overwritePaths      map[string]bool
	stagedPackageHashes map[string]string
	stagedOutputs       map[string]bootstrap.Output
	mcdrOutputs         map[string]bootstrap.Output
	stagedBootstrap     bool
	mode                commitMode
	documents           WorkspaceDocuments
}

// applyCommit publishes the staged installation against documents the caller
// observed before the operation read or resolved anything, so an edit made
// after observation fails the transaction instead of being overwritten.
// stagedOutputs classifies every non-package file the stage is allowed to
// contain, including method bootstrap outputs validated before packages joined
// the stage and explicit wrapper outputs. mcdrOutputs identifies the subset
// produced by the MCDReforged wrapper so those entries carry their own receipt
// origin. stagedBootstrap reports whether the bootstrap contract ran for this
// operation; when false its established outputs are preserved and revalidated
// against the pinned receipt, so drift between the currency check and the
// commit aborts before anything is written. The commit never inspects the stage
// tree against the bootstrap contract, because that tree also contains package
// and wrapper files that are not bootstrap outputs.
func applyCommit(
	input commitInput,
	memo *fileidentity.Memo,
	logger *log.Logger,
) (FileChanges, error) {
	var reconcile, metadataOnly bool
	switch input.mode.(type) {
	case reconcileCommit:
		reconcile = true
	case metadataCommit:
		metadataOnly = true
	case overlayCommit:
	}
	root, stage, l := input.root, input.stage, input.lock
	previous := receipt.New()
	receiptPin, ok := input.documents.documents[receipt.Filename]
	if !ok {
		return FileChanges{}, fmt.Errorf("installation documents do not capture %s", receipt.Filename)
	}
	if receiptPin.image != nil {
		parsed, err := receipt.Decode(bytes.NewReader(receiptPin.raw))
		if err != nil {
			return FileChanges{}, err
		}
		previous = *parsed
	}
	if !input.stagedBootstrap {
		// The currency check that skipped bootstrap staging predates
		// package staging and downloads, so the outputs this commit
		// retains are revalidated here: a fingerprint carried forward
		// over drifted files would leave the receipt reporting a server
		// tree that no longer satisfies the contract.
		retained, err := bootstrapCurrent(context.Background(), root, l, &previous, memo, logger)
		if err != nil {
			return FileChanges{}, err
		}
		if !retained {
			return FileChanges{}, fmt.Errorf(
				"retained bootstrap outputs no longer satisfy the locked bootstrap contract; rerun the install to restage the server tree",
			)
		}
	}
	owned := map[string]receipt.Entry{}
	for _, entry := range previous.Entries {
		owned[entry.Path] = entry
	}
	next := receipt.New()
	nextIndex := make(map[string]int)
	packageByDest := make(map[string]string)
	if reconcile {
		bf, err := receipt.BootstrapFingerprint(l)
		if err != nil {
			return FileChanges{}, err
		}
		pf, err := receipt.PackageFingerprint(l)
		if err != nil {
			return FileChanges{}, err
		}
		if input.stagedBootstrap {
			next.BootstrapFingerprint = bf
		} else {
			next.BootstrapFingerprint = previous.BootstrapFingerprint
			next.SeedPaths = slices.Clone(previous.SeedPaths)
		}
		next.PackageFingerprint = pf
		if !input.stagedBootstrap {
			for _, entry := range previous.Entries {
				if _, bootstrap := entry.Origin.(receipt.Bootstrap); !bootstrap {
					continue
				}
				if out, classified := input.stagedOutputs[entry.Path]; classified &&
					stagedOutputPreserved(out) {
					continue
				}
				next.Entries = append(next.Entries, entry)
			}
		}
	} else {
		// Metadata-only publication carries the accepted ownership ledger
		// forward untouched. Overlay reconciliation updates only the staged
		// paths and preserves every other accepted entry.
		next.BootstrapFingerprint = previous.BootstrapFingerprint
		next.SeedPaths = slices.Clone(previous.SeedPaths)
		next.PackageFingerprint = previous.PackageFingerprint
		next.Entries = slices.Clone(previous.Entries)
	}
	if !metadataOnly {
		// A preserved bootstrap entry can also be restaged, for example a
		// wrapper regenerated on every package change. Merge by path so the
		// restaged bytes update the accepted baseline instead of producing a
		// duplicate entry, and refuse when the staged file claims a different
		// origin.
		for i, entry := range next.Entries {
			nextIndex[entry.Path] = i
		}
		for i := range l.Packages {
			p := &l.Packages[i]
			if !p.Enabled() {
				continue
			}
			dest, err := l.PackageDestination(p)
			if err != nil {
				continue
			}
			clean := filepath.ToSlash(filepath.Clean(dest))
			packageByDest[clean] = p.Artifact.Provider.String() + ":" + p.Artifact.ProjectID
		}
	}
	tracked := trackedPaths(l)
	staged := make(map[string]fileWrite)
	var seedPaths []string
	err := func() error {
		if metadataOnly {
			return nil
		}
		return filepath.WalkDir(stage, func(p string, e os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if e.IsDir() {
				return nil
			}
			relative, err := filepath.Rel(stage, p)
			if err != nil {
				return err
			}
			relative = filepath.ToSlash(relative)
			if err := document.SafeRelativePath(relative); err != nil {
				return err
			}
			out, classified := input.stagedOutputs[relative]
			if classified && out.Zone == bootstrap.ZoneBootstrapOnly {
				return nil
			}
			packageID, isPackage := packageByDest[relative]
			if classified && isPackage {
				return fmt.Errorf("staged output %s has both bootstrap and package origins", relative)
			}
			if !classified && !isPackage {
				return fmt.Errorf("staged output %s is not classified by the bootstrap or package plan", relative)
			}
			target := filepath.Join(root, relative)
			isSeed := classified && out.Zone == bootstrap.ZoneSeed
			runtimeOutput := classified && !isPackage && isManagedRuntimeOutput(out)
			if tracked[strings.ToLower(relative)] {
				if !isSeed {
					return fmt.Errorf("tracked file %s collides with managed runtime output", relative)
				}
				return nil
			}
			seedPresent := false
			if isSeed {
				seedInfo, err := os.Lstat(target)
				switch {
				case err == nil:
					if !seedInfo.Mode().IsRegular() {
						return fmt.Errorf("refuse non-regular seed output %s", relative)
					}
					seedPresent = true
				case !errors.Is(err, os.ErrNotExist):
					return err
				}
			}
			if isSeed && input.stagedBootstrap {
				seedPaths = append(seedPaths, relative)
			}
			if seedPresent {
				return nil
			}
			sha256 := out.SHA256
			if sha256 == "" {
				sha256 = input.stagedPackageHashes[relative]
			}
			if sha256 == "" {
				hashes, err := DigestFile(p, nil)
				if err != nil {
					return err
				}
				sha256 = hashes["sha256"]
			}
			info, err := e.Info()
			if err != nil {
				return err
			}
			fileMode := os.FileMode(0o644)
			if !isSeed {
				fileMode = info.Mode().Perm()
			}
			var base *workspacewrite.InstallImage
			displace := false
			observation, err := memo.ObservePath(target, nil)
			switch {
			case err != nil:
				return err
			case observation.Exists:
				if observation.Mode&os.ModeSymlink != 0 {
					return fmt.Errorf("refuse symlink output %s", relative)
				}
				if !observation.Regular {
					return fmt.Errorf("refuse non-regular output %s", relative)
				}
				current := workspacewrite.InstallImage{
					SHA256: observation.Hashes["sha256"],
					Mode:   workspacewrite.EffectiveInstallMode(observation.Mode.Perm()),
				}
				base = &current
				prior, isOwned := owned[relative]
				if !isOwned {
					switch {
					case !runtimeOutput && input.overwritePaths[relative]:
						logger.Debug(
							"overwriting unowned output",
							"path", relative,
							"reason", "overwrite requested",
						)
					case classified && !isPackage && strings.EqualFold(current.SHA256, sha256):
						// Retain the existing mode; adoption is not a replacement.
						fileMode = observation.Mode.Perm()
						logger.Debug(
							"adopting byte-identical unowned output",
							"path", relative,
							"sha256", current.SHA256,
						)
					case runtimeOutput:
						displace = true
					default:
						if isPackage {
							return fmt.Errorf("unowned output conflict: %s (rerun with --overwrite to replace it)", relative)
						}
						return fmt.Errorf(
							"unowned output conflict: %s (move the conflicting file before retrying bootstrap)",
							relative,
						)
					}
				} else if !matchesReceipt(prior, &current) {
					switch {
					case runtimeOutput:
						displace = true
					case input.overwritePaths[relative]:
						logger.Debug(
							"overwriting modified output",
							"path", relative,
							"reason", "overwrite requested",
						)
					default:
						return fmt.Errorf("modified owned output conflict: %s", relative)
					}
				}
			default:
				// The write's base stays nil so the planner records an absent
				// precondition instead of dropping the path.
			}
			if !isSeed {
				var origin receipt.Origin = receipt.Bootstrap{}
				if _, isMCDR := input.mcdrOutputs[relative]; isMCDR {
					origin = receipt.MCDR{}
				}
				if isPackage {
					if _, bootstrap := origin.(receipt.Bootstrap); !bootstrap {
						return fmt.Errorf(
							"staged output %s has both MCDR and package origins",
							relative,
						)
					}
					origin = receipt.Package{ID: packageID}
				}
				entry := receipt.Entry{
					Path:   relative,
					SHA256: sha256,
					Mode:   uint32(fileMode),
					Origin: origin,
				}
				if prior, exists := owned[relative]; exists && prior.Origin.Kind() != entry.Origin.Kind() {
					return fmt.Errorf(
						"staged output %s changes receipt origin from %s to %s",
						relative, prior.Origin.Kind(), entry.Origin.Kind(),
					)
				}
				if index, exists := nextIndex[relative]; exists {
					prior := next.Entries[index]
					if prior.Origin.Kind() != entry.Origin.Kind() {
						return fmt.Errorf(
							"staged output %s changes receipt origin from %s to %s",
							relative, prior.Origin.Kind(), entry.Origin.Kind(),
						)
					}
					next.Entries[index] = entry
				} else {
					nextIndex[relative] = len(next.Entries)
					next.Entries = append(next.Entries, entry)
				}
			}
			after := workspacewrite.InstallImage{
				SHA256: sha256,
				Mode:   workspacewrite.EffectiveInstallMode(fileMode),
			}
			staged[relative] = fileWrite{
				path:     relative,
				source:   p,
				base:     base,
				after:    &after,
				displace: displace,
			}
			return nil
		})
	}()
	if err != nil {
		return FileChanges{}, err
	}
	if reconcile && input.stagedBootstrap {
		slices.Sort(seedPaths)
		next.SeedPaths = seedPaths
	}
	var pruneExpected map[string]*workspacewrite.InstallImage
	if reconcile {
		pruneExpected, err = pruneTargets(
			root,
			previous.Entries,
			tracked,
			staged,
			input.stagedOutputs,
			input.stagedBootstrap,
			memo,
		)
		if err != nil {
			return FileChanges{}, err
		}
	}
	documentWrites, err := input.documents.documentWrites(
		documentCandidate{
			name: document.LockFilename, mode: 0o644, publish: true,
			snapshot: func() ([]byte, error) { return document.LockFile(root).Snapshot(l) },
			merge:    l.MergeBytes,
		},
		documentCandidate{
			name: receipt.Filename, mode: 0o600, publish: true,
			snapshot: next.Snapshot,
		},
		documentCandidate{
			name: document.ManifestFilename, mode: 0o644, publish: input.publishManifest,
			snapshot: func() ([]byte, error) { return document.ManifestFile(root).Snapshot(input.manifest) },
			merge:    input.manifest.MergeBytes,
		},
	)
	if err != nil {
		return FileChanges{}, err
	}
	actions := make([]fileAction, 0, len(staged)+len(documentWrites)+len(pruneExpected))
	for name, write := range staged {
		if installPathReserved(root, name) {
			return FileChanges{}, fmt.Errorf("staged output %s is reserved", name)
		}
		actions = append(actions, write)
	}
	actions = append(actions, documentWrites...)
	for name, expected := range pruneExpected {
		if installPathMatchesReserved(root, name, document.ManifestFilename) {
			return FileChanges{}, fmt.Errorf("installation receipt path %s is reserved", name)
		}
		actions = append(actions, filePrune{path: name, expected: expected})
	}
	// Verify every path the receipt will describe at the commit point: the
	// executor's journaled after images, planned paths it did not journal,
	// and accepted entries carried forward without restaging.
	verify := func(
		files *os.Root,
		entries []workspacewrite.JournalEntry,
	) error {
		return verifyInstallOutputs(
			files,
			entries,
			staged,
			pruneExpected,
			next.Entries,
			memo,
		)
	}
	applied, err := executeCommit(
		root,
		"installation",
		actions,
		input.documents,
		verify,
		memo,
		logger,
	)
	if err != nil {
		return FileChanges{}, err
	}
	counts := FileChanges{Displaced: []string{}}
	for _, entry := range applied {
		switch effect := entry.Effect.(type) {
		case workspacewrite.Replace:
			if _, restaged := staged[entry.Path]; !restaged {
				continue
			}
			before := workspacewrite.InstallImageOf(entry.Before)
			after := workspacewrite.InstallImageOf(effect.After)
			if before == nil {
				counts.Created++
			} else if entry.Displace || before.SHA256 != after.SHA256 {
				counts.Replaced++
			}
			if entry.Displace {
				counts.Displaced = append(counts.Displaced, entry.Path)
			}
		case workspacewrite.Remove:
			if _, pruned := pruneExpected[entry.Path]; pruned {
				counts.Removed++
			}
		case workspacewrite.Append:
		case workspacewrite.Keep:
		}
	}
	logger.Info(
		"installation committed",
		"root", root,
		"files", len(staged),
		"pruned", counts.Removed,
		"manifest-published", input.publishManifest,
	)
	return counts, nil
}
