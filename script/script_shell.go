package script

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

func shellPlan(root, command string) (*Plan, error) {
	if runtime.GOOS == "windows" {
		// A YAML block can end in a newline. cmd.exe /c stops at the first one.
		command = strings.Trim(command, "\r\n")
		if strings.ContainsAny(command, "\r\n") {
			return nil, errors.New("Windows scripts must use one line; join commands with && or call a .bat file")
		}
		// Never search the workspace or the caller's PATH for cmd.exe.
		systemRoot := os.Getenv("SystemRoot")
		if !filepath.IsAbs(systemRoot) {
			return nil, errors.New("locate cmd.exe: SystemRoot must be an absolute path")
		}
		return &Plan{
			Executable: filepath.Join(systemRoot, "System32", "cmd.exe"),
			Args:       []string{"/d", "/s", "/c", command},
			Directory:  root,
		}, nil
	}
	return &Plan{Executable: "/bin/sh", Args: []string{"-c", command}, Directory: root}, nil
}
