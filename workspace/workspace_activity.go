package workspace

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
)

// CheckRunningAt checks activity even before the first save. A primary lock
// must be readable; unrelated directories are probed only when accessible.
func CheckRunningAt(anchor string) (bool, error) {
	return serverRunning(ServerDirectory(anchor))
}

func serverRunning(server string) (bool, error) {
	primary := activeSavePath(server)
	if running, err := probeSave(primary); running || err != nil {
		return running, err
	}
	if siblingRunning(server, primary) {
		return true, nil
	}
	parent := filepath.Dir(primary)
	return parent != server && siblingRunning(parent, primary), nil
}

// Unlike export, activity follows the paths the server actually uses.
func activeSavePath(server string) string {
	fallback := filepath.Join(server, "world")
	properties := filepath.Join(server, "server.properties")
	info, err := os.Stat(properties)
	if err != nil || !info.Mode().IsRegular() {
		return fallback
	}
	file, err := os.Open(properties)
	if err != nil {
		return fallback
	}
	defer file.Close()
	name, err := readLevelName(file)
	if err != nil {
		return fallback
	}
	if filepath.IsAbs(name) {
		return name
	}
	return filepath.Join(server, name)
}

func siblingRunning(parent, primary string) bool {
	entries, _ := os.ReadDir(parent)
	for _, entry := range entries {
		if !entry.IsDir() && entry.Type()&os.ModeSymlink == 0 {
			continue
		}
		dir := filepath.Join(parent, entry.Name())
		if dir != primary {
			if running, _ := probeSave(dir); running {
				return true
			}
		}
	}
	return false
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
