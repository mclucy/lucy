// Package artifactstore owns the durable per-user store for installed
// artifacts. It is separate from the network cache: entries survive cache
// expiration and clearing, and each registered workspace's lock retains the
// objects its installation pins.
package artifactstore

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/mclucy/lucy/cas"
	"github.com/mclucy/lucy/internal/appdata"
	"github.com/mclucy/lucy/internal/fsutil"
)

const (
	// DirectoryName is the artifact store's directory inside Lucy's per-user
	// data root.
	DirectoryName = "artifacts"

	operationsDirectoryName = "operations"
)

// Directory reports the per-user artifact store directory without creating it.
func Directory() (string, error) {
	root, err := appdata.Root()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, DirectoryName), nil
}

// Open opens the per-user store, creating its private namespaces when absent.
func Open() (*Store, error) {
	directory, err := Directory()
	if err != nil {
		return nil, fmt.Errorf("locate artifact store: %w", err)
	}
	return OpenAt(directory)
}

// OpenAt opens a store at an explicit directory. It creates the same private
// object, staging, and operation namespaces as the per-user store.
func OpenAt(directory string) (*Store, error) {
	content, err := cas.New(directory)
	if err != nil {
		return nil, fmt.Errorf("open artifact store: %w", err)
	}
	operations := filepath.Join(directory, operationsDirectoryName)
	if err := createOperations(operations); err != nil {
		return nil, errors.Join(fmt.Errorf("open artifact store operations: %w", err), content.Close())
	}
	snapshots := filepath.Join(directory, snapshotsDirectoryName)
	if err := createSnapshots(snapshots); err != nil {
		return nil, errors.Join(fmt.Errorf("open artifact store snapshots: %w", err), content.Close())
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

// createOperations creates the private directory that holds the operation gate
// and leases, separate from the content store's staging namespace.
func createOperations(directory string) error {
	if err := fsutil.MkdirAllPrivate(directory); err != nil {
		return err
	}
	info, err := os.Lstat(directory)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("operations namespace must be a regular directory")
	}
	return nil
}
