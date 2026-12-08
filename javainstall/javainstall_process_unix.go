//go:build unix

package javainstall

import (
	"os"
	"syscall"
)

// interruptCommand asks process to stop; sudo relays the signal and waits.
func interruptCommand(process *os.Process) error {
	return process.Signal(os.Interrupt)
}

// commandExitUnconfirmed reports a signal other than the expected SIGINT.
func commandExitUnconfirmed(state *os.ProcessState, canceled bool) bool {
	if state == nil {
		return false
	}
	status, ok := state.Sys().(syscall.WaitStatus)
	if !ok || !status.Signaled() {
		return false
	}
	return !canceled || status.Signal() != syscall.SIGINT
}
