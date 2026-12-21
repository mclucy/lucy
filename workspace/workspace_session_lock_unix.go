//go:build unix || darwin || linux

package workspace

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// Java FileChannel uses POSIX record locks. On Linux, flock is independent,
// so a successful flock alone cannot establish that the world is idle.
// Both probes use shared access so concurrent observers cannot block each other.
func checkSessionLock(file *os.File) (bool, error) {
	lock := unix.Flock_t{Type: unix.F_RDLCK}
	if err := unix.FcntlFlock(file.Fd(), unix.F_GETLK, &lock); err != nil {
		return false, err
	}
	if lock.Type != unix.F_UNLCK {
		return true, nil
	}
	fd := int(file.Fd())
	err := unix.Flock(fd, unix.LOCK_SH|unix.LOCK_NB)
	if errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EAGAIN) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return false, unix.Flock(fd, unix.LOCK_UN)
}
