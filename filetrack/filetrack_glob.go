package filetrack

import (
	"errors"
	"fmt"
	"os"

	"github.com/mclucy/lucy/input"
	"github.com/mclucy/lucy/internal/fileglob"
)

// expandFilePaths resolves shell-style workspace patterns into the files they
// select. Literal paths pass through normalization. A path in exact selects
// itself even when the workspace entry is gone, so a deleted declaration stays
// addressable by name. A directory named directly is rejected because a
// tracked entry is always a regular file, while a pattern that matches a
// directory skips it. A pattern that matches no file fails, so a typo cannot
// silently select nothing.
func expandFilePaths(root *os.Root, paths []string, exact map[string]struct{}) ([]string, error) {
	selected := make([]string, 0, len(paths))
	seen := make(map[string]struct{}, len(paths))
	add := func(name string) bool {
		normalized, err := input.TrackedPath(name)
		if err != nil {
			return false
		}
		if _, exists := seen[normalized]; exists {
			return true
		}
		seen[normalized] = struct{}{}
		selected = append(selected, normalized)
		return true
	}
	rejectDirectory := func(name string) error {
		return fmt.Errorf(
			"%s is a directory; pass files or a glob pattern instead",
			name,
		)
	}
	for _, raw := range paths {
		normalized, err := input.TrackedPath(raw)
		if err != nil {
			return nil, err
		}
		if _, ok := exact[normalized]; ok {
			add(normalized)
			continue
		}
		if !fileglob.IsPattern(normalized) {
			info, statErr := root.Lstat(normalized)
			switch {
			case statErr == nil:
				if info.IsDir() {
					return nil, rejectDirectory(normalized)
				}
				add(normalized)
			case errors.Is(statErr, os.ErrNotExist):
				add(normalized)
			default:
				return nil, statErr
			}
			continue
		}
		info, statErr := root.Lstat(normalized)
		if statErr == nil {
			if info.IsDir() {
				return nil, rejectDirectory(normalized)
			}
			add(normalized)
			continue
		}
		if !errors.Is(statErr, os.ErrNotExist) {
			return nil, statErr
		}
		entries, matchErr := fileglob.Match(root.FS(), normalized)
		if errors.Is(matchErr, fileglob.ErrInvalidPattern) {
			return nil, fmt.Errorf("invalid pattern %q", raw)
		}
		if matchErr != nil {
			return nil, matchErr
		}
		matched := false
		for _, entry := range entries {
			if entry.Dir {
				continue
			}
			if add(entry.Path) {
				matched = true
			}
		}
		if !matched {
			return nil, fmt.Errorf(
				"pattern %q matches no files in this workspace",
				raw,
			)
		}
	}
	return selected, nil
}
