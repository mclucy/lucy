//go:build !unix

package javainstall

import "os"

// interruptCommand kills because the platform delivers no interrupt.
func interruptCommand(process *os.Process) error {
	return process.Kill()
}

// commandExitUnconfirmed is always false without signals.
func commandExitUnconfirmed(*os.ProcessState, bool) bool {
	return false
}
