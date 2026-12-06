//go:build !unix

package linkmode

// sharesInode is false because this platform cannot link files; a hardlink
// destination then keeps the requested write bits.
const sharesInode = false
