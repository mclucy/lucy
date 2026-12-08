package filetrack

import (
	"bytes"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/mclucy/lucy/cas"
	"github.com/mclucy/lucy/internal/fsutil"
	"github.com/mclucy/lucy/internal/workspaceguard"
	"github.com/mclucy/lucy/internal/workspacewrite"
	"github.com/mclucy/lucy/log"
)

func capture(
	root string,
	files *os.Root,
	store *cas.Store,
	name string,
) (result workspacewrite.Image, resultErr error) {
	result = workspacewrite.Absent{}
	if err := workspacewrite.SafePath(root, name); err != nil {
		return result, err
	}
	info, err := files.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return result, nil
	}
	if err != nil {
		return result, err
	}
	if !info.Mode().IsRegular() {
		return result, fmt.Errorf("file %s is not a regular file", name)
	}
	file, err := files.Open(name)
	if err != nil {
		return result, err
	}
	defer func() { resultErr = errors.Join(resultErr, file.Close()) }()
	before, err := file.Stat()
	if err != nil {
		return result, err
	}
	object, err := store.Put(file, nil)
	if err != nil {
		return result, err
	}
	after, err := file.Stat()
	if err != nil {
		return result, err
	}
	if before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) {
		return result, fmt.Errorf(
			"file %s changed while taking its snapshot",
			name,
		)
	}
	return workspacewrite.Present{
		Digest: object.Digest,
		Mode:   workspacewrite.EffectiveInstallMode(info.Mode().Perm()),
	}, nil
}

func observe(files *os.Root, name string) (workspacewrite.Image, error) {
	return workspacewrite.ObserveImage(files, name, nil)
}

func storeBytes(
	store *cas.Store,
	data []byte,
	mode os.FileMode,
) (workspacewrite.Image, error) {
	object, err := store.Put(bytes.NewReader(data), nil)
	if err != nil {
		return nil, err
	}
	return workspacewrite.Present{
		Digest: object.Digest,
		Mode:   workspacewrite.EffectiveInstallMode(mode),
	}, nil
}

func imageReader(
	store *cas.Store,
	state workspacewrite.Image,
) (io.ReadCloser, error) {
	switch value := state.(type) {
	case workspacewrite.Absent:
		return nil, os.ErrNotExist
	case workspacewrite.Present:
		return store.Open(value.Digest)
	}
	return nil, fmt.Errorf("workspace image has no variant")
}

func imageMode(image workspacewrite.Image) uint32 {
	switch value := image.(type) {
	case workspacewrite.Absent:
		return 0
	case workspacewrite.Present:
		return value.Mode
	}
	return 0
}

func imageHash(image workspacewrite.Image) string {
	switch value := image.(type) {
	case workspacewrite.Absent:
		return ""
	case workspacewrite.Present:
		return value.Digest.String()
	}
	return ""
}

func imageWithMode(image workspacewrite.Image, mode uint32) workspacewrite.Image {
	switch value := image.(type) {
	case workspacewrite.Absent:
		return value
	case workspacewrite.Present:
		value.Mode = mode
		return value
	}
	return image
}

func imageFromHash(hash string, mode uint32) (workspacewrite.Present, error) {
	digest, err := cas.ParseDigest(hash)
	if err != nil {
		return workspacewrite.Present{}, err
	}
	return workspacewrite.Present{Digest: digest, Mode: mode}, nil
}

// appendReplacement records the transition from before to after. An unchanged
// file still records its before image: the transaction read it, so a write
// that happened during preparation must fail the commit instead of being
// silently accepted.
func appendReplacement(
	journal *workspacewrite.Journal,
	path string,
	before, after workspacewrite.Image,
) {
	switch value := after.(type) {
	case workspacewrite.Absent:
		switch before.(type) {
		case workspacewrite.Absent:
			journal.Entries = append(
				journal.Entries,
				workspacewrite.JournalEntry{
					Path:   path,
					Before: before,
					Effect: workspacewrite.Keep{},
				},
			)
		case workspacewrite.Present:
			journal.Entries = append(
				journal.Entries,
				workspacewrite.JournalEntry{
					Path:   path,
					Before: before,
					Effect: workspacewrite.Remove{},
				},
			)
		}
	case workspacewrite.Present:
		journal.Entries = append(
			journal.Entries,
			workspacewrite.JournalEntry{
				Path:   path,
				Before: before,
				Effect: workspacewrite.Replace{After: value},
			},
		)
	}
}

func marshalEvent(event Event) (string, error) {
	data, err := json.Marshal(event)
	if err != nil {
		return "", err
	}
	return string(append(data, '\n')), nil
}

// commit publishes the journal, applies every effect, verifies the published
// state, and only then moves the commit point. A failed apply rolls the journal
// back before returning. A failure after the commit point leaves the journal
// for the next operation to clean up and does not fail the transition.
func commit(
	root string,
	files *os.Root,
	store *cas.Store,
	journal *workspacewrite.Journal,
	logger *log.Logger,
) (resultErr error) {
	for _, entry := range journal.Entries {
		if err := checkBefore(files, entry); err != nil {
			return err
		}
	}
	if err := workspacewrite.PublishJournal(root, journal); err != nil {
		return err
	}
	failed := true
	defer func() {
		if !failed {
			return
		}
		persisted, err := workspacewrite.ReadJournal(root)
		if err != nil {
			resultErr = errors.Join(resultErr, err)
			return
		}
		if persisted == nil {
			return
		}
		replayErr := workspacewrite.ReplayJournal(root, persisted, logger)
		if persisted.Committed && replayErr == nil {
			// The commit point reached disk; the operation succeeded.
			resultErr = nil
			return
		}
		resultErr = errors.Join(resultErr, replayErr)
	}()
	for _, entry := range journal.Entries {
		if err := applyEntry(files, store, entry); err != nil {
			return err
		}
	}
	if err := verifyJournal(files, store, journal); err != nil {
		return err
	}
	journal.Committed = true
	if err := workspacewrite.PublishJournal(root, journal); err != nil {
		return err
	}
	failed = false
	if err := workspacewrite.CleanupCommittedJournal(files, journal); err != nil {
		// The commit point is on disk, so the transition holds; the next
		// operation finishes the cleanup through recovery.
		logger.Warn(err)
	}
	return nil
}

func applyEntry(
	files *os.Root,
	store *cas.Store,
	entry workspacewrite.JournalEntry,
) error {
	switch effect := entry.Effect.(type) {
	case workspacewrite.Replace:
		return applyReplace(files, store, entry, effect.After)
	case workspacewrite.Remove:
		return applyRemove(files, entry)
	case workspacewrite.Append:
		return applyAppend(files, store, entry, effect.Data)
	case workspacewrite.Keep:
		return nil
	}
	return fmt.Errorf("workspace journal entry %s has no effect", entry.Path)
}

func applyReplace(
	files *os.Root,
	store *cas.Store,
	entry workspacewrite.JournalEntry,
	after workspacewrite.Present,
) (resultErr error) {
	if workspacewrite.ImagesEqual(entry.Before, after) {
		return nil
	}
	if err := checkBefore(files, entry); err != nil {
		return err
	}
	reader, err := store.Open(after.Digest)
	if err != nil {
		return err
	}
	copyErr := fsutil.WriteRoot(
		files,
		entry.Path,
		reader,
		fsutil.WriteOptions{
			Mode:    os.FileMode(after.Mode),
			Replace: true,
			Check:   func() error { return checkBefore(files, entry) },
		},
	)
	return errors.Join(copyErr, reader.Close())
}

func applyRemove(
	files *os.Root,
	entry workspacewrite.JournalEntry,
) error {
	if err := checkBefore(files, entry); err != nil {
		return err
	}
	if err := files.Remove(entry.Path); err != nil &&
		!errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func applyAppend(
	files *os.Root,
	store *cas.Store,
	entry workspacewrite.JournalEntry,
	data string,
) error {
	if err := checkBefore(files, entry); err != nil {
		return err
	}
	var before []byte
	mode := os.FileMode(workspacewrite.EffectiveInstallMode(0o600))
	switch value := entry.Before.(type) {
	case workspacewrite.Absent:
	case workspacewrite.Present:
		mode = os.FileMode(value.Mode)
		reader, err := store.Open(value.Digest)
		if err != nil {
			return err
		}
		read, readErr := io.ReadAll(reader)
		closeErr := reader.Close()
		if err := errors.Join(readErr, closeErr); err != nil {
			return err
		}
		before = read
	}
	payload := make([]byte, 0, len(before)+len(data))
	payload = append(payload, before...)
	payload = append(payload, data...)
	return fsutil.WriteRoot(
		files,
		entry.Path,
		bytes.NewReader(payload),
		fsutil.WriteOptions{
			Mode:    mode,
			Replace: true,
			Check:   func() error { return checkBefore(files, entry) },
		},
	)
}

func checkBefore(files *os.Root, entry workspacewrite.JournalEntry) error {
	current, err := observe(files, entry.Path)
	if err != nil {
		return err
	}
	if !workspacewrite.ImagesEqual(current, entry.Before) {
		return fmt.Errorf(
			"file %s changed during operation preparation",
			entry.Path,
		)
	}
	return nil
}

func verifyJournal(
	files *os.Root,
	store *cas.Store,
	journal *workspacewrite.Journal,
) error {
	for _, entry := range journal.Entries {
		current, err := observe(files, entry.Path)
		if err != nil {
			return err
		}
		var expected workspacewrite.Image
		switch effect := entry.Effect.(type) {
		case workspacewrite.Replace:
			expected = effect.After
		case workspacewrite.Remove:
			expected = workspacewrite.Absent{}
		case workspacewrite.Append:
			appendImage, err := workspacewrite.AppendImage(
				entry.Before,
				effect.Data,
				store.Open,
			)
			if err != nil {
				return err
			}
			expected = appendImage
		case workspacewrite.Keep:
			expected = entry.Before
		}
		if !workspacewrite.ImagesEqual(current, expected) {
			return fmt.Errorf(
				"file %s changed before workspace commit",
				entry.Path,
			)
		}
	}
	return nil
}

// RecoverLocked replays the pending transaction journal. The caller must hold
// the shared workspace writer lock: recovery restores the images the journal
// describes, so only the lock owner can prove no publisher is live and no
// later read needs the unreplayed state.
func RecoverLocked(root string, logger *log.Logger) error {
	return workspaceguard.RecoverInstall(root, logger)
}
