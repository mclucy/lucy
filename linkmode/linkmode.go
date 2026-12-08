// Package linkmode names how stored content reaches a destination. It is a
// leaf package so library consumers and internal mechanisms share one closed
// set of modes.
package linkmode

import (
	"fmt"
	"os"
)

// Mode selects how stored content reaches a destination.
type Mode string

const (
	// Clone shares the stored blocks through a copy-on-write clone where the
	// filesystem supports it and copies the bytes elsewhere. A later write to
	// the destination never reaches the stored content.
	Clone Mode = "clone"
	// Hardlink shares the stored inode. A process that writes the destination
	// in place also changes the stored content, so this mode is opt-in and
	// deploys read-only files where the platform links inodes.
	Hardlink Mode = "hardlink"
)

// Parse reads a configured link mode. An empty value selects Clone.
func Parse(value string) (Mode, error) {
	switch Mode(value) {
	case "", Clone:
		return Clone, nil
	case Hardlink:
		return Hardlink, nil
	default:
		return "", fmt.Errorf("unknown link mode %q; use %q or %q", value, Clone, Hardlink)
	}
}

// Perm reports the permission set a destination requests under this mode. A
// hardlink shares the store inode, so the destination is read-only; a clone or
// a copy keeps the requested permissions. A platform that cannot link files
// deploys a copy, so it keeps those permissions too.
func (m Mode) Perm(requested os.FileMode) os.FileMode {
	if m == Hardlink && sharesInode {
		return requested &^ 0o222
	}
	return requested
}
