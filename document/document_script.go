package document

import (
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Script declares a shell command to run from the workspace root.
type Script struct {
	Command string `yaml:"command" json:"command"`
	Offline bool   `yaml:"offline,omitempty" json:"offline,omitzero"`
}

var scriptName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.:-]*$`)

func validateScripts(scripts map[string]Script) error {
	for name, script := range scripts {
		if !scriptName.MatchString(name) {
			return fmt.Errorf(
				"invalid script name %q: start with an ASCII letter, digit or underscore, then use those characters or . : -",
				name,
			)
		}
		if strings.TrimSpace(script.Command) == "" {
			return fmt.Errorf("scripts.%s.command must not be empty", name)
		}
		if !utf8.ValidString(script.Command) || strings.IndexByte(script.Command, 0) >= 0 {
			return fmt.Errorf("scripts.%s.command must be valid UTF-8 without NUL bytes", name)
		}
	}
	return nil
}
