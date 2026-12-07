package artifactstore

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/mclucy/lucy/cas"
	"github.com/mclucy/lucy/internal/fsutil"
)

const (
	// DirectoryName is the artifact store's directory inside Lucy's per-user
	// data root.
	DirectoryName = "artifacts"

	operationsDirectoryName = "operations"
	snapshotsDirectoryName  = "snapshots"
)

// OpenAt opens a store at an explicit directory. It creates the same private
// object, staging, operation, and snapshot namespaces as the per-user store.
func OpenAt(directory string) (*Store, error) {
	content, err := cas.New(directory)
	if err != nil {
		return nil, fmt.Errorf("open artifact store: %w", err)
	}
	operations, err := createNamespace(directory, operationsDirectoryName, "operations")
	if err != nil {
		return nil, errors.Join(err, content.Close())
	}
	snapshots, err := createNamespace(directory, snapshotsDirectoryName, "snapshots")
	if err != nil {
		return nil, errors.Join(err, content.Close())
	}
	return &Store{content: content, operations: operations, snapshots: snapshots}, nil
}

// Store is the artifact store's content-addressed storage. Object names never
// carry a consumer's filename or extension; consumers give meaning to a digest
// through their locks.
type Store struct {
	content    *cas.Store
	operations string
	snapshots  string
}

// Close releases the content store's root.
func (s *Store) Close() error {
	return s.content.Close()
}

// Path reports the filesystem path of a published object. It does not check
// that the object exists.
func (s *Store) Path(digest cas.Digest) string {
	return s.content.Path(digest)
}

// Walk visits every published object once. Consumers must coordinate retention
// with their locks.
func (s *Store) Walk(visit func(cas.Object) error) error {
	return s.content.Walk(visit)
}

// Put publishes a stream at its digest address while checking the expected
// digest when one is supplied.
func (s *Store) Put(reader io.Reader, expected *cas.Digest) (cas.Object, error) {
	return s.content.Put(reader, expected)
}

// NewWriter starts a staged publication that the caller commits or aborts.
func (s *Store) NewWriter() (*cas.Writer, error) {
	return s.content.NewWriter()
}

// createNamespace creates the private directory that holds one store namespace
// and returns its path.
func createNamespace(directory, name, label string) (string, error) {
	path := filepath.Join(directory, name)
	if err := fsutil.MkdirAllPrivate(path); err != nil {
		return "", fmt.Errorf("open artifact store %s: %w", label, err)
	}
	info, err := os.Lstat(path)
	if err != nil {
		return "", fmt.Errorf("open artifact store %s: %w", label, err)
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("artifact store %s namespace must be a regular directory", label)
	}
	return path, nil
}

const (
	operationsLockName = "operations.lock"
	operationPrefix    = "operation-"
	operationSuffix    = ".lease"
)

// Lease marks one in-flight operation that may acquire artifacts before it has
// registered a workspace. It is global to the per-user store and survives
// process boundaries through a private file lock. Hold it from before the
// first artifact access through registration, installation, or planning so a
// collection sweep preserves bytes the operation is still using.
type Lease struct {
	file      *os.File
	lock      *fsutil.FileLock
	name      string
	closeOnce sync.Once
	closeErr  error
}

// AcquireLease creates and locks a unique operation lease. Lease creation is
// serialized by the same gate a collection uses, so a sweep either observes
// the lease before deleting or waits for the lease to exist.
func (s *Store) AcquireLease() (*Lease, error) {
	gate, err := fsutil.LockFile(s.operationPath(operationsLockName))
	if err != nil {
		return nil, fmt.Errorf("lock artifact store operations: %w", err)
	}
	defer func() { _ = gate.Close() }()
	for {
		name := s.operationPath(operationPrefix + rand.Text() + operationSuffix)
		file, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("create artifact store lease: %w", err)
		}
		lock, err := fsutil.LockOpenedFile(file, false)
		if err != nil {
			return nil, errors.Join(
				fmt.Errorf("lock artifact store lease: %w", err),
				os.Remove(name),
			)
		}
		return &Lease{file: file, lock: lock, name: name}, nil
	}
}

// Close releases the lease and removes its file. It is idempotent.
func (l *Lease) Close() error {
	if l == nil {
		return nil
	}
	l.closeOnce.Do(func() {
		var result error
		if l.lock != nil {
			result = l.lock.Close()
		}
		if l.file != nil && l.lock == nil {
			result = errors.Join(result, l.file.Close())
		}
		if err := os.Remove(l.name); err != nil && !errors.Is(err, os.ErrNotExist) {
			result = errors.Join(result, err)
		}
		l.closeErr = result
	})
	return l.closeErr
}

// beginCollection keeps the operation gate held through the sweep so
// operations wait to acquire artifacts until after the last removal.
func (s *Store) beginCollection() (*fsutil.FileLock, error) {
	gate, err := fsutil.LockFile(s.operationPath(operationsLockName))
	if err != nil {
		return nil, fmt.Errorf("lock artifact store operations: %w", err)
	}
	entries, err := os.ReadDir(s.operations)
	if err != nil {
		return nil, errors.Join(err, gate.Close())
	}
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, operationPrefix) || !strings.HasSuffix(name, operationSuffix) {
			continue
		}
		path := s.operationPath(name)
		if !entry.Type().IsRegular() {
			return nil, errors.Join(
				fmt.Errorf("artifact store operation lease %s is not a regular file", path),
				gate.Close(),
			)
		}
		file, err := os.OpenFile(path, os.O_RDWR, 0)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, errors.Join(err, gate.Close())
		}
		lock, lockErr := fsutil.LockOpenedFile(file, false)
		if errors.Is(lockErr, fsutil.ErrLocked) {
			return nil, errors.Join(
				errors.New("another Lucy operation is acquiring or using artifacts"),
				gate.Close(),
			)
		}
		if lockErr != nil {
			return nil, errors.Join(lockErr, gate.Close())
		}
		closeErr := lock.Close()
		removeErr := os.Remove(path)
		if closeErr != nil || removeErr != nil {
			return nil, errors.Join(closeErr, removeErr, gate.Close())
		}
	}
	return gate, nil
}

func (s *Store) operationPath(name string) string {
	return filepath.Join(s.operations, name)
}
