//go:build unix

package main

import (
	"os"
	"slices"
	"syscall"

	"github.com/mclucy/lucy/script"
)

func execScript(plan *script.Plan) (int, error) {
	if err := os.Chdir(plan.Directory); err != nil {
		return 1, err
	}
	argv := slices.Concat([]string{plan.Executable}, plan.Args)
	err := syscall.Exec(plan.Executable, argv, plan.Environ(os.Environ()))
	// Exec only returns on failure.
	return 1, &os.PathError{Op: "exec", Path: plan.Executable, Err: err}
}
