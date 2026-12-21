package main

import (
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/mclucy/lucy/script"
)

func scriptCommand(plan *script.Plan) *exec.Cmd {
	cmd := exec.Command(plan.Executable, plan.Args...)
	if strings.EqualFold(filepath.Base(plan.Executable), "cmd.exe") {
		// cmd /s /c strips the outer quotes itself. Go's default argument
		// quoting would insert backslashes before quotes inside the script.
		last := len(plan.Args) - 1
		cmd.SysProcAttr = &syscall.SysProcAttr{
			CmdLine: `cmd.exe ` + strings.Join(plan.Args[:last], " ") + ` "` + plan.Args[last] + `"`,
		}
	}
	return cmd
}
