package completion

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/mclucy/lucy/document"
)

// readManifest decodes lucy.yaml for completion. A missing, unreadable, or
// non-regular target yields no document, so a FIFO or device never blocks the
// shell. Symlinks to regular files are fine because os.Stat follows them.
func readManifest(root string) (*document.Manifest, bool) {
	if !regularDocument(root, document.ManifestFilename) {
		return nil, false
	}
	manifest, err := document.ManifestFile(root).Read()
	if err != nil {
		return nil, false
	}
	return manifest, true
}

// readLock decodes lucy-lock.yaml for completion under the same guard as
// readManifest.
func readLock(root string) (*document.Lock, bool) {
	if !regularDocument(root, document.LockFilename) {
		return nil, false
	}
	lock, err := document.LockFile(root).Read()
	if err != nil {
		return nil, false
	}
	return lock, true
}

// documentState reports whether name exists in root and whether it is a
// regular file. Only a missing target counts as absent; a target that cannot
// be inspected counts as present but unusable, so callers never fall through
// to a less trustworthy document.
func documentState(root, name string) (exists, regular bool) {
	info, err := os.Stat(filepath.Join(root, name))
	switch {
	case err == nil:
		return true, info.Mode().IsRegular()
	case errors.Is(err, os.ErrNotExist):
		return false, false
	default:
		return true, false
	}
}

// regularDocument reports whether name in root is a regular file that is safe
// to open.
func regularDocument(root, name string) bool {
	exists, regular := documentState(root, name)
	return exists && regular
}
