package operation

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/mclucy/lucy/cas"
	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/internal/workspacewrite"
)

func checkExportJournal(root *os.Root) error {
	if err := workspacewrite.SafePath(root.Name(), workspacewrite.JournalName); err != nil {
		return err
	}
	_, err := root.Lstat(workspacewrite.JournalName)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return nil
	case err != nil:
		return err
	default:
		return fmt.Errorf("unfinished workspace transaction; run a mutating Lucy command to recover it before export")
	}
}

func validateReplacementSource(source string) error {
	if !filepath.IsAbs(source) || filepath.Clean(source) != source {
		return fmt.Errorf("expected a clean absolute file path")
	}
	return nil
}

func (p *ExportPlan) selectTracked(
	ctx context.Context,
	root *os.Root,
	manifest *document.Manifest,
	opts ExportOptions,
) error {
	if len(manifest.Files) == 0 {
		return nil
	}
	selected := manifest.Files[:0]
	drift := []string{}
	buf := make([]byte, 32<<10)
	for _, file := range manifest.Files {
		if err := ctx.Err(); err != nil {
			return err
		}
		if exportMatches(opts.Exclude, file.Path, p.excluded) {
			continue
		}
		if err := validateProjectPath(file.Path); err != nil {
			return fmt.Errorf("tracked file: %w", err)
		}
		entry, err := trackedExportEntry(ctx, root, file, opts, buf)
		if err != nil {
			return fmt.Errorf("export tracked file %q: %w", file.Path, err)
		}
		if hash := file.Hash(); hash != "" && strings.TrimPrefix(hash, "sha256:") != entry.hash {
			if opts.Files == "" && opts.Replace[file.Path] == "" {
				drift = append(drift, file.Path)
				continue
			}
			// Keep the original policy and recovery URL. Presence-only files
			// have no accepted digest and must remain presence-only.
			file.AcceptHash("sha256:" + entry.hash)
		}
		selected = append(selected, file)
		p.entries = append(p.entries, entry)
	}
	if len(drift) != 0 {
		return &ExportDriftError{Paths: drift}
	}
	manifest.Files = selected
	p.Tracked = len(selected)
	return nil
}

func trackedExportEntry(
	ctx context.Context,
	root *os.Root,
	file document.TrackedFile,
	opts ExportOptions,
	buf []byte,
) (exportEntry, error) {
	read := func(source string, info os.FileInfo) (exportEntry, error) {
		e := exportFileEntry(file.Path, source, info)
		if !info.Mode().IsRegular() {
			return e, fmt.Errorf("expected a regular file, not a symlink or special file")
		}
		hash, err := hashExportEntry(ctx, root, e, buf)
		e.hash = hash
		return e, err
	}
	if replacement, ok := opts.Replace[file.Path]; ok {
		info, err := os.Lstat(replacement)
		if err != nil {
			return exportEntry{}, fmt.Errorf("open replacement: %w", err)
		}
		return read(replacement, info)
	}
	if err := workspacewrite.SafePath(root.Name(), file.Path); err != nil {
		return exportEntry{}, err
	}
	info, err := root.Lstat(file.Path)
	if err == nil {
		e, err := read(filepath.Join(root.Name(), file.Path), info)
		if err != nil {
			return exportEntry{}, err
		}
		if opts.Files != "accepted" || file.Hash() == "" || e.hash == strings.TrimPrefix(file.Hash(), "sha256:") {
			return e, nil
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return exportEntry{}, err
	} else if file.Hash() == "" || opts.Files == "current" {
		return exportEntry{}, errors.New("working file is missing; restore it or use --exclude to omit it")
	}

	// If the working file is missing, only the accepted revision can be
	// exported. Never run recovery or create CAS directories to locate it.
	digest, err := cas.ParseDigest(file.Hash())
	if err != nil {
		return exportEntry{}, err
	}
	backup := ".lucy/" + cas.ObjectPath(digest)
	if err := workspacewrite.SafePath(root.Name(), backup); err != nil {
		return exportEntry{}, err
	}
	backupInfo, err := root.Lstat(backup)
	if errors.Is(err, os.ErrNotExist) {
		return exportEntry{}, errors.New("accepted revision is missing; recover the file or use --exclude to omit it")
	}
	if err != nil {
		return exportEntry{}, fmt.Errorf("accepted revision unavailable; recover or exclude the file: %w", err)
	}
	e, err := read(filepath.Join(root.Name(), backup), backupInfo)
	if err != nil {
		return exportEntry{}, fmt.Errorf("read accepted revision: %w", err)
	}
	if e.hash != digest.Hex() {
		return exportEntry{}, fmt.Errorf("accepted revision: %w", cas.ErrCorrupt)
	}
	// The object stores content, not the working file's permissions.
	e.executeBits = 0
	if info != nil {
		e.executeBits = info.Mode() & 0o111
	}
	return e, nil
}

// hashExportEntry uses the same confined open and exact-length read as Export.
// A scan can reuse buf for every file, regardless of the file sizes.
func hashExportEntry(
	ctx context.Context,
	root *os.Root,
	entry exportEntry,
	buf []byte,
) (string, error) {
	file, err := openExportEntry(root, entry)
	if err != nil {
		return "", err
	}
	hash := sha256.New()
	copyErr := copyExportFile(ctx, hash, file, entry.info.Size(), buf)
	checkErr := entry.checkFile(file.Stat())
	if err := cmp.Or(copyErr, checkErr, file.Close()); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}
