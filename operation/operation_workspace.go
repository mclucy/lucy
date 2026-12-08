package operation

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	documentpkg "github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/filetrack"
	"github.com/mclucy/lucy/install"
	"github.com/mclucy/lucy/internal/fsutil"
	"github.com/mclucy/lucy/internal/workspacewrite"
)

// workspaceSession is one workspace opened under its writer lock with journal
// recovery applied. Documents are read on first use; a missing document is nil.
type workspaceSession struct {
	Root string
	lock *fsutil.FileLock

	manifest     *documentpkg.Manifest
	manifestRead bool
	manifestErr  error

	previous     *documentpkg.Lock
	previousRead bool
	previousErr  error

	pinnedDocuments install.WorkspaceDocuments
	pinned          bool
}

// withWorkspace runs fn while root's writer lock is held and journal recovery
// has completed. fn reads the documents it needs and releases the lock before
// handing the workspace to an installation that takes it itself.
func (s *Service) withWorkspace(
	root string,
	fn func(*workspaceSession) error,
) (resultErr error) {
	root, err := absoluteRoot(root)
	if err != nil {
		return err
	}
	writer, err := workspacewrite.Lock(root, s.logger)
	if err != nil {
		return err
	}
	session := &workspaceSession{Root: root, lock: writer}
	defer func() { resultErr = errors.Join(resultErr, session.release()) }()
	if err := filetrack.RecoverLocked(root, s.logger); err != nil {
		return err
	}
	return fn(session)
}

// manifestDocument returns the recovered manifest, nil when it is absent.
func (w *workspaceSession) manifestDocument() (*documentpkg.Manifest, error) {
	if w.manifestRead {
		return w.manifest, w.manifestErr
	}
	w.manifestRead = true
	w.manifest, w.manifestErr = documentpkg.ManifestFile(w.Root).Read()
	if errors.Is(w.manifestErr, os.ErrNotExist) {
		w.manifest, w.manifestErr = nil, nil
	}
	return w.manifest, w.manifestErr
}

// manifestRequired returns the recovered manifest and fails with the
// document's own read error when the workspace has none.
func (w *workspaceSession) manifestRequired() (*documentpkg.Manifest, error) {
	manifest, err := w.manifestDocument()
	if err != nil || manifest != nil {
		return manifest, err
	}
	// Repeat the read so a missing workspace reports the platform's
	// missing-file error naming lucy.yaml.
	return documentpkg.ManifestFile(w.Root).Read()
}

// previousDocument returns the recovered lock, nil when it is absent.
func (w *workspaceSession) previousDocument() (*documentpkg.Lock, error) {
	if w.previousRead {
		return w.previous, w.previousErr
	}
	w.previousRead = true
	w.previous, w.previousErr = documentpkg.LockFile(w.Root).Read()
	if errors.Is(w.previousErr, os.ErrNotExist) {
		w.previous, w.previousErr = nil, nil
	}
	return w.previous, w.previousErr
}

// documents returns both recovered declarations, decoded from the same capture
// that an apply checks, so a planner never publishes over bytes it did not
// read.
func (w *workspaceSession) documents() (*documentpkg.Manifest, *documentpkg.Lock, error) {
	documents, err := w.pin()
	if err != nil {
		return nil, nil, err
	}
	return documents.Decode()
}

// pin captures the manifest, lock, and receipt bytes this session observed.
// The first call captures; later calls return the same images.
func (w *workspaceSession) pin() (install.WorkspaceDocuments, error) {
	if w.pinned {
		return w.pinnedDocuments, nil
	}
	documents, err := install.CaptureWorkspaceDocuments(w.Root)
	if err != nil {
		return install.WorkspaceDocuments{}, err
	}
	w.pinnedDocuments = documents
	w.pinned = true
	return documents, nil
}

// release gives up the writer lock so an installation can take it. A second
// call is a no-op.
func (w *workspaceSession) release() error {
	if w.lock == nil {
		return nil
	}
	err := w.lock.Close()
	w.lock = nil
	return err
}

// absoluteRoot rejects a path the caller did not resolve. The command boundary
// expands home markers and joins its invocation directory.
func absoluteRoot(root string) (string, error) {
	if !filepath.IsAbs(root) {
		return "", fmt.Errorf("workspace path must be absolute: %q", root)
	}
	return filepath.Clean(root), nil
}
