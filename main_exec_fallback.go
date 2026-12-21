//go:build !unix && !windows

package main

import (
	"os/exec"

	"github.com/mclucy/lucy/script"
)

func scriptCommand(plan *script.Plan) *exec.Cmd {
	return exec.Command(plan.Executable, plan.Args...)
}
