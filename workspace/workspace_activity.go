package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
)

// RunningAt checks the native world session lock without catalogue or app lookup.
func RunningAt(anchor string) bool {
	running, err := CheckRunningAt(anchor)
	return err == nil && running
}

// CheckRunningAt probes session locks even before the first save or when
// runtime selection is ambiguous. Mutation guards must reject probe errors.
func CheckRunningAt(anchor string) (bool, error) {
	root, err := openWorldRoot(anchor)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer root.Close()
	configured, err := worldFile(root, mcdrConfigFileName)
	if err != nil {
		return false, err
	}
	if configured {
		server := readMCDRWorkingDirectory(anchor)
		if rel, err := filepath.Rel(anchor, server); err == nil && filepath.IsLocal(rel) && rel != "." {
			if _, err := worldDirectory(root, filepath.ToSlash(rel)); err != nil {
				return false, err
			}
		}
		anchor = server
	}
	_, running, err := scanWorlds(context.Background(), anchor)
	return running, err
}

func worldRunning(root *os.Root, directory string) (bool, error) {
	lock := path.Join(directory, sessionLockName)
	exists, err := worldFile(root, lock)
	if err != nil || !exists {
		return false, err
	}
	file, err := root.Open(filepath.FromSlash(lock))
	if err != nil {
		return false, err
	}
	defer file.Close()
	running, err := checkSessionLock(file)
	if err != nil {
		return false, fmt.Errorf("probe %s: %w", lock, err)
	}
	return running, nil
}
