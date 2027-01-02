package cmd

import (
	"errors"
	"os"
	"path/filepath"
	"slices"

	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/internal/cli"
	"github.com/mclucy/lucy/internal/cli/completion"
	"github.com/mclucy/lucy/script"
	"github.com/mclucy/lucy/serverregistry"
	"github.com/spf13/cobra"
)

// ScriptPlan returns the foreground launch requested by a successful invocation,
// or nil for dry runs and commands that do not launch a process.
func (r *Runner) ScriptPlan() *script.Plan { return r.invocation.ScriptPlan }

// Routing through exec keeps script names out of command paths, telemetry
// and the JSON contract registry.
func (r *Runner) resolveScriptShortcut() *cobra.Command {
	cmd := r.invocationCommand()
	if cmd != r.root || !filepath.IsAbs(r.directory) {
		return cmd
	}
	exec, _, _ := r.root.Find([]string{"exec"})
	var server string
	args := cli.ScanArgs(exec, r.args, func(name, value string) {
		if name == completion.FlagServer {
			server = value
		}
	})
	if len(args) == 0 || isGuidanceName(args[0]) {
		return cmd
	}
	// A local flag before the command can hide a built-in from root.Find.
	if builtin, _, _ := r.root.Find(args[:1]); builtin != r.root {
		return cmd
	}
	if !routesToExec(r.directory, server, args[0]) {
		return cmd
	}
	r.args = slices.Concat([]string{"exec"}, r.args)
	r.root.SetArgs(r.args)
	return exec
}

// Let exec report workspace errors. Leave a genuinely unknown name to Cobra.
func routesToExec(root, server, name string) bool {
	if server != "" {
		registry, err := serverregistry.New()
		if err != nil {
			return true
		}
		entry, err := registry.Resolve(server)
		if err != nil {
			return true
		}
		root = entry.Path
	}
	file := document.ManifestFile(root)
	info, err := os.Stat(file.Path())
	if err != nil {
		return !errors.Is(err, os.ErrNotExist)
	}
	if !info.Mode().IsRegular() {
		return info.IsDir()
	}
	manifest, err := file.Read()
	if err != nil {
		return true
	}
	_, declared := manifest.Scripts[name]
	return declared
}
