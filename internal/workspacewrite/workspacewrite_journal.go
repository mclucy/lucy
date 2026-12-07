package workspacewrite

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/mclucy/lucy/cas"
	"github.com/mclucy/lucy/internal/fsutil"
	"github.com/mclucy/lucy/log"
	"go.yaml.in/yaml/v4"
)

// Storage locates the before images a journal names.
//
//sumtype:decl
type Storage interface{ isStorage() }

// Directory stores before images as files named by digest hex below Path.
type Directory struct{ Path string }

// Objects reads before images from a content-addressed store at Root.
type Objects struct{ Root string }

func (Directory) isStorage() {}
func (Objects) isStorage()   {}

// Journal is the rollback record shared by installation and file tracking.
// Storage is relative to the workspace root, so moving the workspace keeps it
// valid. Committed marks the commit point. Recovery preserves displaced files
// and removes the rollback data without changing installed files.
type Journal struct {
	Storage   Storage
	Committed bool
	Entries   []JournalEntry
}

// JournalEntry records one path a transaction may change. Before describes the
// state recovery restores. Effect describes what a commit publishes.
type JournalEntry struct {
	Path     string
	Before   Image
	Effect   Effect
	Displace bool
}

func journalWire(journal Journal) (journalYAML, error) {
	wire := journalYAML{
		Committed: journal.Committed,
		Entries:   make([]entryYAML, 0, len(journal.Entries)),
	}
	switch storage := journal.Storage.(type) {
	case Directory:
		wire.Storage.Directory = storage.Path
	case Objects:
		wire.Storage.Objects = storage.Root
	}
	if wire.Storage.Directory == "" && wire.Storage.Objects == "" {
		return journalYAML{}, fmt.Errorf("workspace journal requires storage")
	}
	for _, entry := range journal.Entries {
		converted := entryYAML{Path: entry.Path, Displace: entry.Displace}
		var err error
		converted.Before, err = imageWire(entry.Before)
		if err != nil {
			return journalYAML{}, err
		}
		effects := 0
		switch effect := entry.Effect.(type) {
		case Replace:
			effects++
			after, wireErr := imageWire(effect.After)
			if wireErr != nil {
				return journalYAML{}, wireErr
			}
			converted.After = after
		case Remove:
			effects++
			converted.Remove = true
		case Append:
			effects++
			converted.Append = effect.Data
		case Keep:
			effects++
			converted.Keep = true
		}
		if effects != 1 {
			return journalYAML{}, fmt.Errorf(
				"workspace journal entry %s requires exactly one effect",
				entry.Path,
			)
		}
		wire.Entries = append(wire.Entries, converted)
	}
	return wire, nil
}

func journalFromWire(wire journalYAML) (*Journal, error) {
	journal := &Journal{
		Committed: wire.Committed,
		Entries:   make([]JournalEntry, 0, len(wire.Entries)),
	}
	switch {
	case wire.Storage.Directory != "" && wire.Storage.Objects == "":
		journal.Storage = Directory{Path: wire.Storage.Directory}
	case wire.Storage.Objects != "" && wire.Storage.Directory == "":
		journal.Storage = Objects{Root: wire.Storage.Objects}
	default:
		return nil, fmt.Errorf("workspace journal requires exactly one storage")
	}
	for _, entry := range wire.Entries {
		converted, err := entryFromWire(entry)
		if err != nil {
			return nil, err
		}
		journal.Entries = append(journal.Entries, converted)
	}
	return journal, nil
}

func entryFromWire(wire entryYAML) (JournalEntry, error) {
	entry := JournalEntry{Path: wire.Path, Displace: wire.Displace}
	before, err := imageFromWire(wire.Before)
	if err != nil {
		return JournalEntry{}, err
	}
	entry.Before = before
	effects := 0
	if wire.After != nil {
		effects++
		after, err := imageFromWire(wire.After)
		if err != nil {
			return JournalEntry{}, err
		}
		present, ok := after.(Present)
		if !ok {
			return JournalEntry{}, fmt.Errorf(
				"workspace journal entry %s has an absent after image",
				wire.Path,
			)
		}
		entry.Effect = Replace{After: present}
	}
	if wire.Remove {
		effects++
		entry.Effect = Remove{}
	}
	if wire.Append != "" {
		effects++
		entry.Effect = Append{Data: wire.Append}
	}
	if wire.Keep {
		effects++
		entry.Effect = Keep{}
	}
	if effects != 1 {
		return JournalEntry{}, fmt.Errorf(
			"workspace journal entry %s requires exactly one effect",
			wire.Path,
		)
	}
	return entry, nil
}

func imageWire(image Image) (*imageYAML, error) {
	switch value := image.(type) {
	case Absent:
		return nil, nil
	case Present:
		return &imageYAML{SHA256: value.Digest.Hex(), Mode: value.Mode}, nil
	}
	return nil, fmt.Errorf("workspace journal has an unknown image")
}

func imageFromWire(wire *imageYAML) (Image, error) {
	if wire == nil {
		return Absent{}, nil
	}
	digest, err := digestFromHex(wire.SHA256)
	if err != nil {
		return nil, err
	}
	return Present{Digest: digest, Mode: wire.Mode}, nil
}

type journalYAML struct {
	Storage   storageYAML `yaml:"storage"`
	Committed bool        `yaml:"committed,omitempty"`
	Entries   []entryYAML `yaml:"entries"`
}

type storageYAML struct {
	Directory string `yaml:"directory,omitempty"`
	Objects   string `yaml:"objects,omitempty"`
}

type entryYAML struct {
	Path     string     `yaml:"path"`
	Before   *imageYAML `yaml:"before,omitempty"`
	After    *imageYAML `yaml:"after,omitempty"`
	Remove   bool       `yaml:"remove,omitempty"`
	Append   string     `yaml:"append,omitempty"`
	Keep     bool       `yaml:"keep,omitempty"`
	Displace bool       `yaml:"displace,omitempty"`
}

type imageYAML struct {
	SHA256 string `yaml:"sha256"`
	Mode   uint32 `yaml:"mode"`
}

// ReadJournal strictly decodes the pending transaction journal. A nil journal
// with a nil error means the workspace has no interrupted transaction. The
// caller must hold the workspace writer lock before using it as recovery input.
func ReadJournal(root string) (*Journal, error) {
	if err := SafePath(root, JournalName); err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(filepath.Join(root, JournalName))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var wire journalYAML
	loader, err := yaml.NewLoader(bytes.NewReader(raw), yaml.WithKnownFields())
	if err != nil {
		return nil, fmt.Errorf("decode workspace journal: %w", err)
	}
	if err := loader.Load(&wire); err != nil {
		return nil, fmt.Errorf("decode workspace journal: %w", err)
	}
	var extra any
	if err := loader.Load(&extra); err != io.EOF {
		if err == nil {
			return nil, fmt.Errorf("workspace journal must contain one YAML document")
		}
		return nil, fmt.Errorf("decode workspace journal tail: %w", err)
	}
	return journalFromWire(wire)
}

// JournalCommitted reports whether a pending journal reached its commit point.
// It is a read-only query for a committing caller whose committed-marker
// publication reported an error after the atomic replacement may already have
// happened.
func JournalCommitted(root string) (bool, error) {
	journal, err := ReadJournal(root)
	if err != nil {
		return false, err
	}
	return journal != nil && journal.Committed, nil
}

// PublishJournal replaces the pending journal atomically inside the workspace
// root, so a replaced parent directory cannot redirect the write.
func PublishJournal(root string, journal *Journal) (resultErr error) {
	wire, err := journalWire(*journal)
	if err != nil {
		return err
	}
	raw, err := yaml.Dump(wire)
	if err != nil {
		return err
	}
	files, err := os.OpenRoot(root)
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, files.Close()) }()
	return fsutil.WriteRoot(
		files,
		JournalName,
		bytes.NewReader(raw),
		fsutil.WriteOptions{Mode: 0o600, Replace: true},
	)
}

// ReplayJournal rewrites the state recorded by a previously detected journal.
// The caller must hold the workspace writer lock and must have proved that no
// server runs in the workspace. workspaceguard.RecoverInstall is the supported
// entry point.
func ReplayJournal(
	root string,
	journal *Journal,
	logger *log.Logger,
) (resultErr error) {
	if journal == nil {
		return errors.New("workspace recovery requires a journal")
	}
	files, err := os.OpenRoot(root)
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, files.Close()) }()
	backup, err := openJournalBackup(files, journal.Storage)
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, backup.Close()) }()
	journalPath := filepath.Join(root, JournalName)
	if journal.Committed {
		logger.Info(
			"finishing cleanup of a committed workspace transaction",
			"path", journalPath,
		)
		if err := cleanupCommittedJournal(files, backup, journal); err != nil {
			return err
		}
		logger.Info(
			"workspace transaction cleanup completed",
			"root", root,
			"journal", journalPath,
		)
		return nil
	}
	if err := validateJournal(root, journal); err != nil {
		return err
	}
	logger.Info(
		"recovering an interrupted workspace transaction",
		"path", journalPath,
		"paths", len(journal.Entries),
	)
	plan := make([]JournalEntry, 0, len(journal.Entries))
	refused := make([]string, 0)
	for _, entry := range journal.Entries {
		current, err := ObserveImage(files, entry.Path, nil)
		if err != nil {
			return err
		}
		// A file that still holds its before image needs no after image, and
		// its backup may already be gone after an interrupted cleanup.
		if ImagesMatch(current, entry.Before, true) {
			continue
		}
		after, err := entry.afterImage(files, backup)
		if err != nil {
			return err
		}
		if classifyJournalEntry(current, entry.Before, after) != journalEntryApplied {
			refused = append(refused, entry.Path)
			continue
		}
		if err := checkPreImage(files, backup, entry); err != nil {
			return err
		}
		plan = append(plan, entry)
	}
	if len(refused) > 0 {
		return fmt.Errorf(
			"workspace recovery refused paths edited after the interruption in %s; keep the journal and resolve these edits: %s",
			journalPath, strings.Join(refused, ", "),
		)
	}
	for _, entry := range plan {
		if err := restoreJournalEntry(files, backup, entry); err != nil {
			return err
		}
	}
	if err := backup.Remove(files); err != nil {
		return err
	}
	if err := RemoveRoot(files, JournalName); err != nil {
		return err
	}
	logger.Info(
		"workspace transaction recovered",
		"root", root,
		"journal", journalPath,
	)
	return nil
}

// CleanupCommittedJournal preserves displaced files before removing the
// rollback data and its journal. The caller must hold the workspace writer
// lock and must have published the committed journal.
func CleanupCommittedJournal(files *os.Root, journal *Journal) error {
	if journal == nil || !journal.Committed {
		return errors.New("workspace cleanup requires a committed journal")
	}
	backup, err := openJournalBackup(files, journal.Storage)
	if err != nil {
		return err
	}
	defer func() { _ = backup.Close() }()
	if err := cleanupCommittedJournal(files, backup, journal); err != nil {
		return &RecoveryCleanupError{Err: fmt.Errorf("workspace committed; %w", err)}
	}
	return nil
}

func cleanupCommittedJournal(
	files *os.Root,
	backup *journalBackup,
	journal *Journal,
) error {
	if err := validateJournal(files.Name(), journal); err != nil {
		return err
	}
	if err := preserveDisplacedEntries(files, backup, journal.Entries); err != nil {
		return fmt.Errorf("preserve displaced files: %w", err)
	}
	if err := backup.Remove(files); err != nil {
		return fmt.Errorf("remove rollback backup: %w", err)
	}
	if err := RemoveRoot(files, JournalName); err != nil {
		return fmt.Errorf("remove transaction journal: %w", err)
	}
	return nil
}

// journalEntryState describes how far a commit got with one journal path.
type journalEntryState int

const (
	// journalEntryUnapplied means the path still holds its before image, so
	// recovery leaves it alone.
	journalEntryUnapplied journalEntryState = iota
	// journalEntryApplied means the path holds its after image, so recovery
	// reverses the transition using the complete before image.
	journalEntryApplied
	// journalEntryModified means the path holds neither image, so something
	// edited it after the interruption. Recovery must not destroy that edit.
	journalEntryModified
)

func classifyJournalEntry(current, before, after Image) journalEntryState {
	if ImagesMatch(current, before, true) {
		return journalEntryUnapplied
	}
	if ImagesMatch(current, after, true) {
		return journalEntryApplied
	}
	return journalEntryModified
}

// afterImage reports the image the effect publishes. Append derives it from
// the before contents and its data.
func (entry JournalEntry) afterImage(
	files *os.Root,
	backup *journalBackup,
) (Image, error) {
	switch effect := entry.Effect.(type) {
	case Replace:
		return effect.After, nil
	case Remove:
		return Absent{}, nil
	case Append:
		return appendImage(files, backup, entry.Before, effect.Data)
	case Keep:
		return entry.Before, nil
	}
	return nil, fmt.Errorf("workspace journal entry %s has no effect", entry.Path)
}

func appendImage(
	files *os.Root,
	backup *journalBackup,
	before Image,
	data string,
) (Image, error) {
	return AppendImage(before, data, func(digest cas.Digest) (io.ReadCloser, error) {
		return backup.Open(files, digest)
	})
}

// AppendImage reports the image data appended to before produces. open must
// supply the before contents of a present image.
func AppendImage(
	before Image,
	data string,
	open func(cas.Digest) (io.ReadCloser, error),
) (Present, error) {
	hasher := sha256.New()
	mode := EffectiveInstallMode(0o600)
	switch value := before.(type) {
	case Absent:
	case Present:
		mode = value.Mode
		reader, err := open(value.Digest)
		if err != nil {
			return Present{}, err
		}
		if _, err := io.Copy(hasher, reader); err != nil {
			return Present{}, errors.Join(err, reader.Close())
		}
		if err := reader.Close(); err != nil {
			return Present{}, err
		}
	}
	if _, err := io.WriteString(hasher, data); err != nil {
		return Present{}, err
	}
	var digest cas.Digest
	hasher.Sum(digest[:0])
	return Present{Digest: digest, Mode: mode}, nil
}

func checkPreImage(files *os.Root, backup *journalBackup, entry JournalEntry) error {
	switch value := entry.Before.(type) {
	case Absent:
		return nil
	case Present:
		return backup.Check(files, value.Digest, entry.Path)
	}
	return fmt.Errorf("workspace journal entry %s has an unknown before image", entry.Path)
}

func restoreJournalEntry(
	files *os.Root,
	backup *journalBackup,
	entry JournalEntry,
) (resultErr error) {
	switch before := entry.Before.(type) {
	case Absent:
		current, err := ObserveImage(files, entry.Path, nil)
		if err != nil {
			return err
		}
		after, err := entry.afterImage(files, backup)
		if err != nil {
			return err
		}
		if classifyJournalEntry(current, entry.Before, after) != journalEntryApplied {
			return fmt.Errorf(
				"file %s changed during workspace recovery; keep the journal and resolve the edit",
				entry.Path,
			)
		}
		return RemoveRoot(files, entry.Path)
	case Present:
		source, err := backup.Open(files, before.Digest)
		if err != nil {
			return err
		}
		hasher := sha256.New()
		check := func() error {
			if actual := hex.EncodeToString(hasher.Sum(nil)); actual != before.Digest.Hex() {
				return fmt.Errorf(
					"workspace pre-image %s for %s is incomplete",
					before.Digest, entry.Path,
				)
			}
			current, err := ObserveImage(files, entry.Path, nil)
			if err != nil {
				return err
			}
			after, err := entry.afterImage(files, backup)
			if err != nil {
				return err
			}
			if classifyJournalEntry(current, entry.Before, after) != journalEntryApplied {
				return fmt.Errorf(
					"file %s changed during workspace recovery; keep the journal and resolve the edit",
					entry.Path,
				)
			}
			return nil
		}
		copyErr := fsutil.WriteRoot(
			files,
			entry.Path,
			io.TeeReader(source, hasher),
			fsutil.WriteOptions{
				Mode:    os.FileMode(before.Mode),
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
	return fmt.Errorf("workspace journal entry %s has an unknown before image", entry.Path)
}

func preserveDisplacedEntries(
	files *os.Root,
	backup *journalBackup,
	entries []JournalEntry,
) error {
	index := DisplacedIndex{}
	var directory string
	for _, entry := range entries {
		if !entry.Displace {
			continue
		}
		before, ok := entry.Before.(Present)
		if !ok {
			return fmt.Errorf("displaced file %s has no before image", entry.Path)
		}
		if directory == "" {
			id := strings.TrimPrefix(filepath.Base(backup.directory), "rollback-")
			if id == "." || !filepath.IsLocal(id) {
				return fmt.Errorf("invalid displacement directory name %q", id)
			}
			directory = filepath.Join(DisplacedRoot, id)
		}
		target := filepath.Join(
			directory,
			DisplacedFilesName,
			filepath.FromSlash(entry.Path),
		)
		if err := preserveDisplacedEntry(files, backup, target, entry); err != nil {
			return fmt.Errorf("displace %s: %w", entry.Path, err)
		}
		index.Files = append(index.Files, DisplacedFile{
			Path:   entry.Path,
			SHA256: before.Digest.Hex(),
			Mode:   before.Mode,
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

func preserveDisplacedEntry(
	files *os.Root,
	backup *journalBackup,
	target string,
	entry JournalEntry,
) error {
	before, ok := entry.Before.(Present)
	if !ok {
		return fmt.Errorf("displaced file %s has no before image", entry.Path)
	}
	if err := SafePath(files.Name(), target); err != nil {
		return err
	}
	current, err := ObserveImage(files, target, nil)
	if err != nil {
		return err
	}
	switch value := current.(type) {
	case Absent:
	case Present:
		if value.Digest != before.Digest {
			return fmt.Errorf("displaced file %s does not match its before image", target)
		}
		return nil
	}
	if err := backup.Check(files, before.Digest, entry.Path); err != nil {
		return err
	}
	source, err := backup.Open(files, before.Digest)
	if err != nil {
		return err
	}
	hasher := sha256.New()
	check := func() error {
		if hex.EncodeToString(hasher.Sum(nil)) != before.Digest.Hex() {
			return fmt.Errorf(
				"workspace pre-image %s is incomplete",
				before.Digest,
			)
		}
		return nil
	}
	// Keep shared pre-images until every displaced file and the index exist.
	copyErr := fsutil.WriteRoot(
		files,
		target,
		io.TeeReader(source, hasher),
		fsutil.WriteOptions{
			Mode:  os.FileMode(before.Mode),
			Check: check,
		},
	)
	return errors.Join(copyErr, source.Close())
}

func validateJournal(root string, journal *Journal) error {
	folded := map[string][]string{}
	for _, entry := range journal.Entries {
		if journal.Committed && !entry.Displace {
			continue
		}
		if entry.Path == "" || entry.Path == "." ||
			!filepath.IsLocal(filepath.FromSlash(entry.Path)) {
			return fmt.Errorf("invalid workspace journal path %q", entry.Path)
		}
		if filepath.ToSlash(filepath.Clean(filepath.FromSlash(entry.Path))) != entry.Path {
			return fmt.Errorf("workspace journal path %q is not canonical", entry.Path)
		}
		if entry.Path == JournalName ||
			(strings.EqualFold(entry.Path, JournalName) &&
				InstallPathsAlias(root, JournalName, entry.Path)) {
			return fmt.Errorf("workspace journal cannot record itself")
		}
		key := strings.ToLower(entry.Path)
		for _, prior := range folded[key] {
			if InstallPathsAlias(root, prior, entry.Path) {
				return fmt.Errorf(
					"workspace journal paths %q and %q alias the same filesystem entry",
					prior, entry.Path,
				)
			}
		}
		folded[key] = append(folded[key], entry.Path)
		before, beforePresent := entry.Before.(Present)
		if beforePresent && before.Mode&^uint32(0o777) != 0 {
			return fmt.Errorf(
				"invalid workspace journal image for %s",
				entry.Path,
			)
		}
		switch effect := entry.Effect.(type) {
		case Replace:
			if effect.After.Mode&^uint32(0o777) != 0 {
				return fmt.Errorf(
					"invalid workspace journal image for %s",
					entry.Path,
				)
			}
		case Remove:
			if !beforePresent {
				return fmt.Errorf(
					"workspace journal path %q has nothing to remove",
					entry.Path,
				)
			}
		case Append:
			if effect.Data == "" {
				return fmt.Errorf(
					"workspace journal path %q has empty append data",
					entry.Path,
				)
			}
		case Keep:
		}
		if entry.Displace {
			if _, ok := journal.Storage.(Directory); !ok {
				return fmt.Errorf(
					"workspace journal path %q cannot displace without a rollback directory",
					entry.Path,
				)
			}
			if !beforePresent {
				return fmt.Errorf(
					"workspace journal path %q has no before image to displace",
					entry.Path,
				)
			}
			if _, appendEffect := entry.Effect.(Append); appendEffect {
				return fmt.Errorf(
					"workspace journal path %q cannot displace appended contents",
					entry.Path,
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

// journalBackup opens before images from either storage kind.
type journalBackup struct {
	directory string
	store     *cas.Store
}

func openJournalBackup(files *os.Root, storage Storage) (*journalBackup, error) {
	backup := &journalBackup{}
	switch value := storage.(type) {
	case Directory:
		relative := filepath.Clean(filepath.FromSlash(value.Path))
		if !filepath.IsLocal(relative) ||
			filepath.ToSlash(relative) != value.Path ||
			filepath.Dir(relative) != ".lucy" ||
			!strings.HasPrefix(filepath.Base(relative), "rollback-") {
			return nil, fmt.Errorf("invalid workspace rollback directory")
		}
		if err := SafePath(files.Name(), relative); err != nil {
			return nil, err
		}
		backup.directory = relative
	case Objects:
		relative := filepath.Clean(filepath.FromSlash(value.Root))
		if !filepath.IsLocal(relative) ||
			filepath.ToSlash(relative) != value.Root {
			return nil, fmt.Errorf("invalid workspace object store")
		}
		if err := SafePath(files.Name(), relative); err != nil {
			return nil, err
		}
		store, err := cas.New(filepath.Join(files.Name(), relative))
		if err != nil {
			return nil, err
		}
		backup.store = store
	}
	if backup.directory == "" && backup.store == nil {
		return nil, fmt.Errorf("workspace journal has no storage")
	}
	return backup, nil
}

func (b *journalBackup) Open(
	files *os.Root,
	digest cas.Digest,
) (io.ReadCloser, error) {
	if b.store != nil {
		return b.store.Open(digest)
	}
	return files.Open(filepath.Join(b.directory, digest.Hex()))
}

func (b *journalBackup) Check(
	files *os.Root,
	digest cas.Digest,
	path string,
) error {
	if b.store != nil {
		reader, err := b.store.Open(digest)
		if err != nil {
			return fmt.Errorf(
				"workspace pre-image %s for %s is unavailable: %w",
				digest, path, err,
			)
		}
		return reader.Close()
	}
	info, err := files.Lstat(filepath.Join(b.directory, digest.Hex()))
	if err != nil {
		return fmt.Errorf(
			"workspace pre-image %s for %s is unavailable: %w",
			digest, path, err,
		)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf(
			"workspace pre-image %s for %s is not a regular file",
			digest, path,
		)
	}
	return nil
}

func (b *journalBackup) Remove(files *os.Root) error {
	if b.store != nil {
		return nil
	}
	return files.RemoveAll(b.directory)
}

func (b *journalBackup) Close() error {
	if b.store == nil {
		return nil
	}
	return b.store.Close()
}
