package script

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

func shellPlan(root, command string) (*Plan, error) {
	var shell string
	var args []string
	if runtime.GOOS == "windows" {
		var err error
		args, err = cmdArgs(command)
		if err != nil {
			return nil, err
		}
		// Never search the workspace or the caller's PATH for cmd.exe.
		systemRoot := os.Getenv("SystemRoot")
		if !filepath.IsAbs(systemRoot) {
			return nil, errors.New("locate cmd.exe: SystemRoot must be an absolute path")
		}
		shell = filepath.Join(systemRoot, "System32", "cmd.exe")
	} else {
		shell = "/bin/sh"
		args = []string{"-c", command}
	}
	path, err := exec.LookPath(shell)
	if err != nil {
		return nil, fmt.Errorf("locate system shell: %w", err)
	}
	return &Plan{Executable: path, Args: args, Directory: root}, nil
}

func cmdArgs(command string) ([]string, error) {
	// A YAML block can end in a newline. cmd.exe /c stops at the first one.
	command = strings.Trim(command, "\r\n")
	if strings.ContainsAny(command, "\r\n") {
		return nil, errors.New("Windows scripts must use one line; join commands with && or call a .bat file")
	}
	return []string{"/d", "/s", "/c", command}, nil
}
