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
	"github.com/mclucy/lucy/receipt"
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

// Replacement sources can lie outside the workspace. Check both spellings
// so a directory alias cannot select a private backup or a live session lock.
func validateReplacementSource(source string) error {
	if !filepath.IsAbs(source) || filepath.Clean(source) != source {
		return fmt.Errorf("expected a clean absolute file path")
	}
	resolved, err := filepath.EvalSymlinks(source)
	if err != nil {
		return err
	}
	for _, path := range []string{source, resolved} {
		for part := range strings.SplitSeq(filepath.ToSlash(path), "/") {
			switch strings.ToLower(part) {
			case ".lucy", ".git", "session.lock":
				return fmt.Errorf("cannot use private state as a replacement")
			}
		}
	}
	return nil
}

// Pin the exact bytes decoded by the planner, including fields omitted by
// document fingerprints (such as the workspace name) and source comments.
func (p *ExportPlan) readInput(root *os.Root, name string) ([]byte, error) {
	info, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > projectMaxMetadataBytes {
		return nil, fmt.Errorf("%s must be a regular file within the project metadata size limit", name)
	}
	e := exportEntry{path: name, source: filepath.Join(p.root, name), info: info}
	data, err := readReviewedEntry(root, e, nil)
	if err != nil {
		return nil, err
	}
	e.hash = reviewDigest(data)
	p.inputs = append(p.inputs, e)
	return data, nil
}

// The receipt can affect ownership even for a native project. Its absence is
// also part of the decision, but the receipt itself is never an archive entry.
func (p *ExportPlan) pinReceipt(ctx context.Context, root *os.Root) error {
	info, err := root.Lstat(receipt.Filename)
	if errors.Is(err, os.ErrNotExist) {
		p.inputs = append(p.inputs, exportEntry{path: receipt.Filename})
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() > projectMaxMetadataBytes {
		return fmt.Errorf("invalid or oversized installation receipt")
	}
	e := exportEntry{path: receipt.Filename, source: filepath.Join(p.root, receipt.Filename), info: info}
	e.hash, err = hashExportEntry(ctx, root, e, make([]byte, min(info.Size(), 32<<10)))
	if err != nil {
		return fmt.Errorf("read installation receipt: %w", err)
	}
	p.inputs = append(p.inputs, e)
	return nil
}

func (p *ExportPlan) checkInputs(ctx context.Context, root *os.Root) error {
	if err := checkExportJournal(root); err != nil {
		return err
	}
	buf := make([]byte, 32<<10)
	for _, e := range p.inputs {
		if e.info == nil {
			if _, err := root.Lstat(e.path); errors.Is(err, os.ErrNotExist) {
				continue
			} else if err != nil {
				return err
			}
			return fmt.Errorf("%s appeared after export planning", e.path)
		}
		hash, err := hashExportEntry(ctx, root, e, buf)
		if err != nil {
			return err
		}
		if e.hash != hash {
			return fmt.Errorf("%s changed during export", e.path)
		}
	}
	if len(p.worlds) != 0 {
		return checkExportWorlds(ctx, p)
	}
	return ctx.Err()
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
	p.entries = make([]exportEntry, 0, len(manifest.Files)+2)
	for _, file := range manifest.Files {
		if err := ctx.Err(); err != nil {
			return err
		}
		if exportMatches(opts.Exclude, file.Path) {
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
		if p.Format == "lucy" {
			entry.path = "files/" + entry.path
		}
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
		e := exportEntry{path: file.Path, source: source, info: info}
		if !info.Mode().IsRegular() {
			return e, fmt.Errorf("expected a regular file, not a symlink or special file")
		}
		if opts.Format == "lucy" && info.Size() > projectMaxFileBytes {
			return e, fmt.Errorf("file exceeds the project size limit")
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
	info, err = root.Lstat(backup)
	if errors.Is(err, os.ErrNotExist) {
		return exportEntry{}, errors.New("accepted revision is missing; recover the file or use --exclude to omit it")
	}
	if err != nil {
		return exportEntry{}, fmt.Errorf("accepted revision unavailable; recover or exclude the file: %w", err)
	}
	e, err := read(filepath.Join(root.Name(), backup), info)
	if err != nil {
		return exportEntry{}, fmt.Errorf("read accepted revision: %w", err)
	}
	if e.hash != digest.Hex() {
		return exportEntry{}, fmt.Errorf("accepted revision: %w", cas.ErrCorrupt)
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
