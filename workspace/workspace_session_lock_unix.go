//go:build unix || darwin || linux

package workspace

import (
	"os"

	"golang.org/x/sys/unix"
)

// Java FileChannel holds a POSIX record lock. Query it without taking a
// conflicting lock while the server starts.
func checkSessionLock(file *os.File) (bool, error) {
	lock := unix.Flock_t{Type: unix.F_RDLCK}
	if err := unix.FcntlFlock(file.Fd(), unix.F_GETLK, &lock); err != nil {
		return false, err
	}
	return lock.Type != unix.F_UNLCK, nil
}
