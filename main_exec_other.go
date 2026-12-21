//go:build !unix

package main

import (
	"errors"
	"os"
	"os/exec"
	"os/signal"

	"github.com/mclucy/lucy/script"
)

func execScript(plan *script.Plan) (int, error) {
	cmd := scriptCommand(plan)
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
