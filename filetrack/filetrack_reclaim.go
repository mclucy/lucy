package filetrack

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/mclucy/lucy/cas"
	documentpkg "github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/internal/workspacewrite"
)

// Reclaimed counts content store objects that a sweep removed because no
// accepted state names them.
type Reclaimed struct {
	Objects int   `json:"objects,omitzero"`
	Bytes   int64 `json:"bytes,omitzero"`
}

// reclaimObjects deletes objects outside the reference set of history, the
// manifest, the lockfile, and any pending transaction. History never forgets a
// revision, so a digest that any event named stays revertible.
//
// own holds the objects this run stored for its own transaction images. They
// are swept like any other leftover but not counted: they are the run's working
// state, not garbage it inherited.
//
// Callers hold the workspace writer lock: no command can be between storing an
// object and recording it.
func reclaimObjects(root string, files *os.Root, store *cas.Store, own map[cas.Digest]struct{}) (Reclaimed, error) {
	var reclaimed Reclaimed
	removed, err := store.Sweep(func() (map[cas.Digest]struct{}, func() error, error) {
		referenced, err := references(root, files)
		return referenced, nil, err
	})
	for _, object := range removed {
		if _, counted := own[object.Digest]; counted {
			continue
		}
		reclaimed.Objects++
		reclaimed.Bytes += object.Size
	}
	return reclaimed, err
}

// references collects every digest that a command may open later. A malformed
// hash fails the sweep: an unknowable reference set must not authorize
// deletion.
func references(root string, files *os.Root) (map[cas.Digest]struct{}, error) {
	events, err := readHistory(root, false)
	if err != nil {
		return nil, err
	}
	referenced := make(map[cas.Digest]struct{})
	for _, event := range events {
		for _, change := range event.Changes {
			for _, state := range []*documentpkg.TrackedFile{change.Before, change.After} {
				if state != nil {
					if err := addHash(referenced, state.Hash()); err != nil {
						return nil, err
					}
				}
			}
			if err := addHash(referenced, change.BackupHash); err != nil {
				return nil, err
			}
		}
	}
	addDocument := func(name string, decode func(io.Reader) ([]documentpkg.TrackedFile, error)) error {
		reader, err := files.Open(name)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		declarations, decodeErr := decode(reader)
		if err := errors.Join(decodeErr, reader.Close()); err != nil {
			return err
		}
		for _, declaration := range declarations {
			if err := addHash(referenced, declaration.Hash()); err != nil {
				return err
			}
		}
		return nil
	}
	if err := addDocument(documentpkg.ManifestFilename, func(reader io.Reader) ([]documentpkg.TrackedFile, error) {
		manifest, err := documentpkg.DecodeManifest(reader)
		if err != nil {
			return nil, err
		}
		return manifest.Files, nil
	}); err != nil {
		return nil, err
	}
	if err := addDocument(documentpkg.LockFilename, func(reader io.Reader) ([]documentpkg.TrackedFile, error) {
		lock, err := documentpkg.DecodeLock(reader)
		if err != nil {
			return nil, err
		}
		return lock.Files, nil
	}); err != nil {
		return nil, err
	}
	if err := addPendingReferences(root, referenced); err != nil {
		return nil, err
	}
	return referenced, nil
}

// addPendingReferences keeps a transaction that recovery may still finish or
// roll back from losing the objects it names.
func addPendingReferences(root string, referenced map[cas.Digest]struct{}) error {
	journal, err := workspacewrite.ReadJournal(root)
	if err != nil || journal == nil {
		return err
	}
	for _, entry := range journal.Entries {
		if before, ok := entry.Before.(workspacewrite.Present); ok {
			referenced[before.Digest] = struct{}{}
		}
		switch effect := entry.Effect.(type) {
		case workspacewrite.Replace:
			referenced[effect.After.Digest] = struct{}{}
		case workspacewrite.Append:
			if entry.Path != historyName {
				continue
			}
			var event Event
			if err := json.Unmarshal([]byte(effect.Data), &event); err != nil {
				return fmt.Errorf("decode pending history event: %w", err)
			}
			if err := addChangeReferences(referenced, event.Changes); err != nil {
				return err
			}
		case workspacewrite.Remove, workspacewrite.Keep:
		}
	}
	return nil
}

func addDocumentReferences(
	files *os.Root,
	name string,
	decode func(io.Reader) ([]documentpkg.TrackedFile, error),
	referenced map[cas.Digest]struct{},
) error {
	reader, err := files.Open(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	declarations, decodeErr := decode(reader)
	closeErr := reader.Close()
	if err := errors.Join(decodeErr, closeErr); err != nil {
		return err
	}
	for _, declaration := range declarations {
		if err := addHash(referenced, declaration.Hash()); err != nil {
			return err
		}
	}
	return nil
}

func addChangeReferences(referenced map[cas.Digest]struct{}, changes []Change) error {
	for _, change := range changes {
		for _, state := range []*documentpkg.TrackedFile{change.Before, change.After} {
			if state == nil {
				continue
			}
			if err := addHash(referenced, state.Hash()); err != nil {
				return err
			}
		}
		if err := addHash(referenced, change.BackupHash); err != nil {
			return err
		}
	}
	return nil
}

func addHash(referenced map[cas.Digest]struct{}, hash string) error {
	if hash == "" {
		return nil
	}
	digest, err := cas.ParseDigest(hash)
	if err != nil {
		return err
	}
	referenced[digest] = struct{}{}
	return nil
}
