//go:build unix

// Package testlock emulates the server's FileChannel lock in test subprocesses.
package testlock

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

func World(path string) (*os.File, error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	lock := unix.Flock_t{Type: unix.F_WRLCK}
	if err := unix.FcntlFlock(file.Fd(), unix.F_SETLK, &lock); err != nil {
		return nil, errors.Join(err, file.Close())
	}
	return file, nil
}
