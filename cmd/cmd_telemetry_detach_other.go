//go:build !unix && !windows

package cmd

import "os/exec"

func detachProcess(_ *exec.Cmd) {}
