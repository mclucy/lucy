package script

import (
	"maps"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
)

// Plan describes a foreground process without starting it. Args excludes the
// executable. The caller chooses the base environment and owns execution.
// For cmd.exe /d /s /c on Windows, pass the final argument verbatim between
// double quotes in SysProcAttr.CmdLine. Go's default escaping changes it.
type Plan struct {
	Executable string      `json:"executable"`
	Args       []string    `json:"args"`
	Directory  string      `json:"directory"`
	Env        Environment `json:"env"`
	Warnings   []string    `json:"warnings,omitempty"`
}

// Environment contains only changes to the caller's environment. PrependPath
// lists directories in search order, applied after Set.
type Environment struct {
	Set         map[string]string `json:"set,omitempty"`
	PrependPath []string          `json:"prepend_path,omitempty"`
}

// Environ returns a new child environment with PWD set to the working
// directory. As in os/exec, the last occurrence of a base variable wins.
func (p *Plan) Environ(base []string) []string {
	env := make([]string, 0, len(base)+len(p.Env.Set)+2)
	env = append(env, base...)
	for _, key := range slices.Sorted(maps.Keys(p.Env.Set)) {
		env = append(env, key+"="+p.Env.Set[key])
	}
	if p.Directory != "" {
		env = append(env, "PWD="+p.Directory)
	}
	if len(p.Env.PrependPath) != 0 {
		const sep = string(os.PathListSeparator)
		path := strings.Join(p.Env.PrependPath, sep)
		for _, entry := range slices.Backward(env) {
			key, inherited, ok := strings.Cut(entry, "=")
			if !ok || key != "PATH" && (runtime.GOOS != "windows" || !strings.EqualFold(key, "PATH")) {
				continue
			}
			if inherited != "" {
				path += sep + inherited
			}
			break
		}
		env = append(env, "PATH="+path)
	}
	return (&exec.Cmd{Env: env}).Environ()
}
