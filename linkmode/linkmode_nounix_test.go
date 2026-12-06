//go:build !unix

package linkmode

import "testing"

// This platform cannot link a stored inode, so hardlink deploys a plain copy
// that keeps the requested write bits.
func TestPermWithoutLinking(t *testing.T) {
	if got := Hardlink.Perm(0o644); got != 0o644 {
		t.Fatalf("hardlink perm = %#o, want %#o", got, 0o644)
	}
}
