package fsutil

import (
	"errors"
	"os"
)

// copyFile places the content of src at dst with mode through a staged
// publish, so an interrupted copy never leaves a partial dst.
func copyFile(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	return errors.Join(atomicCopy(in, dst, mode), in.Close())
}
