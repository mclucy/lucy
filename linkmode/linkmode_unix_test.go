//go:build unix

package linkmode

import "testing"

// A hardlink shares the stored inode on this platform, so the destination must
// stay read-only and a clone must keep the requested mode.
func TestPermOnUnix(t *testing.T) {
	if got := Hardlink.Perm(0o644); got != 0o444 {
		t.Fatalf("hardlink perm = %#o, want %#o", got, 0o444)
	}
	if got := Clone.Perm(0o644); got != 0o644 {
		t.Fatalf("clone perm = %#o, want %#o", got, 0o644)
	}
}
