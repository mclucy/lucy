package main

import (
	"errors"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/mclucy/lucy/script"
)

func execScript(plan *script.Plan) (int, error) {
	cmd := exec.Command(plan.Executable, plan.Args...)
	if strings.EqualFold(filepath.Base(plan.Executable), "cmd.exe") {
		// cmd /s /c strips the outer quotes itself. Go's default argument
		// quoting would insert backslashes before quotes inside the script.
		last := len(plan.Args) - 1
		cmd.SysProcAttr = &syscall.SysProcAttr{
			CmdLine: `cmd.exe ` + strings.Join(plan.Args[:last], " ") + ` "` + plan.Args[last] + `"`,
		}
	}
	cmd.Dir = plan.Directory
	cmd.Env = plan.Environ(os.Environ())
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr

	// The console delivers interrupts to the child too. Keep waiting for
	// its exit status instead of exiting while it shuts down.
	interrupts := make(chan os.Signal, 1)
	signal.Notify(interrupts, os.Interrupt)
	defer signal.Stop(interrupts)
	err := cmd.Run()
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		return exit.ExitCode(), nil
	}
	if err != nil {
		return 1, err
	}
	return 0, nil
}
