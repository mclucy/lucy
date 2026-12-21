package script

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

func shellPlan(root, command string) (*Plan, error) {
	shell := "/bin/sh"
	args := []string{"-c", command}
	if runtime.GOOS == "windows" {
		// Never search the workspace or the caller's PATH for cmd.exe.
		systemRoot := os.Getenv("SystemRoot")
		if !filepath.IsAbs(systemRoot) {
			return nil, errors.New("locate cmd.exe: SystemRoot must be an absolute path")
		}
		shell = filepath.Join(systemRoot, "System32", "cmd.exe")
		args = []string{"/d", "/s", "/c", command}
	}
	path, err := exec.LookPath(shell)
	if err != nil {
		return nil, fmt.Errorf("locate system shell: %w", err)
	}
	return &Plan{Executable: path, Args: args, Directory: root}, nil
}
