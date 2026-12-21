package cas

import (
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/mclucy/lucy/internal/fsutil"
)

var (
	ErrCorrupt = errors.New("cas contents do not match their digest")
	ErrRead    = errors.New("cannot read cas contents")
)

// Store owns one private filesystem root; consumers keep their own metadata.
// Close it after its writers finish; open readers own their file handles.
// A Commit orders its writes with fsutil.Barrier, so a power loss before the
// next device flush leaves an object complete or missing, never partial.
type Store struct {
	root      *os.Root
	directory string
}

// New rejects a symlink store root and creates private object and staging
// namespaces.
func New(path string) (*Store, error) {
	if err := fsutil.MkdirAllPrivate(path); err != nil {
		return nil, fmt.Errorf("create cas root: %w", err)
	}
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, errors.Join(fmt.Errorf("cas root must be a regular directory"), err)
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, fmt.Errorf("open cas root: %w", err)
	}
	for _, name := range []string{"objects", "objects/sha256", "tmp"} {
		if err := root.Mkdir(name, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, errors.Join(err, root.Close())
		}
		if err := privateDirectory(root, name); err != nil {
			return nil, errors.Join(err, root.Close())
		}
	}
	return &Store{root: root, directory: path}, nil
}

// privateDirectory rejects a namespace that is a symbolic link or a file.
func privateDirectory(root *os.Root, name string) error {
	info, err := root.Lstat(name)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.Join(fmt.Errorf("invalid cas namespace %s", name), err)
	}
	return nil
}

func (s *Store) Close() error {
	return s.root.Close()
}

// Path reports the filesystem path of a published object. It does not check
// that the object exists; callers open it through their own filesystem view.
func (s *Store) Path(digest Digest) string {
	return filepath.Join(s.directory, filepath.FromSlash(ObjectPath(digest)))
}

func (s *Store) lock() (*fsutil.FileLock, error) {
	if info, err := s.root.Lstat("cas.lock"); err == nil && !info.Mode().IsRegular() {
		return nil, fmt.Errorf("cas lock must be a regular file")
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	file, err := s.root.OpenFile("cas.lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	return fsutil.LockOpenedFile(file, true)
}

// ObjectPath returns the slash-separated path relative to the store root.
// Read-only callers can locate an object without creating the store.
func ObjectPath(digest Digest) string {
	hex := digest.Hex()
	return "objects/sha256/" + hex[:2] + "/" + hex
}

// Open verifies the digest as the stream reaches EOF. Discard copied bytes on
// error.
func (s *Store) Open(digest Digest) (io.ReadCloser, error) {
	name := ObjectPath(digest)
	info, err := s.root.Lstat(name)
	if err != nil {
		return nil, fmt.Errorf("open cas object: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: object is not a regular file", ErrCorrupt)
	}
	file, err := s.root.Open(name)
	if err != nil {
		return nil, errors.Join(ErrRead, err)
	}
	return &verifiedReader{file: file, expected: digest, hash: sha256.New()}, nil
}

// Put computes the address while writing and never publishes a failed stream.
func (s *Store) Put(reader io.Reader, expected *Digest) (object Object, resultErr error) {
	writer, err := s.NewWriter()
	if err != nil {
		return object, err
	}
	defer func() { resultErr = errors.Join(resultErr, writer.Abort()) }()
	if _, err := io.Copy(writer, reader); err != nil {
		return object, fmt.Errorf("ingest cas contents: %w", err)
	}
	return writer.Commit(expected)
}

// Walk visits physical objects once. Consumers must coordinate retention with
// their metadata.
func (s *Store) Walk(visit func(Object) error) error {
	return fs.WalkDir(s.root.FS(), "objects/sha256", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		digest, err := ParseDigest("sha256:" + filepath.Base(name))
		if err != nil || filepath.ToSlash(name) != ObjectPath(digest) {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		return visit(Object{Digest: digest, Size: info.Size()})
	})
}

// Verify reads a published object to EOF and reports ErrCorrupt when its
// contents do not hash to digest.
func (s *Store) Verify(digest Digest) error {
	reader, err := s.Open(digest)
	if err != nil {
		return err
	}
	_, readErr := io.Copy(io.Discard, reader)
	return errors.Join(readErr, reader.Close())
}

// Remove is for consumer-approved reclamation, not automatic retention.
func (s *Store) Remove(digest Digest) (size int64, resultErr error) {
	lock, err := s.lock()
	if err != nil {
		return 0, err
	}
	defer func() { resultErr = errors.Join(resultErr, lock.Close()) }()
	return s.removeLocked(digest)
}

func (s *Store) removeLocked(digest Digest) (int64, error) {
	name := ObjectPath(digest)
	info, err := s.root.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if !info.Mode().IsRegular() {
		return 0, fmt.Errorf("refuse to remove non-regular cas object")
	}
	garbage := "tmp/gc-" + rand.Text()
	if err := fsutil.RenameRoot(s.root, name, garbage); err != nil {
		return 0, err
	}
	if err := s.removePrivateFile(garbage); err != nil {
		return 0, fmt.Errorf("remove reclaimed cas contents: %w", err)
	}
	return info.Size(), nil
}

// Sweep holds the store lock while plan determines the retained digests and
// locks the state those references came from, then removes every other object.
// No writer can publish from the moment the lock is acquired through the last
// removal, so an object published by an operation that started after plan has
// not run cannot be collected. plan may return a release function for state it
// locked; Sweep runs it before releasing the store lock. A nil reference set is
// rejected rather than read as "delete all", and a plan or enumeration error
// removes nothing. It returns the objects it removed, with their sizes.
func (s *Store) Sweep(plan func() (map[Digest]struct{}, func() error, error)) (removed []Object, resultErr error) {
	if plan == nil {
		return nil, fmt.Errorf("sweep requires a plan")
	}
	lock, err := s.lock()
	if err != nil {
		return nil, err
	}
	defer func() { resultErr = errors.Join(resultErr, lock.Close()) }()
	referenced, release, err := plan()
	if release != nil {
		defer func() { resultErr = errors.Join(resultErr, release()) }()
	}
	if err != nil {
		return nil, err
	}
	if referenced == nil {
		return nil, fmt.Errorf("sweep requires a reference set")
	}
	var objects []Object
	if err := s.Walk(func(object Object) error {
		objects = append(objects, object)
		return nil
	}); err != nil {
		return nil, err
	}
	var failures []error
	for _, object := range objects {
		if _, kept := referenced[object.Digest]; kept {
			continue
		}
		if _, err := s.removeLocked(object.Digest); err != nil {
			failures = append(failures, err)
			continue
		}
		removed = append(removed, object)
	}
	return removed, errors.Join(failures...)
}

// Cleanup removes only stages whose lease is no longer held by a writer.
func (s *Store) Cleanup() (resultErr error) {
	lock, err := s.lock()
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, lock.Close()) }()
	directory, err := s.root.Open("tmp")
	if err != nil {
		return err
	}
	entries, err := directory.ReadDir(-1)
	if closeErr := directory.Close(); err != nil || closeErr != nil {
		return errors.Join(err, closeErr)
	}
	for _, entry := range entries {
		if err := s.cleanupEntry(entry); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) cleanupEntry(entry fs.DirEntry) error {
	name := entry.Name()
	if strings.HasPrefix(name, "gc-") && entry.Type().IsRegular() {
		return s.removePrivateFile("tmp/" + name)
	}
	if !strings.HasPrefix(name, "stage-") {
		return nil
	}
	if data, ok := strings.CutSuffix(name, ".data"); ok {
		leaseName := "tmp/" + data + ".lease"
		if _, err := s.root.Lstat(leaseName); errors.Is(err, os.ErrNotExist) {
			return s.removePrivateFile("tmp/" + name)
		} else if err != nil {
			return err
		}
		return nil
	}
	lease, ok := strings.CutSuffix(name, ".lease")
	if !ok || !entry.Type().IsRegular() {
		return nil
	}
	leaseName := "tmp/" + name
	file, err := s.root.OpenFile(leaseName, os.O_RDWR, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	held, err := fsutil.LockOpenedFile(file, false)
	if errors.Is(err, fsutil.ErrLocked) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := held.Close(); err != nil {
		return err
	}
	for _, stale := range []string{"tmp/" + lease + ".data", leaseName} {
		if err := s.removePrivateFile(stale); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) removePrivateFile(name string) error {
	info, err := s.root.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("refuse non-regular cas cleanup path")
	}
	return s.root.Remove(name)
}

type verifiedReader struct {
	file     *os.File
	expected Digest
	hash     hash.Hash
	finished bool
	err      error
}

func (r *verifiedReader) Read(data []byte) (int, error) {
	if r.finished {
		return 0, r.err
	}
	count, err := r.file.Read(data)
	if count > 0 {
		r.hash.Write(data[:count])
	}
	if errors.Is(err, io.EOF) {
		r.finished = true
		var actual Digest
		r.hash.Sum(actual[:0])
		if actual != r.expected {
			r.err = fmt.Errorf("%w: expected %s, got %s", ErrCorrupt, r.expected.String(), actual.String())
		} else {
			r.err = io.EOF
		}
		return count, r.err
	}
	if err != nil {
		return count, errors.Join(ErrRead, err)
	}
	return count, nil
}

func (r *verifiedReader) Close() error {
	return r.file.Close()
}
