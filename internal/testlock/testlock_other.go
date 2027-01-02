//go:build !unix

package testlock

import "github.com/mclucy/lucy/internal/fsutil"

func World(path string) (*fsutil.FileLock, error) {
	return fsutil.LockFile(path)
}
