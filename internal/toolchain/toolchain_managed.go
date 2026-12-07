package toolchain

import (
	"path/filepath"

	"github.com/mclucy/lucy/internal/appdata"
)

// ManagedJavaRoot returns the per-user directory of downloaded Java runtimes.
func ManagedJavaRoot() (string, error) {
	root, err := appdata.Root()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "java"), nil
}
