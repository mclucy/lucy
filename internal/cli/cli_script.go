package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/mclucy/lucy/internal/cli/completion"
	"github.com/mclucy/lucy/internal/cli/help"
	"github.com/mclucy/lucy/script"
	"github.com/mclucy/lucy/terminal/report"
	"github.com/mclucy/lucy/terminal/style"
	"github.com/spf13/cobra"
)

func NewExecCommand(
	contracts *JSONContracts,
	inv *Invocation,
	apps AppProvider,
) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "exec <script>",
		Aliases: []string{"x"},
		Short:   help.ExecShort,
		Long:    help.ExecLong,
		Args:    cobra.MaximumNArgs(1),
		ValidArgsFunction: func(cmd *cobra.Command, args []string, prefix string) ([]string, cobra.ShellCompDirective) {
			if len(args) != 0 {
				return completion.CompleteNothing()
			}
			root := completion.CompletionDirectory(cmd, inv.Directory)
			return completion.CompleteNoFiles(completion.FilterByPrefix(completion.ScriptCandidates(root), prefix))
		},
	}
	return registerScriptCommand(
		contracts,
		inv,
		apps,
		cmd,
		func(ctx context.Context, scripts *script.Service, args []string) (*script.Plan, error) {
			var name string
			if len(args) != 0 {
				name = args[0]
			}
			plan, err := scripts.Plan(ctx, inv.Directory, name)
			if _, ok := errors.AsType[*script.NameError](err); ok {
				return nil, &report.Detail{
					Title: err.Error(),
					Code:  CodeInvalidInvocation,
					Cause: err,
				}
			}
			return plan, err
		},
	)
}

func NewRunCommand(
	contracts *JSONContracts,
	inv *Invocation,
	apps AppProvider,
) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "run",
		Short: help.RunShort,
		Long:  help.RunLong,
		Args:  cobra.NoArgs,
	}
	useDefault := cmd.Flags().Bool("default", false, "Skip scripts.run and start the installed server; startup checks still apply")
	return registerScriptCommand(
		contracts,
		inv,
		apps,
		cmd,
		func(ctx context.Context, scripts *script.Service, _ []string) (*script.Plan, error) {
			return scripts.PlanRun(ctx, inv.Directory, script.RunOptions{Default: *useDefault})
		},
	)
}

func registerScriptCommand(
	contracts *JSONContracts,
	inv *Invocation,
	apps AppProvider,
	cmd *cobra.Command,
	plan func(context.Context, *script.Service, []string) (*script.Plan, error),
) *cobra.Command {
	dryRun := cmd.Flags().Bool("dry-run", false, "Show the execution plan without starting the process")
	cmd.Args = cobra.MatchAll(cmd.Args, func(cmd *cobra.Command, _ []string) error {
		if !*dryRun && JSONMode(cmd) != JSONNone {
			return &report.Detail{
				Title: "--json and --json-compact require --dry-run",
				Code:  CodeInvalidInvocation,
				Hint:  "Add --dry-run to inspect the plan, or omit the JSON flags to execute it.",
			}
		}
		return nil
	})
	return (Command[*script.Plan]{
		Cobra: cmd,
		Sink:  Query,
		Run: func(cmd *cobra.Command, _ *Output, args []string) (*script.Plan, error) {
			machine, err := apps()
			if err != nil {
				return nil, err
			}
			return plan(cmd.Context(), machine.Scripts, args)
		},
		Text: func(_ *cobra.Command, out *Output, _ []string, result *script.Plan) error {
			for _, warning := range result.Warnings {
				out.Warn(errors.New(warning))
			}
			if !*dryRun {
				inv.ScriptPlan = result
				return nil
			}
			return out.Document(func(w io.Writer, screen style.Terminal) error {
				return renderScriptPlan(w, screen, out.inv.Theme, result)
			})
		},
	}).Register(contracts, inv)
}

// The preview is for reading. The JSON plan preserves exact argument values.
func renderScriptPlan(w io.Writer, screen style.Terminal, theme style.Theme, plan *script.Plan) error {
	var facts style.FactTable
	if shell, command, ok := shellCommand(plan); ok {
		facts.Add("Command", commandText(command))
		facts.Add("Shell", shell)
	} else {
		facts.Add("Command", quoteCommand(plan.Executable, plan.Args))
	}
	facts.Add("Directory", quoteArg(plan.Directory))
	if env := environmentText(plan.Env, theme); env != "" {
		facts.Add("Environment", env)
	}
	width := screen.Width
	if !screen.IsTTY {
		// Piped output keeps every command line and path whole.
		width = facts.UnwrappedWidth(width)
	}
	_, err := fmt.Fprintln(w, facts.Render(width, theme))
	return err
}

// shellFlags lists the arguments that precede a declared command for the
// POSIX shell and for cmd.exe.
var shellFlags = [][]string{{"-c"}, {"/d", "/s", "/c"}}

func shellCommand(plan *script.Plan) (shell, command string, ok bool) {
	for _, flags := range shellFlags {
		if len(plan.Args) == len(flags)+1 && slices.Equal(plan.Args[:len(flags)], flags) {
			return quoteCommand(plan.Executable, flags), plan.Args[len(flags)], true
		}
	}
	return "", "", false
}

// commandText keeps a declared command's lines readable, with tabs shown as
// spaces. A command with any other control, invisible, or invalid character
// is shown as one quoted string, so no line break or terminal sequence can
// be hidden.
func commandText(command string) string {
	lines := strings.TrimRight(command, "\n")
	hidden := func(r rune) bool { return r != '\n' && r != '\t' && !unicode.IsPrint(r) }
	if lines == "" || !utf8.ValidString(lines) || strings.IndexFunc(lines, hidden) >= 0 {
		return strconv.Quote(command)
	}
	return strings.ReplaceAll(lines, "\t", "    ")
}

func quoteCommand(executable string, args []string) string {
	var line strings.Builder
	line.WriteString(quoteArg(executable))
	for _, arg := range args {
		line.WriteByte(' ')
		line.WriteString(quoteArg(arg))
	}
	return line.String()
}

// Escape invisible characters instead of passing them through to the terminal.
func quoteArg(arg string) string {
	switch {
	case arg == "":
		return "''"
	case !utf8.ValidString(arg) || strings.IndexFunc(arg, func(r rune) bool { return !unicode.IsPrint(r) }) >= 0:
		return strconv.Quote(arg)
	case strings.IndexFunc(arg, unsafeWordRune) < 0:
		return arg
	default:
		return "'" + strings.ReplaceAll(arg, "'", `'\''`) + "'"
	}
}

func unsafeWordRune(r rune) bool {
	switch {
	case unicode.IsLetter(r), unicode.IsDigit(r), strings.ContainsRune("@%+=:,./-_", r):
		return false
	case r == '\\':
		// Windows paths read as written; a POSIX shell would drop the backslash.
		return runtime.GOOS != "windows"
	default:
		return true
	}
}

// environmentText lists each change as an assignment. PATH shows the caller's
// value it extends.
func environmentText(env script.Environment, theme style.Theme) string {
	lines := make([]string, 0, len(env.Set)+1)
	for _, key := range slices.Sorted(maps.Keys(env.Set)) {
		lines = append(lines, key+"="+quoteArg(env.Set[key]))
	}
	if len(env.PrependPath) != 0 {
		separator := string(os.PathListSeparator)
		caller := "$PATH"
		if runtime.GOOS == "windows" {
			caller = "%PATH%"
		}
		lines = append(lines, "PATH="+
			quoteArg(strings.Join(env.PrependPath, separator))+
			theme.Muted(separator+caller))
	}
	return strings.Join(lines, "\n")
}
