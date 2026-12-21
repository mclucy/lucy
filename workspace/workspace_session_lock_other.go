//go:build !windows && !unix && !linux && !darwin

package workspace

import (
	"errors"
	"os"
)

func checkSessionLock(*os.File) (bool, error) {
	return false, errors.ErrUnsupported
}
