// Package workspacewrite coordinates recoverable filesystem writes without runtime ownership policy.
package workspacewrite

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/mclucy/lucy/internal/fileidentity"
	"github.com/mclucy/lucy/internal/fsutil"
	"github.com/mclucy/lucy/log"
	"go.yaml.in/yaml/v4"
)

const (
	InstallJournalName = ".lucy/commit.yaml"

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

// InstallImage describes one content state of a path. A nil image means the
// path is absent.
type InstallImage struct {
	SHA256 string `yaml:"sha256"`
	Mode   uint32 `yaml:"mode"`
}

// InstallJournalEntry records the before and after content and permission
// state of one path that a commit may touch. A nil Before marks a path the
// commit creates; a nil After marks a path the commit prunes. Content hashes
// and modes identify whether recovery may reverse the transition; Mode also
// supplies the permissions to restore. Displace keeps the Before content under
// DisplacedRoot once the commit point passes; it requires a Before image.
type InstallJournalEntry struct {
	Path     string        `yaml:"path"`
	Before   *InstallImage `yaml:"before,omitempty"`
	After    *InstallImage `yaml:"after,omitempty"`
	Displace bool          `yaml:"displace,omitempty"`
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

// InstallJournal is the installation rollback record. Backup is relative to
// the workspace root, so moving the workspace keeps it valid. Committed marks
// the commit point. Recovery preserves displaced files and removes the rollback
// data without changing installed files.
type InstallJournal struct {
	Backup    string                `yaml:"backup"`
	Committed bool                  `yaml:"committed,omitempty"`
	Entries   []InstallJournalEntry `yaml:"entries"`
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

// InactivityCheck reports an error when a server still runs at a workspace
// location. Recovery supplies one to ReplayInstallJournal so replay cannot
// mutate state without proving inactivity first.
type InactivityCheck func(root, during string) error

// ReplayInstallJournal rewrites the state recorded by a previously detected
// installation journal. The caller must hold the workspace writer lock, and
// guard is mandatory: replay fails closed on a nil guard and checks inactivity
// after journal existence and before any mutation.
// workspaceguard.RecoverInstall is the supported entry point.
func ReplayInstallJournal(
	root string,
	journal *InstallJournal,
	logger *log.Logger,
	guard InactivityCheck,
) (resultErr error) {
	if journal == nil {
		return errors.New("installation recovery requires a journal")
	}
	if guard == nil {
		return errors.New("installation recovery requires an inactivity guard")
	}
	if err := guard(root, "recovering an interrupted installation"); err != nil {
		return err
	}
	files, err := os.OpenRoot(root)
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, files.Close()) }()
	journalPath := filepath.Join(root, InstallJournalName)
	if journal.Committed {
		logger.Info(
			"finishing cleanup of a committed installation transaction",
			"path", journalPath,
		)
		if err := CleanupCommittedInstall(files, journal); err != nil {
			return err
		}
		logger.Info(
			"installation transaction cleanup completed",
			"root", root,
			"journal", journalPath,
		)
		return nil
	}
	backup, err := installJournalBackup(root, journal.Backup)
	if err != nil {
		return err
	}
	if err := validateInstallJournal(root, journal); err != nil {
		return err
	}
	logger.Info(
		"recovering an interrupted installation transaction",
		"path", journalPath,
		"paths", len(journal.Entries),
	)
	plan := make([]InstallJournalEntry, 0, len(journal.Entries))
	refused := make([]string, 0)
	for _, entry := range journal.Entries {
		current, err := ObserveInstallImage(files, filepath.FromSlash(entry.Path))
		if err != nil {
			return err
		}
		switch classifyInstallEntry(current, entry.Before, entry.After) {
		case installEntryUnapplied:
			continue
		case installEntryApplied:
			if err := checkInstallPreImage(files, backup, entry); err != nil {
				return err
			}
			plan = append(plan, entry)
		default:
			refused = append(refused, entry.Path)
		}
	}
	if len(refused) > 0 {
		return fmt.Errorf(
			"installation recovery refused paths edited after the interruption in %s; keep the journal and resolve these edits: %s",
			journalPath, strings.Join(refused, ", "),
		)
	}
	for _, entry := range plan {
		if err := restoreInstallEntry(files, backup, entry); err != nil {
			return err
		}
	}
	if err := files.RemoveAll(backup); err != nil {
		return err
	}
	if err := RemoveRoot(files, InstallJournalName); err != nil {
		return err
	}
	logger.Info(
		"installation transaction recovered",
		"root", root,
		"journal", journalPath,
	)
	return nil
}

// InstallJournalCommitted reports whether a pending installation journal
// reached its commit point. It is a read-only query for a committing caller
// whose committed-marker publication reported an error after the atomic
// replacement may already have happened.
func InstallJournalCommitted(root string) (bool, error) {
	journal, err := ReadInstallJournal(root)
	if err != nil {
		return false, err
	}
	return journal != nil && journal.Committed, nil
}

// ReadInstallJournal strictly decodes the pending installation journal. A nil
// journal with a nil error means the workspace has no interrupted installation.
// The caller must hold the workspace writer lock before using it as recovery
// input.
func ReadInstallJournal(root string) (*InstallJournal, error) {
	if err := SafePath(root, InstallJournalName); err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(filepath.Join(root, InstallJournalName))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var journal InstallJournal
	loader, err := yaml.NewLoader(bytes.NewReader(raw), yaml.WithKnownFields())
	if err != nil {
		return nil, fmt.Errorf("decode installation journal: %w", err)
	}
	if err := loader.Load(&journal); err != nil {
		return nil, fmt.Errorf("decode installation journal: %w", err)
	}
	var extra any
	if err := loader.Load(&extra); err != io.EOF {
		if err == nil {
			return nil, fmt.Errorf("installation journal must contain one YAML document")
		}
		return nil, fmt.Errorf("decode installation journal tail: %w", err)
	}
	return &journal, nil
}

// installJournalBackup returns the workspace-relative rollback directory.
// Journals never carry an absolute path or an alias outside .lucy.
func installJournalBackup(root, backup string) (string, error) {
	relative := filepath.Clean(filepath.FromSlash(backup))
	if !filepath.IsLocal(relative) ||
		filepath.ToSlash(relative) != backup ||
		filepath.Dir(relative) != ".lucy" ||
		!strings.HasPrefix(filepath.Base(relative), "rollback-") {
		return "", fmt.Errorf("invalid installation rollback directory")
	}
	if err := SafePath(root, relative); err != nil {
		return "", err
	}
	return relative, nil
}

func validateInstallJournal(root string, journal *InstallJournal) error {
	folded := map[string][]string{}
	for _, entry := range journal.Entries {
		if journal.Committed && !entry.Displace {
			continue
		}
		if entry.Path == "" || entry.Path == "." || !filepath.IsLocal(filepath.FromSlash(entry.Path)) {
			return fmt.Errorf("invalid installation journal path %q", entry.Path)
		}
		if filepath.ToSlash(filepath.Clean(filepath.FromSlash(entry.Path))) != entry.Path {
			return fmt.Errorf("installation journal path %q is not canonical", entry.Path)
		}
		if entry.Path == InstallJournalName ||
			(strings.EqualFold(entry.Path, InstallJournalName) &&
				InstallPathsAlias(root, InstallJournalName, entry.Path)) {
			return fmt.Errorf("installation journal cannot record itself")
		}
		key := strings.ToLower(entry.Path)
		for _, prior := range folded[key] {
			if InstallPathsAlias(root, prior, entry.Path) {
				return fmt.Errorf(
					"installation journal paths %q and %q alias the same filesystem entry",
					prior, entry.Path,
				)
			}
		}
		folded[key] = append(folded[key], entry.Path)
		if entry.Displace && entry.Before == nil {
			return fmt.Errorf("installation journal path %q has no before image to displace", entry.Path)
		}
		if entry.Before == nil && entry.After == nil {
			return fmt.Errorf(
				"installation journal path %q has neither before nor after image",
				entry.Path,
			)
		}
		for _, image := range []*InstallImage{entry.Before, entry.After} {
			if image == nil {
				continue
			}
			if err := validateInstallImage(image); err != nil {
				return fmt.Errorf(
					"invalid installation journal image for %s: %w",
					entry.Path, err,
				)
			}
		}
		if !journal.Committed {
			if err := SafePath(root, filepath.FromSlash(entry.Path)); err != nil {
				return err
			}
		}
	}
	return nil
}

func validateInstallImage(image *InstallImage) error {
	if len(image.SHA256) != sha256.Size*2 {
		return fmt.Errorf("sha256 must be %d hex characters", sha256.Size*2)
	}
	if _, err := hex.DecodeString(image.SHA256); err != nil {
		return fmt.Errorf("sha256 is not hex: %w", err)
	}
	if image.Mode&^uint32(0o777) != 0 {
		return fmt.Errorf("mode %#o has non-permission bits", image.Mode)
	}
	return nil
}

// CleanupCommittedInstall preserves displaced files before removing the
// rollback backup and its journal. The caller must hold the workspace writer
// lock and must have published the committed journal.
func CleanupCommittedInstall(files *os.Root, journal *InstallJournal) error {
	if !journal.Committed {
		return errors.New("installation cleanup requires a committed journal")
	}
	if err := cleanupCommittedInstall(files, journal); err != nil {
		return &RecoveryCleanupError{Err: fmt.Errorf("installation committed; %w", err)}
	}
	return nil
}

func cleanupCommittedInstall(files *os.Root, journal *InstallJournal) error {
	backup, err := installJournalBackup(files.Name(), journal.Backup)
	if err != nil {
		return err
	}
	if err := validateInstallJournal(files.Name(), journal); err != nil {
		return err
	}
	if err := preserveDisplacedInstallFiles(files, backup, journal.Entries); err != nil {
		return fmt.Errorf("preserve displaced files: %w", err)
	}
	if err := files.RemoveAll(backup); err != nil {
		return fmt.Errorf("remove rollback backup %s: %w", backup, err)
	}
	if err := RemoveRoot(files, InstallJournalName); err != nil {
		return fmt.Errorf("remove transaction journal: %w", err)
	}
	return nil
}

func preserveDisplacedInstallFiles(files *os.Root, backup string, entries []InstallJournalEntry) error {
	index := DisplacedIndex{}
	var directory string
	for _, entry := range entries {
		if !entry.Displace {
			continue
		}
		if directory == "" {
			id := strings.TrimPrefix(filepath.Base(backup), "rollback-")
			if id == "." || !filepath.IsLocal(id) {
				return fmt.Errorf("invalid displacement directory name %q", id)
			}
			directory = filepath.Join(DisplacedRoot, id)
		}
		target := filepath.Join(directory, DisplacedFilesName, filepath.FromSlash(entry.Path))
		if err := preserveDisplacedInstallFile(files, backup, target, entry); err != nil {
			return fmt.Errorf("displace %s: %w", entry.Path, err)
		}
		index.Files = append(index.Files, DisplacedFile{
			Path:   entry.Path,
			SHA256: entry.Before.SHA256,
			Mode:   entry.Before.Mode,
		})
	}
	if len(index.Files) == 0 {
		return nil
	}
	raw, err := yaml.Dump(index)
	if err != nil {
		return fmt.Errorf("encode displacement index: %w", err)
	}
	target := filepath.Join(directory, DisplacedIndexName)
	if err := fsutil.WriteRoot(
		files,
		target,
		bytes.NewReader(raw),
		fsutil.WriteOptions{Mode: 0o600, Replace: true},
	); err != nil {
		return fmt.Errorf("write displacement index: %w", err)
	}
	return nil
}

func preserveDisplacedInstallFile(
	files *os.Root,
	backup, target string,
	entry InstallJournalEntry,
) error {
	if err := SafePath(files.Name(), target); err != nil {
		return err
	}
	current, err := ObserveInstallImage(files, target)
	if err != nil {
		return err
	}
	if current != nil {
		if current.SHA256 != entry.Before.SHA256 {
			return fmt.Errorf("displaced file %s does not match its before image", target)
		}
		return nil
	}
	if err := checkInstallPreImage(files, backup, entry); err != nil {
		return err
	}
	source, err := files.Open(filepath.Join(backup, entry.Before.SHA256))
	if err != nil {
		return err
	}
	hasher := sha256.New()
	check := func() error {
		if hex.EncodeToString(hasher.Sum(nil)) != entry.Before.SHA256 {
			return fmt.Errorf("installation pre-image %s is incomplete", entry.Before.SHA256)
		}
		return nil
	}
	// Keep shared pre-images until every displaced file and the index exist.
	copyErr := fsutil.WriteRoot(
		files,
		target,
		io.TeeReader(source, hasher),
		fsutil.WriteOptions{
			Mode:  os.FileMode(entry.Before.Mode),
			Check: check,
		},
	)
	return errors.Join(copyErr, source.Close())
}

// installEntryState describes how far a commit got with one journal path.
type installEntryState int

const (
	// installEntryUnapplied means the path still holds its before image, so
	// recovery leaves it alone.
	installEntryUnapplied installEntryState = iota
	// installEntryApplied means the path holds its after image, so recovery
	// reverses the transition using the complete before image.
	installEntryApplied
	// installEntryModified means the path holds neither image, so something
	// edited it after the interruption. Recovery must not destroy that edit.
	installEntryModified
)

func classifyInstallEntry(current, before, after *InstallImage) installEntryState {
	// Modes distinguish states only when content is equal. If content differs,
	// some filesystems cannot represent the requested mode, so requiring a mode
	// match would misclassify their own committed bytes as an external edit.
	compareMode := before != nil && after != nil &&
		before.SHA256 == after.SHA256
	if InstallImagesMatch(current, before, compareMode) {
		return installEntryUnapplied
	}
	if InstallImagesMatch(current, after, compareMode) {
		return installEntryApplied
	}
	return installEntryModified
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
	observation, err := memo.ObserveRoot(files, relative, nil)
	if err != nil {
		return nil, err
	}
	if !observation.Exists {
		return nil, nil
	}
	if !observation.Regular {
		return nil, fmt.Errorf(
			"installation path %s is not a regular file",
			relative,
		)
	}
	return &InstallImage{
		SHA256: observation.Hashes["sha256"],
		Mode:   EffectiveInstallMode(observation.Mode.Perm()),
	}, nil
}

// ObserveInstallImageEvidence observes relative and also returns the identity
// read from the same handle as the content, so a caller can record the
// evidence for a later command. hasIdentity is false when the platform
// exposes no stat identity.
func ObserveInstallImageEvidence(
	files *os.Root,
	relative string,
	memo *fileidentity.Memo,
) (image *InstallImage, identity fileidentity.Identity, hasIdentity bool, err error) {
	observation, err := memo.ObserveRoot(files, relative, nil)
	if err != nil {
		return nil, fileidentity.Identity{}, false, err
	}
	if !observation.Exists {
		return nil, fileidentity.Identity{}, false, nil
	}
	if !observation.Regular {
		return nil, fileidentity.Identity{}, false, fmt.Errorf(
			"installation path %s is not a regular file",
			relative,
		)
	}
	return &InstallImage{
		SHA256: observation.Hashes["sha256"],
		Mode:   EffectiveInstallMode(observation.Mode.Perm()),
	}, observation.Identity, observation.HasIdentity, nil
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

func checkInstallPreImage(
	files *os.Root,
	backup string,
	entry InstallJournalEntry,
) error {
	if entry.Before == nil {
		return nil
	}
	info, err := files.Lstat(filepath.Join(backup, entry.Before.SHA256))
	if err != nil {
		return fmt.Errorf(
			"installation pre-image %s for %s is unavailable: %w",
			entry.Before.SHA256, entry.Path, err,
		)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf(
			"installation pre-image %s for %s is not a regular file",
			entry.Before.SHA256, entry.Path,
		)
	}
	return nil
}

func restoreInstallEntry(
	files *os.Root,
	backup string,
	entry InstallJournalEntry,
) (resultErr error) {
	relative := filepath.FromSlash(entry.Path)
	if entry.Before == nil {
		current, err := ObserveInstallImage(files, relative)
		if err != nil {
			return err
		}
		if classifyInstallEntry(current, entry.Before, entry.After) != installEntryApplied {
			return fmt.Errorf(
				"file %s changed during installation recovery; keep the journal and resolve the edit",
				entry.Path,
			)
		}
		return RemoveRoot(files, relative)
	}
	source, err := files.Open(filepath.Join(backup, entry.Before.SHA256))
	if err != nil {
		return fmt.Errorf("open installation pre-image %s: %w", entry.Path, err)
	}
	hasher := sha256.New()
	check := func() error {
		if actual := hex.EncodeToString(hasher.Sum(nil)); actual != entry.Before.SHA256 {
			return fmt.Errorf(
				"installation pre-image %s for %s is incomplete",
				entry.Before.SHA256, entry.Path,
			)
		}
		current, err := ObserveInstallImage(files, relative)
		if err != nil {
			return err
		}
		if classifyInstallEntry(current, entry.Before, entry.After) != installEntryApplied {
			return fmt.Errorf(
				"file %s changed during installation recovery; keep the journal and resolve the edit",
				entry.Path,
			)
		}
		return nil
	}
	copyErr := fsutil.WriteRoot(
		files,
		relative,
		io.TeeReader(source, hasher),
		fsutil.WriteOptions{
			Mode:    os.FileMode(entry.Before.Mode),
			Replace: true,
			Check:   check,
		},
	)
	closeErr := source.Close()
	if copyErr != nil || closeErr != nil {
		return errors.Join(copyErr, closeErr)
	}
	return nil
}
