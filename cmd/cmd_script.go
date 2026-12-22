package cmd

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"

	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/internal/cli/completion"
	"github.com/mclucy/lucy/script"
	"github.com/mclucy/lucy/serverregistry"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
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
	request := parseScriptArgs(exec, r.args)
	switch request.name {
	case "", "-", "help", "man", "completion", "__complete", "__completeNoDesc":
		// Cobra and Fang add their guidance commands later, during execution.
		return cmd
	}
	// A local flag before the command can hide a built-in from root.Find.
	if builtin, _, _ := r.root.Find([]string{request.name}); builtin != r.root {
		return cmd
	}
	if !request.routesToExec(r.directory) {
		return cmd
	}
	r.args = slices.Concat([]string{"exec"}, r.args)
	r.root.SetArgs(r.args)
	return exec
}

// Let exec report workspace errors. Leave a genuinely unknown name to Cobra.
func (request scriptArgs) routesToExec(root string) bool {
	if request.hasServer {
		registry, err := serverregistry.New()
		if err != nil {
			return true
		}
		entry, err := registry.Resolve(request.server)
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
	_, declared := manifest.Scripts[request.name]
	return declared
}

type scriptArgs struct {
	name      string
	server    string
	hasServer bool
	dryRun    bool
}

// ParseAll uses the command's flag arities without setting Cobra's flag values
// or marking them changed. A flag value is never a shortcut or a dry-run switch.
func parseScriptArgs(cmd *cobra.Command, args []string) scriptArgs {
	flags := pflag.NewFlagSet(cmd.Name(), pflag.ContinueOnError)
	flags.ParseErrorsAllowlist.UnknownFlagsHandling = pflag.IgnoreUnknownFlag
	flags.BoolP("help", "h", false, "")
	flags.AddFlagSet(cmd.Root().PersistentFlags())
	flags.AddFlagSet(cmd.Flags())
	var request scriptArgs
	err := flags.ParseAll(args, func(flag *pflag.Flag, value string) error {
		switch flag.Name {
		case completion.FlagServer:
			request.server, request.hasServer = value, true
		case "dry-run":
			request.dryRun, _ = strconv.ParseBool(value)
		}
		return nil
	})
	if err != nil || flags.ArgsLenAtDash() == 0 {
		return scriptArgs{}
	}
	request.name = flags.Arg(0)
	return request
}
