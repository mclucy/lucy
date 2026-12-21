package script

import (
	"maps"
	"os"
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
	positions := make(map[string]int, cap(env))
	put := func(key, entry string) {
		if runtime.GOOS == "windows" {
			key = strings.ToUpper(key)
		}
		if i, ok := positions[key]; ok {
			env[i] = entry
			return
		}
		positions[key] = len(env)
		env = append(env, entry)
	}
	for _, entry := range base {
		key, _, ok := strings.Cut(entry, "=")
		if !ok || key == "" {
			// Preserve Windows drive entries such as =C:=C:\work.
			env = append(env, entry)
			continue
		}
		put(key, entry)
	}
	for _, key := range slices.Sorted(maps.Keys(p.Env.Set)) {
		put(key, key+"="+p.Env.Set[key])
	}
	if p.Directory != "" {
		put("PWD", "PWD="+p.Directory)
	}
	if len(p.Env.PrependPath) != 0 {
		const sep = string(os.PathListSeparator)
		path := strings.Join(p.Env.PrependPath, sep)
		if i, ok := positions["PATH"]; ok {
			if _, inherited, _ := strings.Cut(env[i], "="); inherited != "" {
				path += sep + inherited
			}
		}
		put("PATH", "PATH="+path)
	}
	return env
}
