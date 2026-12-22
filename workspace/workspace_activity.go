package workspace

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
)

// CheckRunningAt returns the name of a world with a held session lock, even
// before its first save. An empty name with no error means no lock was found.
func CheckRunningAt(anchor string) (string, error) {
	return serverRunning(ServerDirectory(anchor))
}

func serverRunning(server string) (string, error) {
	container, containerErr := readWorldContainer(server)
	if containerErr != nil {
		container = "."
	}
	container = activeWorldPath(server, container)
	name, levelErr := activeLevelName(server)
	if levelErr != nil {
		name = "world"
	}
	name = filepath.Clean(name)
	primary := activeWorldPath(container, name)
	running, probeErr := probeSave(primary)
	if running {
		return filepath.ToSlash(name), nil
	}

	// A known lock takes precedence over a broken config or primary lock.
	// Look for other saves without requiring level.dat or a safe export path.
	if held := siblingRunning(container, primary); held != "" {
		return held, nil
	}
	if parent := filepath.Dir(primary); primary != container && parent != container {
		if held := siblingRunning(parent, primary); held != "" {
			return filepath.ToSlash(filepath.Join(filepath.Dir(name), held)), nil
		}
	}
	return "", errors.Join(containerErr, levelErr, probeErr)
}

func activeWorldPath(parent, name string) string {
	if filepath.IsAbs(name) {
		return filepath.Clean(name)
	}
	return filepath.Join(parent, name)
}

func activeLevelName(server string) (string, error) {
	data, err := liveWorldConfig(server, "server.properties")
	if err != nil {
		return "", err
	}
	return parseLevelName(data)
}

func siblingRunning(parent, primary string) string {
	// Unrelated folders may be inaccessible. Probe every available candidate.
	entries, _ := os.ReadDir(parent)
	for _, entry := range entries {
		if !entry.IsDir() && entry.Type()&os.ModeSymlink == 0 {
			continue
		}
		dir := filepath.Join(parent, entry.Name())
		if dir == primary {
			continue
		}
		if running, _ := probeSave(dir); running {
			return entry.Name()
		}
	}
	return ""
}

func probeSave(directory string) (bool, error) {
	lock := filepath.Join(directory, sessionLockName)
	info, err := os.Stat(lock)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, fmt.Errorf("%s is not a regular file", lock)
	}
	return probeLock(os.Open(lock))
}

func worldRunning(root *os.Root, directory string) (bool, error) {
	lock := path.Join(directory, sessionLockName)
	exists, err := worldFile(root, lock)
	if err != nil || !exists {
		return false, err
	}
	return probeLock(root.Open(filepath.FromSlash(lock)))
}

func probeLock(file *os.File, err error) (bool, error) {
	if err != nil {
		return false, err
	}
	defer file.Close()
	running, err := checkSessionLock(file)
	if err != nil {
		return false, fmt.Errorf("probe %s: %w", file.Name(), err)
	}
	return running, nil
}
