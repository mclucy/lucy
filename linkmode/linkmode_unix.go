//go:build unix

package linkmode

// sharesInode reports that Hardlink can deploy a destination sharing the
// stored inode on this platform.
const sharesInode = true
