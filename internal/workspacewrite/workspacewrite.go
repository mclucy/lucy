// Package workspacewrite coordinates recoverable filesystem writes without
// runtime ownership policy.
package workspacewrite

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/mclucy/lucy/cas"
	"github.com/mclucy/lucy/internal/fileidentity"
	"github.com/mclucy/lucy/internal/fsutil"
	"github.com/mclucy/lucy/log"
)

const (
	// JournalName names the transaction journal that install and file tracking
	// share.
	JournalName = ".lucy/commit.yaml"

	// LockFileName names the writer lock inside the workspace state directory.
	LockFileName = "writer.lock"

	// DisplacedRoot holds one directory per committed installation that
	// replaced files it did not own or that were edited after it owned them.
	// Lucy never deletes this content; the user does.
	DisplacedRoot = ".lucy/displaced"

	// DisplacedIndexName names the index inside each installation directory
	// under DisplacedRoot.
	DisplacedIndexName = "index.yaml"

	// DisplacedFilesName names the directory that holds the displaced files
	// inside each installation directory. It keeps payload paths apart from
	// DisplacedIndexName.
	DisplacedFilesName = "files"
)

// Image describes the content state of one path.
//
//sumtype:decl
type Image interface{ isImage() }

// Absent means the path holds no entry.
type Absent struct{}

// Present names one file content and permission state.
type Present struct {
	Digest cas.Digest
	Mode   uint32
}

func (Absent) isImage()  {}
func (Present) isImage() {}

// Effect describes what a commit publishes at one path.
//
//sumtype:decl
type Effect interface{ isEffect() }

// Replace publishes After at the path.
type Replace struct{ After Present }

// Remove prunes the path.
type Remove struct{}

// Append adds Data after the before image contents.
type Append struct{ Data string }

// Keep publishes nothing; it records that the path must still hold Before.
type Keep struct{}

func (Replace) isEffect() {}
func (Remove) isEffect()  {}
func (Append) isEffect()  {}
func (Keep) isEffect()    {}

// InstallImage describes one content state of a path as install code observes
// and plans it. Journals use the typed Image union.
type InstallImage struct {
	SHA256 string `yaml:"sha256"`
	Mode   uint32 `yaml:"mode"`
}

// DisplacedFile records one file kept under DisplacedRoot. Path is the
// workspace path the file occupied and also its path below DisplacedFilesName
// in the installation directory.
type DisplacedFile struct {
	Path   string `yaml:"path"`
	SHA256 string `yaml:"sha256"`
	Mode   uint32 `yaml:"mode"`
}

// DisplacedIndex lists the files one installation displaced.
type DisplacedIndex struct {
	Files []DisplacedFile `yaml:"files"`
}

// RecoveryCleanupError reports a cleanup failure after the commit point.
// Installed files and documents stay in place.
type RecoveryCleanupError struct{ Err error }

func (e *RecoveryCleanupError) Error() string { return e.Err.Error() }

func (e *RecoveryCleanupError) Unwrap() error { return e.Err }

// Lock is shared by installation and explicit file operations. It reclaims
// staging that a killed publisher abandoned, which is safe only under the
// writer lock it takes, because that lock proves no publisher is live.
func Lock(root string, logger *log.Logger) (*fsutil.FileLock, error) {
	if err := SafePath(root, ".lucy"); err != nil {
		return nil, err
	}
	if err := fsutil.MkdirAllPrivate(filepath.Join(root, ".lucy")); err != nil {
		return nil, err
	}
	if err := SafePath(root, ".lucy/"+LockFileName); err != nil {
		return nil, err
	}
	lock, err := fsutil.TryLockFile(filepath.Join(root, ".lucy", LockFileName))
	if err != nil {
		if errors.Is(err, fsutil.ErrLocked) {
			return nil, fmt.Errorf("another Lucy operation owns this workspace: %w", err)
		}
		return nil, err
	}
	files, err := os.OpenRoot(root)
	if err != nil {
		return nil, errors.Join(err, lock.Close())
	}
	removed, sweepErr := fsutil.SweepStaging(files)
	closeErr := files.Close()
	if sweepErr != nil {
		logger.Warn(fmt.Errorf("reclaim stale staging files: %w", sweepErr))
	}
	for _, name := range removed {
		logger.Debug("removed stale staging file", "path", name)
	}
	if closeErr != nil {
		return nil, errors.Join(closeErr, lock.Close())
	}
	return lock.FlushOnClose(), nil
}

// SafePath rejects existing symlink components before root-confined IO.
func SafePath(root, relative string) error {
	if !filepath.IsLocal(relative) {
		return fmt.Errorf("output path must stay inside the workspace")
	}
	current := root
	for component := range strings.SplitSeq(filepath.Clean(relative), string(filepath.Separator)) {
		current = filepath.Join(current, component)
		info, err := os.Lstat(current)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("output path traverses symlink: %s", relative)
		}
	}
	return nil
}

// RemoveRoot persists disappearance from its original name. A leftover stays
// in the private .lucy/tmp directory.
func RemoveRoot(root *os.Root, relative string) error {
	if !filepath.IsLocal(relative) {
		return fmt.Errorf("output path must stay inside the workspace")
	}
	if _, err := root.Lstat(relative); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	if err := root.MkdirAll(".lucy/tmp", 0o700); err != nil {
		return err
	}
	garbage := ".lucy/tmp/removed-" + rand.Text()
	if err := fsutil.RenameRoot(root, relative, garbage); err != nil {
		return err
	}
	return root.Remove(garbage)
}

// ImageOf converts an install planning image into the journal image union.
func ImageOf(image *InstallImage) (Image, error) {
	if image == nil {
		return Absent{}, nil
	}
	digest, err := digestFromHex(image.SHA256)
	if err != nil {
		return nil, err
	}
	return Present{Digest: digest, Mode: image.Mode}, nil
}

// InstallImageOf converts a journal image into the install planning form. It
// returns nil for an absent path.
func InstallImageOf(image Image) *InstallImage {
	switch value := image.(type) {
	case Absent:
		return nil
	case Present:
		return &InstallImage{SHA256: value.Digest.Hex(), Mode: value.Mode}
	}
	return nil
}

// ImageDigest reports the content digest of a present image.
func ImageDigest(image Image) (cas.Digest, bool) {
	switch value := image.(type) {
	case Absent:
		return cas.Digest{}, false
	case Present:
		return value.Digest, true
	}
	return cas.Digest{}, false
}

// ImagesEqual reports whether two journal images match exactly.
func ImagesEqual(left, right Image) bool {
	return ImagesMatch(left, right, true)
}

// ImagesMatch reports whether current matches expected. When compareMode is
// false only content is compared; recovery uses that because some filesystems
// cannot represent the requested mode, so their own committed bytes must not
// be classified as an external edit.
func ImagesMatch(current, expected Image, compareMode bool) bool {
	currentPresent, currentOK := current.(Present)
	expectedPresent, expectedOK := expected.(Present)
	if !currentOK || !expectedOK {
		return currentOK == expectedOK
	}
	if currentPresent.Digest != expectedPresent.Digest {
		return false
	}
	return !compareMode || currentPresent.Mode == expectedPresent.Mode
}

// InstallImagesEqual reports whether two recorded states match exactly,
// including permission mode. Commit planning uses it to decide whether a
// publication would change anything.
func InstallImagesEqual(left, right *InstallImage) bool {
	return InstallImagesMatch(left, right, true)
}

// InstallImagesMatch reports whether current matches expected. When
// compareMode is false only content is compared; recovery uses that because
// some filesystems cannot represent the requested mode, so their own committed
// bytes must not be classified as an external edit. Planning that requires an
// exact answer uses InstallImagesEqual.
func InstallImagesMatch(
	current, expected *InstallImage,
	compareMode bool,
) bool {
	if current == nil || expected == nil {
		return current == nil && expected == nil
	}
	if current.SHA256 != expected.SHA256 {
		return false
	}
	return !compareMode || current.Mode == expected.Mode
}

// ObserveImage observes the content digest and effective permission mode of
// relative beneath files. An Absent image means the path is missing. A present
// non-regular path is an error because workspace images describe files.
func ObserveImage(
	files *os.Root,
	relative string,
	memo *fileidentity.Memo,
) (Image, error) {
	observation, err := memo.ObserveRoot(files, relative, nil)
	if err != nil {
		return nil, err
	}
	if !observation.Exists {
		return Absent{}, nil
	}
	if !observation.Regular {
		return nil, fmt.Errorf("path %s is not a regular file", relative)
	}
	digest, err := digestFromHex(observation.Hashes["sha256"])
	if err != nil {
		return nil, err
	}
	return Present{
		Digest: digest,
		Mode:   EffectiveInstallMode(observation.Mode.Perm()),
	}, nil
}

// ObserveInstallImage observes the content hash and effective permission mode
// of relative beneath files. A nil image with a nil error means the path is
// absent. A present non-regular path is an error because installation images
// describe files.
func ObserveInstallImage(files *os.Root, relative string) (*InstallImage, error) {
	return ObserveInstallImageCached(files, relative, nil)
}

// ObserveInstallImageCached observes relative through memo, so a file whose
// stat identity the memo already proved is not read again.
func ObserveInstallImageCached(
	files *os.Root,
	relative string,
	memo *fileidentity.Memo,
) (*InstallImage, error) {
	image, err := ObserveImage(files, relative, memo)
	if err != nil {
		return nil, err
	}
	return InstallImageOf(image), nil
}

// InstallBytesImage describes the content and effective permission mode that
// publishing data at mode produces.
func InstallBytesImage(data []byte, mode os.FileMode) *InstallImage {
	sum := sha256.Sum256(data)
	return &InstallImage{
		SHA256: hex.EncodeToString(sum[:]),
		Mode:   EffectiveInstallMode(mode),
	}
}

// EffectiveInstallMode reports the permission bits the platform exposes after
// a chmod to mode. Windows represents regular files as writable (0666) or
// read-only (0444); Unix preserves the requested bits.
func EffectiveInstallMode(mode os.FileMode) uint32 {
	if runtime.GOOS == "windows" {
		if mode&0o200 != 0 {
			return 0o666
		}
		return 0o444
	}
	return uint32(mode.Perm())
}

func digestFromHex(text string) (cas.Digest, error) {
	var digest cas.Digest
	if len(text) != hex.EncodedLen(len(digest)) {
		return digest, fmt.Errorf(
			"sha256 must be %d hex characters",
			hex.EncodedLen(len(digest)),
		)
	}
	if _, err := hex.Decode(digest[:], []byte(text)); err != nil {
		return digest, fmt.Errorf("sha256 is not hex: %w", err)
	}
	return digest, nil
}

// InstallPathsAlias reports whether two workspace-relative paths would resolve
// to the same filesystem entry. Existing shared entries are detected directly.
// Otherwise each case-differing component is checked against the filesystem of
// its parent directory, so a nested mount's semantics win over the workspace
// root's. An unprovable parent is treated as aliasing so callers refuse rather
// than risk data loss.
func InstallPathsAlias(root, left, right string) bool {
	leftInfo, leftErr := os.Lstat(filepath.Join(root, filepath.FromSlash(left)))
	rightInfo, rightErr := os.Lstat(filepath.Join(root, filepath.FromSlash(right)))
	if leftErr == nil && rightErr == nil && os.SameFile(leftInfo, rightInfo) {
		return true
	}
	leftParts := strings.Split(filepath.ToSlash(left), "/")
	rightParts := strings.Split(filepath.ToSlash(right), "/")
	if len(leftParts) != len(rightParts) {
		return false
	}
	prefix := ""
	for i := range leftParts {
		leftPart, rightPart := leftParts[i], rightParts[i]
		if leftPart == rightPart {
			prefix = nextInstallPrefix(prefix, leftPart)
			continue
		}
		if !strings.EqualFold(leftPart, rightPart) {
			return false
		}
		folded, known := installPrefixFoldsCase(root, prefix)
		if !known {
			return true
		}
		if !folded {
			return false
		}
		prefix = nextInstallPrefix(prefix, leftPart)
	}
	return true
}

func nextInstallPrefix(prefix, component string) string {
	if prefix == "" {
		return component
	}
	return prefix + "/" + component
}

func installPrefixFoldsCase(root, prefix string) (folded, known bool) {
	if prefix == "" {
		return installRootFoldsCase(root)
	}
	return installPathFoldsCase(
		root,
		filepath.Join(filepath.FromSlash(prefix), "case-probe"),
	)
}

// installPathFoldsCase reports whether the nearest existing parent directory
// of relative treats case variants as the same name. known is false when the
// directory has no usable entry to prove either behavior.
func installPathFoldsCase(root, relative string) (folded, known bool) {
	dir := filepath.Dir(filepath.FromSlash(relative))
	for {
		if dir == "." || dir == string(filepath.Separator) {
			return installRootFoldsCase(root)
		}
		absolute := filepath.Join(root, dir)
		info, err := os.Lstat(absolute)
		switch {
		case err == nil:
			if !info.IsDir() {
				return true, false
			}
			return installDirectoryFoldsCase(absolute)
		case errors.Is(err, os.ErrNotExist):
			parent := filepath.Dir(dir)
			if parent == dir {
				return installRootFoldsCase(root)
			}
			dir = parent
		default:
			return true, false
		}
	}
}

// installRootFoldsCase probes the workspace state directory, which the writer
// lock guarantees exists. A case variant of .lucy resolving to the same
// directory proves a case-insensitive root filesystem.
func installRootFoldsCase(root string) (folded, known bool) {
	lower, err := os.Lstat(filepath.Join(root, ".lucy"))
	if err != nil {
		return true, false
	}
	upper, err := os.Lstat(filepath.Join(root, ".LUCY"))
	switch {
	case err == nil:
		return os.SameFile(lower, upper), true
	case errors.Is(err, os.ErrNotExist):
		return false, true
	default:
		return true, false
	}
}

// installDirectoryFoldsCase probes one existing directory with one of its own
// entries. An entry whose case variant resolves to the same file proves a
// case-insensitive directory filesystem; a missing or distinct variant proves
// a case-sensitive one.
func installDirectoryFoldsCase(directory string) (folded, known bool) {
	entries, err := os.ReadDir(directory)
	if err != nil {
		return true, false
	}
	for _, entry := range entries {
		variant := flipNameCase(entry.Name())
		if variant == "" || variant == entry.Name() {
			continue
		}
		original, err := entry.Info()
		if err != nil {
			continue
		}
		probe, err := os.Lstat(filepath.Join(directory, variant))
		switch {
		case err == nil:
			return os.SameFile(original, probe), true
		case errors.Is(err, os.ErrNotExist):
			return false, true
		}
	}
	return true, false
}

// flipNameCase changes the case of the first ASCII letter in name.
func flipNameCase(name string) string {
	for i := range len(name) {
		switch {
		case name[i] >= 'a' && name[i] <= 'z':
			return name[:i] + string(name[i]-'a'+'A') + name[i+1:]
		case name[i] >= 'A' && name[i] <= 'Z':
			return name[:i] + string(name[i]-'A'+'a') + name[i+1:]
		}
	}
	return ""
}
