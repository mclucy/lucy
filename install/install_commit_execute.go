package install

import (
	"bytes"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/mclucy/lucy/internal/fileidentity"
	"github.com/mclucy/lucy/internal/fsutil"
	"github.com/mclucy/lucy/internal/workspaceguard"
	"github.com/mclucy/lucy/internal/workspacewrite"
	"github.com/mclucy/lucy/linkmode"
	"github.com/mclucy/lucy/log"
)

// fileAction is one path a commit writes or removes.
//
//sumtype:decl
type fileAction interface{ isFileAction() }

// fileWrite creates or replaces a path. Exactly one of data and source
// supplies the bytes; source names a file outside the workspace, such as a
// staged output. base is the image the planner observed, and after is the
// image the write produces. Satisfying base is the write's precondition, not a
// description of what the path currently holds.
type fileWrite struct {
	path     string
	data     []byte
	source   string
	base     *workspacewrite.InstallImage
	after    *workspacewrite.InstallImage
	displace bool
}

// filePrune removes a path. A nil expected means the path was already absent
// at planning, so that absence stays a precondition instead of disappearing
// from the journal.
type filePrune struct {
	path     string
	expected *workspacewrite.InstallImage
}

func (fileWrite) isFileAction() {}
func (filePrune) isFileAction() {}

// commitVerify runs after every write and prune, before the commit point, and
// may refuse state the transaction would otherwise publish. Callers own their
// policy; the executor owns the journal, the rollback data, the pinned
// documents, and the recovery contract.
type commitVerify func(files *os.Root, entries []workspacewrite.JournalEntry) error

// executeCommit applies actions and returns the entries it mutated, sorted by
// path. The caller must hold the workspace writer lock and must replay any
// interrupted journal first.
func executeCommit(
	root, label string,
	actions []fileAction,
	documents WorkspaceDocuments,
	verify commitVerify,
	memo *fileidentity.Memo,
	logger *log.Logger,
) (applied []workspacewrite.JournalEntry, resultErr error) {
	slices.SortFunc(actions, func(left, right fileAction) int {
		return strings.Compare(actionPath(left), actionPath(right))
	})
	if len(actions) == 0 && verify == nil && documents.documents == nil {
		return nil, nil
	}
	files, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer func() { resultErr = errors.Join(resultErr, files.Close()) }()
	if len(actions) == 0 {
		return nil, runCommitVerify(files, documents, verify, actions, nil, memo)
	}
	if err := documents.verify(files, nil, memo); err != nil {
		return nil, err
	}
	names := make([]string, len(actions))
	for i := range actions {
		names[i] = actionPath(actions[i])
	}
	if err := rejectCommitPathAliases(root, label, names); err != nil {
		return nil, err
	}
	for _, name := range names {
		if installPathMatchesReserved(
			root, name, workspacewrite.JournalName,
		) {
			return nil, fmt.Errorf("%s path %s is reserved", label, name)
		}
	}
	backupRelative := ".lucy/rollback-" + rand.Text()
	backup := filepath.Join(root, filepath.FromSlash(backupRelative))
	if err := files.Mkdir(filepath.FromSlash(backupRelative), 0o700); err != nil {
		return nil, err
	}
	journalPublished := false
	defer func() {
		if journalPublished {
			return
		}
		if err := os.RemoveAll(backup); err != nil {
			logger.Debug(
				"could not remove the unused installation backup",
				"label", label,
				"error", err,
			)
		}
	}()
	journal := workspacewrite.Journal{
		Storage: workspacewrite.Directory{Path: backupRelative},
		Entries: make([]workspacewrite.JournalEntry, 0, len(actions)),
	}
	for _, action := range actions {
		entry, keep, err := journalEntry(files, root, label, backup, backupRelative, action)
		if err != nil {
			return nil, err
		}
		if keep {
			journal.Entries = append(journal.Entries, entry)
		}
	}
	if len(journal.Entries) == 0 {
		return nil, runCommitVerify(files, documents, verify, actions, nil, memo)
	}
	if err := workspacewrite.PublishJournal(root, &journal); err != nil {
		// AtomicWrite can return a sync error after the journal replacement was
		// published. Keep the backup while any journal remains, so recovery can
		// still verify and remove it.
		if _, statErr := os.Lstat(filepath.Join(root, workspacewrite.JournalName)); statErr == nil {
			journalPublished = true
		}
		return nil, err
	}
	journalPublished = true
	logger.Debug(
		label+" transaction journaled",
		"storage", backupRelative,
		"paths", len(journal.Entries),
	)
	mutations := make(map[string]workspacewrite.JournalEntry, len(journal.Entries))
	for _, entry := range journal.Entries {
		mutations[entry.Path] = entry
	}
	failed := true
	defer func() {
		if !failed {
			return
		}
		committed, _ := workspacewrite.JournalCommitted(root)
		resultErr = errors.Join(
			resultErr,
			workspaceguard.RecoverInstall(root, logger),
		)
		if committed && resultErr != nil {
			resultErr = &CommittedError{Err: fmt.Errorf(
				"%s committed; %w",
				label,
				resultErr,
			)}
		}
	}()
	for _, action := range actions {
		entry, mutated := mutations[actionPath(action)]
		if !mutated {
			continue
		}
		if _, prune := action.(filePrune); prune {
			if err := removeJournaled(files, label, entry, memo); err != nil {
				return nil, err
			}
			applied = append(applied, entry)
			continue
		}
		if err := writeJournaled(files, label, action.(fileWrite), entry, memo); err != nil {
			return nil, err
		}
		applied = append(applied, entry)
	}
	if err := runCommitVerify(files, documents, verify, actions, journal.Entries, memo); err != nil {
		return nil, err
	}
	journal.Committed = true
	if err := workspacewrite.PublishJournal(root, &journal); err != nil {
		return nil, err
	}
	failed = false
	if err := workspacewrite.CleanupCommittedJournal(files, &journal); err != nil {
		return nil, &CommittedError{Err: err}
	}
	return applied, nil
}

func actionPath(action fileAction) string {
	switch value := action.(type) {
	case fileWrite:
		return value.path
	case filePrune:
		return value.path
	}
	return ""
}

// journalEntry records one action's precondition and effect. keep reports
// whether the action changes anything; an unchanged write and an already
// absent prune are verified but not journaled.
func journalEntry(
	files *os.Root,
	root, label, backup, backupRelative string,
	action fileAction,
) (workspacewrite.JournalEntry, bool, error) {
	switch change := action.(type) {
	case filePrune:
		if err := workspacewrite.SafePath(root, change.path); err != nil {
			return workspacewrite.JournalEntry{}, false, err
		}
		before, err := workspacewrite.ObserveInstallImage(files, change.path)
		if err != nil {
			return workspacewrite.JournalEntry{}, false, err
		}
		if change.expected == nil {
			if before != nil {
				return workspacewrite.JournalEntry{}, false, fmt.Errorf(
					"absent owned output %s reappeared before pruning",
					change.path,
				)
			}
			return workspacewrite.JournalEntry{}, false, nil
		}
		if before == nil ||
			!workspacewrite.InstallImagesEqual(before, change.expected) {
			return workspacewrite.JournalEntry{}, false, fmt.Errorf(
				"modified or unowned output cannot be pruned: %s",
				change.path,
			)
		}
		if err := preserveInstallPreImage(
			files,
			backup,
			backupRelative,
			*before,
			filepath.Join(root, change.path),
		); err != nil {
			return workspacewrite.JournalEntry{}, false, err
		}
		beforeImage, err := workspacewrite.ImageOf(before)
		if err != nil {
			return workspacewrite.JournalEntry{}, false, err
		}
		return workspacewrite.JournalEntry{
			Path:   change.path,
			Before: beforeImage,
			Effect: workspacewrite.Remove{},
		}, true, nil
	case fileWrite:
		if err := workspacewrite.SafePath(root, change.path); err != nil {
			return workspacewrite.JournalEntry{}, false, err
		}
		before, err := workspacewrite.ObserveInstallImage(files, change.path)
		if err != nil {
			return workspacewrite.JournalEntry{}, false, err
		}
		if !workspacewrite.InstallImagesEqual(before, change.base) {
			return workspacewrite.JournalEntry{}, false, fmt.Errorf(
				"%s path %s changed while planning",
				label,
				change.path,
			)
		}
		if !change.displace && before != nil &&
			workspacewrite.InstallImagesEqual(before, change.after) {
			return workspacewrite.JournalEntry{}, false, nil
		}
		if before != nil {
			if err := preserveInstallPreImage(
				files,
				backup,
				backupRelative,
				*before,
				filepath.Join(root, change.path),
			); err != nil {
				return workspacewrite.JournalEntry{}, false, err
			}
		}
		beforeImage, err := workspacewrite.ImageOf(before)
		if err != nil {
			return workspacewrite.JournalEntry{}, false, err
		}
		afterImage, err := workspacewrite.ImageOf(change.after)
		if err != nil {
			return workspacewrite.JournalEntry{}, false, err
		}
		after, ok := afterImage.(workspacewrite.Present)
		if !ok {
			return workspacewrite.JournalEntry{}, false, fmt.Errorf(
				"installation write %s has no after image",
				change.path,
			)
		}
		return workspacewrite.JournalEntry{
			Path:     change.path,
			Before:   beforeImage,
			Effect:   workspacewrite.Replace{After: after},
			Displace: change.displace,
		}, true, nil
	}
	return workspacewrite.JournalEntry{}, false, fmt.Errorf("unknown file action")
}

func removeJournaled(
	files *os.Root,
	label string,
	entry workspacewrite.JournalEntry,
	memo *fileidentity.Memo,
) error {
	current, err := workspacewrite.ObserveInstallImageCached(
		files, entry.Path, memo,
	)
	if err != nil {
		return err
	}
	if !workspacewrite.InstallImagesEqual(
		current,
		workspacewrite.InstallImageOf(entry.Before),
	) {
		return fmt.Errorf(
			"%s output %s changed before pruning",
			label,
			entry.Path,
		)
	}
	if err := files.Remove(entry.Path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func writeJournaled(
	files *os.Root,
	label string,
	change fileWrite,
	entry workspacewrite.JournalEntry,
	memo *fileidentity.Memo,
) error {
	after := change.after
	if after == nil {
		return fmt.Errorf("%s output %s has no after image", label, change.path)
	}
	parent := filepath.Dir(change.path)
	if parent != "." {
		if err := files.MkdirAll(parent, 0o755); err != nil {
			return err
		}
	}
	options := fsutil.WriteOptions{
		Mode:    os.FileMode(after.Mode),
		Replace: true,
		Check:   installBeforeCheck(files, entry, memo),
	}
	if change.source != "" {
		// Stage files belong to this transaction alone, so a hardlink moves
		// one into the workspace without a copy. A stage file that is
		// itself a store link or clone keeps sharing the store content.
		// A mode change falls back to a clone or copy.
		return fsutil.WriteFileRoot(
			files,
			change.path,
			change.source,
			linkmode.Hardlink,
			options,
		)
	}
	return fsutil.WriteRoot(
		files,
		change.path,
		bytes.NewReader(change.data),
		options,
	)
}

// runCommitVerify runs the caller's policy and then rechecks pinned documents
// at the commit point. The document check intentionally runs last: caller
// verification may hash outputs for a while, and an edit made during that work
// must still fail the transaction. It runs even when the transaction journaled
// no changes, so a publication that writes nothing still revalidates what
// callers observed.
func runCommitVerify(
	files *os.Root,
	documents WorkspaceDocuments,
	verify commitVerify,
	actions []fileAction,
	entries []workspacewrite.JournalEntry,
	memo *fileidentity.Memo,
) error {
	if verify != nil {
		if err := verify(files, entries); err != nil {
			return err
		}
	}
	return documents.verify(files, actions, memo)
}

func installBeforeCheck(
	files *os.Root,
	entry workspacewrite.JournalEntry,
	memo *fileidentity.Memo,
) func() error {
	return func() error {
		current, err := workspacewrite.ObserveInstallImageCached(files, entry.Path, memo)
		if err != nil {
			return err
		}
		if !workspacewrite.InstallImagesEqual(
			current,
			workspacewrite.InstallImageOf(entry.Before),
		) {
			return fmt.Errorf(
				"installation output %s changed before publication",
				entry.Path,
			)
		}
		return nil
	}
}

// preserveInstallPreImage stores one complete content-addressed before image
// through a synced root-confined publish and verifies the copy. A failure here
// happens before the journal publishes, so the caller removes the unused
// backup directory.
func preserveInstallPreImage(
	files *os.Root,
	backupPath string,
	backupRelative string,
	image workspacewrite.InstallImage,
	source string,
) error {
	relative := filepath.Join(filepath.FromSlash(backupRelative), image.SHA256)
	if info, err := files.Lstat(relative); err == nil {
		if !info.Mode().IsRegular() {
			return fmt.Errorf(
				"installation pre-image %s is not a regular file",
				image.SHA256,
			)
		}
	} else if errors.Is(err, os.ErrNotExist) {
		input, err := os.Open(source)
		if err != nil {
			return err
		}
		copyErr := fsutil.WriteRoot(
			files,
			relative,
			input,
			fsutil.WriteOptions{Mode: 0o600, Replace: true},
		)
		closeErr := input.Close()
		if copyErr != nil || closeErr != nil {
			return errors.Join(copyErr, closeErr)
		}
	} else {
		return err
	}
	hashes, err := DigestFile(filepath.Join(backupPath, image.SHA256), nil)
	if err != nil {
		return err
	}
	if hashes["sha256"] != image.SHA256 {
		return fmt.Errorf("installation pre-image %s is incomplete", image.SHA256)
	}
	return nil
}
