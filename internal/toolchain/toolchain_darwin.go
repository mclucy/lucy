package toolchain

import (
	"context"
	"os/exec"
	"syscall"
)

const (
	javaExecutableName  = "java"
	javacExecutableName = "javac"
)

func systemJavaRoots() []string {
	return []string{"/Library/Java/JavaVirtualMachines", "/opt/homebrew/opt", "/usr/local/opt"}
}

func probeCommand(ctx context.Context, executable string, arguments ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, executable, arguments...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	return cmd
}
