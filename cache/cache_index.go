package cache

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"os"

	"github.com/mclucy/lucy/cas"
	"github.com/mclucy/lucy/internal/fsutil"
)

const indexVersion = 3

type indexManifest struct {
	Version int            `json:"version"`
	Entries map[key]*Entry `json:"entries"`
}

// index holds the cache index in memory for one process. The snapshot file is
// replaced atomically under the cache file lock, so a reader sees a complete
// index or the previous one. A read only stats the snapshot and reloads when
// another process replaced it.
type index struct {
	path    string
	entries map[key]*Entry
	// info is the stat identity the in-memory state was loaded from.
	info os.FileInfo
}

func newIndex(path string) *index {
	return &index{path: path, entries: make(map[key]*Entry)}
}

// load brings the in-memory index up to date with the published snapshot. It
// runs under cache ownership when it may repair a broken index.
func (idx *index) load() (bool, error) {
	changed, err := idx.changed()
	if err != nil {
		return false, err
	}
	if !changed {
		return false, nil
	}
	repair, err := idx.loadSnapshot()
	if err != nil {
		return false, err
	}
	if repair {
		if err := idx.writeSnapshot(); err != nil {
			return false, err
		}
	}
	return repair, nil
}

// changed reports whether the published snapshot differs from the state this
// process holds. It only stats the file. A missing snapshot counts as a
// change, because a loaded index always has one.
func (idx *index) changed() (bool, error) {
	info, err := os.Stat(idx.path)
	if errors.Is(err, os.ErrNotExist) {
		return true, nil
	}
	if err != nil {
		return true, nil
	}
	return idx.info == nil || !sameFileStamp(info, idx.info), nil
}

// sameFileStamp matches the identity a file was loaded from against its
// current stat.
func sameFileStamp(current, cached os.FileInfo) bool {
	return cached != nil && current != nil &&
		os.SameFile(current, cached) &&
		current.Size() == cached.Size() &&
		current.ModTime().Equal(cached.ModTime())
}

// loadSnapshot replaces the in-memory entries with the published snapshot. A
// missing or malformed snapshot resets the index. An entry with an invalid
// record is dropped alone, so the other entries stay loaded.
func (idx *index) loadSnapshot() (bool, error) {
	file, err := os.Open(idx.path)
	if errors.Is(err, os.ErrNotExist) {
		idx.reset()
		return true, nil
	}
	if err != nil {
		return false, err
	}
	var manifest indexManifest
	decodeErr := json.UnmarshalRead(file, &manifest)
	info, statErr := file.Stat()
	closeErr := file.Close()
	if statErr != nil || closeErr != nil {
		return false, errors.Join(statErr, closeErr)
	}
	if decodeErr != nil || manifest.Version != indexVersion || manifest.Entries == nil {
		idx.reset()
		return true, nil
	}
	count := len(manifest.Entries)
	maps.DeleteFunc(manifest.Entries, func(k key, entry *Entry) bool {
		return !validEntry(k, entry)
	})
	idx.info = info
	idx.entries = manifest.Entries
	return len(idx.entries) != count, nil
}

func (idx *index) reset() {
	idx.entries = make(map[key]*Entry)
	idx.info = nil
}

func validEntry(k key, entry *Entry) bool {
	if entry == nil || entry.Size < 0 || entry.Kind > KindArtifact || entry.Key != string(k) {
		return false
	}
	digest, err := cas.ParseDigest(entry.ContentHash)
	return err == nil &&
		entry.Filename != "" &&
		sanitizeFilename(entry.Filename, digest.Hex()) == entry.Filename &&
		validIntegrity(entry.Integrity)
}

// writeSnapshot publishes the whole in-memory index in one atomic replace.
func (idx *index) writeSnapshot() error {
	data, err := json.Marshal(indexManifest{
		Version: indexVersion,
		Entries: idx.entries,
	})
	if err != nil {
		idx.info = nil
		return fmt.Errorf("encode cache index: %w", err)
	}
	if err := fsutil.AtomicWrite(idx.path, data, 0o600); err != nil {
		idx.info = nil
		return fmt.Errorf("publish cache index: %w", err)
	}
	idx.info, err = os.Stat(idx.path)
	return err
}

func (idx *index) get(k key) (*Entry, bool) {
	entry, ok := idx.entries[k]
	return entry, ok
}

func (idx *index) put(k key, entry *Entry) {
	idx.entries[k] = entry
}

func (idx *index) delete(k key) {
	delete(idx.entries, k)
}
