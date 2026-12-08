package main

import (
	"os/exec"
	"strings"
	"testing"
)

// forbidden are the command, presentation, and CLI framework packages a
// library consumer must never pull in.
var forbidden = []string{
	"github.com/mclucy/lucy/cmd",
	"github.com/mclucy/lucy/internal/cli",
	"github.com/mclucy/lucy/terminal",
	"github.com/spf13/cobra",
	"charm.land/bubbletea",
	"charm.land/bubbles",
	"charm.land/lipgloss",
	"charm.land/huh",
	"charm.land/fang",
	"charm.land/glamour",
}

// TestPublicDependencySurface proves the consumer compiles from public
// packages alone: its dependency closure contains no command wiring or
// terminal UI.
func TestPublicDependencySurface(t *testing.T) {
	output, err := exec.Command("go", "list", "-deps", "./...").CombinedOutput()
	if err != nil {
		t.Fatalf("go list -deps ./...: %v\n%s", err, output)
	}
	for _, pkg := range strings.Split(string(output), "\n") {
		pkg = strings.TrimSpace(pkg)
		if pkg == "" {
			continue
		}
		for _, banned := range forbidden {
			if pkg == banned || strings.HasPrefix(pkg, banned+"/") {
				t.Errorf("consumer depends on forbidden package %s", pkg)
			}
		}
	}
}
