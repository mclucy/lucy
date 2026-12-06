package filetrack

import (
	"errors"
	"fmt"
	"os"

	documentpkg "github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/input"
	"github.com/mclucy/lucy/internal/fileglob"
)

// expandDeclaredPaths resolves patterns against tracked declarations without
// walking the workspace, so a declared file that no longer exists still
// matches. Recover reports matched presence-only declarations as skipped.
// Lock reports matched declarations with no working file as skipped because
// there are no current bytes to accept.
func expandDeclaredPaths(
	workspace *os.Root,
	files []documentpkg.TrackedFile,
	paths []string,
	request Request,
) (selected, skipped []string, resultErr error) {
	type argument struct {
		raw  string
		path string
	}
	declared := make(map[string]documentpkg.TrackedFile, len(files))
	declaredPaths := make([]string, 0, len(files))
	for _, file := range files {
		declared[file.Path] = file
		declaredPaths = append(declaredPaths, file.Path)
	}
	arguments := make([]argument, 0, len(paths))
	literal := make(map[string]struct{}, len(paths))
	for _, raw := range paths {
		path, err := input.TrackedPath(raw)
		if err != nil {
			return nil, nil, err
		}
		arguments = append(arguments, argument{raw: raw, path: path})
		_, exists := declared[path]
		if !fileglob.IsPattern(path) || exists {
			literal[path] = struct{}{}
		}
	}
	selected = make([]string, 0, len(files))
	skipped = make([]string, 0)
	selectedSeen := make(map[string]struct{}, len(files))
	skippedSeen := make(map[string]struct{}, len(files))
	addSelected := func(path string) {
		if _, exists := selectedSeen[path]; exists {
			return
		}
		selectedSeen[path] = struct{}{}
		selected = append(selected, path)
	}
	addSkipped := func(path string) {
		if _, exists := skippedSeen[path]; exists {
			return
		}
		skippedSeen[path] = struct{}{}
		skipped = append(skipped, path)
	}
	for _, argument := range arguments {
		if _, exact := literal[argument.path]; exact {
			addSelected(argument.path)
			continue
		}
		matches, matchErr := fileglob.MatchPaths(argument.path, declaredPaths)
		if errors.Is(matchErr, fileglob.ErrInvalidPattern) {
			return nil, nil, fmt.Errorf("invalid pattern %q", argument.raw)
		}
		if matchErr != nil {
			return nil, nil, matchErr
		}
		matched := false
		for _, path := range matches {
			matched = true
			if _, explicit := literal[path]; explicit {
				continue
			}
			file, exists := declared[path]
			if !exists {
				continue
			}
			switch request.(type) {
			case RecoverRequest:
				if file.Hash() == "" {
					addSkipped(path)
					continue
				}
			case LockRequest:
				missing, statErr := workspaceMissing(workspace, path)
				if statErr != nil {
					return nil, nil, statErr
				}
				if missing {
					addSkipped(path)
					continue
				}
			case TrackRequest, UntrackRequest, UpdateRequest, UnlockRequest, RevertRequest:
			}
			addSelected(path)
		}
		if !matched {
			return nil, nil, fmt.Errorf(
				"pattern %q matches no tracked files",
				argument.raw,
			)
		}
	}
	return selected, skipped, nil
}

// workspaceMissing reports whether the workspace holds no entry at path.
func workspaceMissing(workspace *os.Root, path string) (bool, error) {
	if _, err := workspace.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	return true, nil
}
