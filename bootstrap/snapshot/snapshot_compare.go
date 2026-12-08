package snapshot

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/mclucy/lucy/bootstrap"
	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/internal/fileidentity"
)

// Comparison classifies snapshot entries by the state of their path below a
// directory. Every entry lands in exactly one list, in entry order. Files in
// the directory that no entry names are outside the comparison.
type Comparison struct {
	// Matching entries name a regular file with the entry's digest. A managed
	// entry also compares the read and execute bits of its mode, because a
	// read-only copy or hard link runs the same as a writable one. A seed file
	// belongs to the user once it exists, so its mode is never compared.
	// Matching entries carry the observed permission bits.
	Matching []bootstrap.Output
	// Differing entries name a path that holds other content: other bytes or
	// a non-regular file.
	Differing []bootstrap.Output
	// OtherPermissions entries name a managed regular file with the entry's
	// digest but other read or execute bits. They carry the observed
	// permission bits.
	OtherPermissions []bootstrap.Output
	// Missing entries name an absent path.
	Missing []bootstrap.Output
}

// Complete reports whether every entry matches.
func (c Comparison) Complete() bool {
	return len(c.Differing) == 0 && len(c.OtherPermissions) == 0 && len(c.Missing) == 0
}

// Compare digests each entry's path below dir. It refuses a path that leaves
// dir or traverses a symlink, so a hostile tree cannot redirect the read.
func Compare(dir string, entries []bootstrap.Output) (Comparison, error) {
	return CompareCached(dir, entries, nil)
}

type entryState int

const (
	entryMissing entryState = iota
	entryDiffering
	entryOtherPermissions
	entryMatching
)

// compareResult is one entry's outcome. Observations are kept so a caller can
// record the evidence without a second walk.
type compareResult struct {
	entry bootstrap.Output
	state entryState
	err   error
}

// CompareCached digests each entry's path below dir, reusing a digest the memo
// already proved for an unchanged file. Files hash on a bounded pool; entry
// order decides the first error and the result lists.
func CompareCached(
	dir string,
	entries []bootstrap.Output,
	memo *fileidentity.Memo,
) (Comparison, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return Comparison{}, err
	}
	defer root.Close()

	results := make([]compareResult, len(entries))
	workers := min(len(entries), 4)
	if workers < 1 {
		workers = 1
	}
	var next atomic.Int64
	var group sync.WaitGroup
	for range workers {
		group.Go(func() {
			for {
				index := int(next.Add(1)) - 1
				if index >= len(entries) {
					return
				}
				observed, state, err := inspectEntry(root, entries[index], func(rel string, info fs.FileInfo) (string, error) {
					observation, err := memo.ObserveRootInfo(root, rel, info, nil)
					if err != nil {
						return "", err
					}
					return observation.Hashes["sha256"], nil
				})
				results[index] = compareResult{entry: observed, state: state, err: err}
			}
		})
	}
	group.Wait()

	var comparison Comparison
	for _, result := range results {
		if result.err != nil {
			return Comparison{}, result.err
		}
		switch result.state {
		case entryMissing:
			comparison.Missing = append(comparison.Missing, result.entry)
		case entryDiffering:
			comparison.Differing = append(comparison.Differing, result.entry)
		case entryOtherPermissions:
			comparison.OtherPermissions = append(comparison.OtherPermissions, result.entry)
		case entryMatching:
			comparison.Matching = append(comparison.Matching, result.entry)
		}
	}
	return comparison, nil
}

// inspectEntry checks presence, regular-file type, optional content, and the
// managed mode of entry below root. digest may be nil to trust content the
// caller already verified. observed is the entry with the permission bits and
// digest read from disk.
func inspectEntry(
	root *os.Root,
	entry bootstrap.Output,
	digest func(rel string, info fs.FileInfo) (string, error),
) (bootstrap.Output, entryState, error) {
	rel := filepath.FromSlash(entry.ServerPath)
	if err := document.SafeRelativePath(rel); err != nil {
		return entry, entryMissing, fmt.Errorf("snapshot entry %s: %w", entry.ServerPath, err)
	}
	info, err := lstatWithin(root, rel)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return entry, entryMissing, nil
	case err != nil:
		return entry, entryMissing, err
	}
	if !info.Mode().IsRegular() {
		return entry, entryDiffering, nil
	}
	observed := entry
	if digest != nil {
		value, err := digest(rel, info)
		if err != nil {
			return entry, entryMissing, err
		}
		if !strings.EqualFold(value, entry.SHA256) {
			return entry, entryDiffering, nil
		}
		observed.SHA256 = value
	}
	observed.Mode = uint32(info.Mode().Perm())
	if entry.Zone == bootstrap.ZoneManaged && entry.Mode != 0 &&
		observed.Mode&0o555 != entry.Mode&0o555 {
		return observed, entryOtherPermissions, nil
	}
	return observed, entryMatching, nil
}

// VerifyRestored classifies entries against a tree a verified restore
// materialized. It checks presence, regular-file type, and the managed mode,
// but never reads content the caller already verified.
func VerifyRestored(dir string, entries []bootstrap.Output) (Comparison, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return Comparison{}, err
	}
	defer root.Close()
	var comparison Comparison
	for _, entry := range entries {
		observed, state, err := inspectEntry(root, entry, nil)
		if err != nil {
			return Comparison{}, err
		}
		switch state {
		case entryMissing:
			comparison.Missing = append(comparison.Missing, observed)
		case entryDiffering:
			comparison.Differing = append(comparison.Differing, observed)
		case entryOtherPermissions:
			comparison.OtherPermissions = append(comparison.OtherPermissions, observed)
		case entryMatching:
			comparison.Matching = append(comparison.Matching, observed)
		}
	}
	return comparison, nil
}

// lstatWithin reports the entry at rel below root without following a symlink
// in any component. A symlink above the leaf is an error, and a leaf symlink
// is returned as a non-regular file.
func lstatWithin(root *os.Root, rel string) (fs.FileInfo, error) {
	parts := strings.Split(filepath.ToSlash(rel), "/")
	current := ""
	for i, part := range parts {
		if part == "" || part == "." {
			continue
		}
		current = filepath.Join(current, part)
		info, err := root.Lstat(current)
		if err != nil {
			return nil, err
		}
		if i == len(parts)-1 {
			return info, nil
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return nil, fmt.Errorf("snapshot path %s traverses symlink %s", rel, current)
		}
		if !info.IsDir() {
			return nil, fs.ErrNotExist
		}
	}
	return nil, fs.ErrNotExist
}
