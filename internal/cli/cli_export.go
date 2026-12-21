package cli

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"charm.land/huh/v2"
	"github.com/mclucy/lucy/internal/cli/completion"
	"github.com/mclucy/lucy/internal/cli/help"
	"github.com/mclucy/lucy/internal/fsutil"
	"github.com/mclucy/lucy/operation"
	"github.com/mclucy/lucy/terminal/report"
	"github.com/mclucy/lucy/terminal/style"
	"github.com/spf13/cobra"
)

const exportSensitiveHint = "Remove credentials, use --exclude PATH, or supply a sanitized file with --replace PATH=FILE."

type exportFlags struct {
	opts         operation.ExportOptions
	output       string
	replacements []string
	dryRun       bool
}

// NewExportCommand builds the server project and installed server archive command.
func NewExportCommand(contracts *JSONContracts, inv *Invocation, apps AppProvider) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "export",
		Short: help.ExportShort,
		Long:  help.ExportLong,
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 && cmd.Flags().Changed("world") {
				return &report.Detail{
					Code:  CodeInvalidInvocation,
					Title: "export takes no positional arguments",
					Hint:  "Use --world=NAME or --world=all with an equals sign.",
				}
			}
			return cobra.NoArgs(cmd, args)
		},
		Example: "  lucy export --dry-run\n" +
			"  lucy export --world -o survival.lucy\n" +
			"  lucy export --world=creative --files accepted\n" +
			"  lucy export --exclude config/private.json --replace server.properties=public.properties\n" +
			"  lucy export --format tar.gz --world=all",
	}
	var f exportFlags
	flags := cmd.Flags()
	flags.StringVarP(&f.output, "output", "o", "", "Write to a new `FILE` (default: <server name>.<format>)")
	flags.StringVar(&f.opts.Format, "format", "", "Archive format: lucy, zip or tar.gz (default: output extension or lucy)")
	flags.StringVar(&f.opts.World, "world", "", "Include the primary world, --world=NAME or --world=all")
	flags.Lookup("world").NoOptDefVal = "primary"
	flags.StringVar(&f.opts.Files, "files", "", "Choose accepted or current contents for changed tracked files")
	flags.StringArrayVar(&f.opts.Include, "include", nil, "Include extra files matching a workspace-relative `GLOB` (repeatable)")
	flags.StringArrayVar(&f.opts.Exclude, "exclude", nil, "Exclude files matching a workspace-relative `GLOB` (repeatable)")
	flags.StringArrayVar(&f.replacements, "replace", nil, "Replace a workspace file in the archive with `PATH=FILE` (repeatable)")
	flags.BoolVar(&f.opts.IgnoreUnmanaged, "ignore-unmanaged", false, "Omit unmanaged packages from the project")
	flags.BoolVar(&f.dryRun, "dry-run", false, "Show the archive plan and review findings without writing a file")
	AddLongFlag(cmd)
	completion.RegisterPathFlag(cmd, "output")
	completion.RegisterFlagCandidates(cmd, "format", completion.StaticCandidateProvider([]completion.CompletionCandidate{
		{Value: "lucy"}, {Value: "zip"}, {Value: "tar.gz"},
	}))
	completion.RegisterFlagCandidates(cmd, "files", completion.StaticCandidateProvider([]completion.CompletionCandidate{
		{Value: "accepted"}, {Value: "current"},
	}))
	completion.RegisterFlagCandidates(cmd, "world", completion.StaticCandidateProvider([]completion.CompletionCandidate{
		{Value: "primary"}, {Value: "all"},
	}))
	return (Command[*operation.ExportResult]{
		Cobra: cmd,
		Sink:  Operation,
		Run: func(cmd *cobra.Command, out *Output, _ []string) (*operation.ExportResult, error) {
			return f.run(cmd, out, apps)
		},
		Text: renderExportResult,
	}).Register(contracts, inv)
}

func (f *exportFlags) resolve(cmd *cobra.Command, root string) error {
	for _, name := range []string{"world", "files", "format", "output"} {
		if flag := cmd.Flags().Lookup(name); flag.Changed && strings.TrimSpace(flag.Value.String()) == "" {
			return &report.Detail{Code: CodeInvalidInvocation, Title: "--" + name + " cannot be empty"}
		}
	}
	if f.output != "" {
		f.output = strings.TrimSpace(f.output)
		if f.output == "-" || os.IsPathSeparator(f.output[len(f.output)-1]) {
			return &report.Detail{Code: CodeInvalidInvocation, Title: "--output requires a file path"}
		}
		f.output = resolveInvocationPath(root, f.output)
		lower := strings.ToLower(f.output)
		for _, format := range []string{"lucy", "zip", "tar.gz"} {
			if !strings.HasSuffix(lower, "."+format) {
				continue
			}
			if f.opts.Format != "" && f.opts.Format != format {
				return &report.Detail{
					Code:  CodeInvalidInvocation,
					Title: "--format does not match the --output extension",
					Hint:  "Use --format " + format + " or change the file extension.",
				}
			}
			f.opts.Format = format
			break
		}
	}
	if len(f.replacements) > 0 {
		f.opts.Replace = make(map[string]string, len(f.replacements))
	}
	for _, replacement := range f.replacements {
		path, file, ok := strings.Cut(replacement, "=")
		if !ok || strings.TrimSpace(path) == "" || strings.TrimSpace(file) == "" {
			return &report.Detail{Code: CodeInvalidInvocation, Title: "--replace expects PATH=FILE"}
		}
		if _, duplicate := f.opts.Replace[path]; duplicate {
			return &report.Detail{Code: CodeInvalidInvocation, Title: "use --replace only once per path"}
		}
		f.opts.Replace[path] = resolveInvocationPath(root, file)
	}
	return nil
}

func (f exportFlags) run(cmd *cobra.Command, out *Output, apps AppProvider) (*operation.ExportResult, error) {
	root := out.inv.Directory
	if err := f.resolve(cmd, root); err != nil {
		return nil, err
	}
	machine, err := apps()
	if err != nil {
		return nil, err
	}
	ctx := cmd.Context()
	gate := NewPromptGate(cmd, out.inv)
	plan, err := machine.Operations.PlanExport(ctx, root, f.opts)
	if drift, ok := errors.AsType[*operation.ExportDriftError](err); ok {
		if !gate.Available() {
			return nil, &report.Detail{
				Code:  "export.files_drift",
				Title: "tracked files differ from their accepted revisions",
				Lines: drift.Paths,
				Hint:  "Use --files=accepted for the recorded contents or --files=current for the working files.",
				Cause: err,
			}
		}
		f.opts.Files, err = promptExportFiles(ctx, gate, drift.Paths)
		if err != nil {
			return nil, err
		}
		plan, err = machine.Operations.PlanExport(ctx, root, f.opts)
	}
	if err != nil {
		return nil, err
	}
	if f.output == "" {
		// A manifest name is a display label, not a trusted relative path.
		name := plan.Name + "." + plan.Format
		if !filepath.IsLocal(name) || strings.ContainsAny(name, `/\:`) {
			return nil, errors.New("server name cannot be used as a filename; choose a file with --output")
		}
		f.output = filepath.Join(root, name)
	}
	if f.dryRun {
		return &operation.ExportResult{Plan: plan, Output: f.output}, nil
	}
	if len(plan.Sensitive) > 0 {
		return nil, &report.Detail{
			Code:  "export.sensitive",
			Title: "export blocked: files may contain credentials",
			Lines: plan.Sensitive,
			Hint:  exportSensitiveHint,
		}
	}
	if !out.JSON() {
		writeExportPlan(out.Human(), plan, flagBool(cmd, FlagLong))
	}
	return publishExport(ctx, machine.Operations, plan, f.output)
}

func promptExportFiles(ctx context.Context, gate PromptGate, paths []string) (string, error) {
	var choice string
	form := huh.NewForm(huh.NewGroup(huh.NewSelect[string]().
		Title("Which revisions should the archive contain?").
		Description("Changed tracked files: "+joinLimited(paths, 10)).
		Options(
			huh.NewOption("Accepted revisions", "accepted"),
			huh.NewOption("Current working files", "current"),
			huh.NewOption("Cancel", ""),
		).Value(&choice))).WithInput(gate.Input()).WithOutput(gate.Output())
	if err := RunPrompt(ctx, form); err != nil {
		return "", err
	}
	if choice == "" {
		return "", ErrPromptAborted
	}
	return choice, nil
}

// publishExport streams into a private sibling and publishes only after the
// writer has checked its inputs again and the archive is closed and durable.
func publishExport(
	ctx context.Context,
	service *operation.Service,
	plan *operation.ExportPlan,
	output string,
) (_ *operation.ExportResult, resultErr error) {
	dir, base := filepath.Split(output)
	if err := fsutil.MkdirAllPrivate(dir); err != nil {
		return nil, fmt.Errorf("prepare export directory: %w", err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("open export directory: %w", err)
	}
	defer func() { resultErr = errors.Join(resultErr, root.Close()) }()
	if _, err := root.Lstat(base); err == nil {
		return nil, exportOutputExists(output)
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("inspect export destination: %w", err)
	}
	stage := ".lucy-export-" + rand.Text()
	file, err := root.OpenFile(stage, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, fmt.Errorf("create temporary archive: %w", err)
	}
	defer func() {
		if resultErr != nil {
			if err := root.Remove(stage); err != nil && !errors.Is(err, os.ErrNotExist) {
				resultErr = errors.Join(resultErr, fmt.Errorf("remove temporary archive: %w", err))
			}
		}
	}()
	result, err := service.Export(ctx, plan, file)
	if err == nil {
		err = fsutil.Barrier(file)
	}
	if err := errors.Join(err, file.Close(), ctx.Err()); err != nil {
		return nil, fmt.Errorf("write export archive: %w", err)
	}
	if err := fsutil.RenameRootNoReplace(root, stage, base); err != nil {
		if errors.Is(err, os.ErrExist) {
			return nil, exportOutputExists(output)
		}
		return nil, fmt.Errorf("publish export archive: %w", err)
	}
	result.Output = output
	return result, nil
}

func exportOutputExists(output string) error {
	return &report.Detail{
		Code:  "export.output_exists",
		Title: "export destination already exists: " + output,
		Hint:  "Choose a new file with --output.",
		Cause: os.ErrExist,
	}
}

func renderExportResult(cmd *cobra.Command, out *Output, _ []string, result *operation.ExportResult) error {
	w := out.Human()
	path := displayCreatePath(result.Output, out.inv.Directory)
	if result.Written == 0 {
		writeExportPlan(w, result.Plan, flagBool(cmd, FlagLong))
		fmt.Fprintf(w, "Dry run: no archive written to %s\n", path)
		return nil
	}
	fmt.Fprintf(w, "Exported %s (%s)\n", path, style.FormatBytesDecimal(result.Written))
	return nil
}

func writeExportPlan(w io.Writer, plan *operation.ExportPlan, long bool) {
	fmt.Fprintf(w, "Export plan for %s (%s)\n", plan.Name, plan.Format)
	fmt.Fprintf(w, "  Packages: %d\n  Tracked files: %d\n", plan.Packages, plan.Tracked)
	if len(plan.Worlds) == 0 {
		fmt.Fprintln(w, "  Worlds: none (use --world to include the primary world)")
	} else {
		fmt.Fprintf(w, "  Worlds: %s (includes player data)\n", archiveWorlds(plan.Worlds))
	}
	fmt.Fprintf(w, "  Size: %s uncompressed, %s\n", style.FormatBytesDecimal(plan.Bytes), countLabel(len(plan.Entries), "file"))
	if long {
		for _, name := range plan.Entries {
			fmt.Fprintf(w, "    %s\n", name)
		}
	}
	for _, warning := range plan.Warnings {
		fmt.Fprintf(w, "  Warning: %s\n", warning)
	}
	if len(plan.Sensitive) > 0 {
		fmt.Fprintln(w, "  Export blocked: files may contain credentials")
		for _, path := range plan.Sensitive {
			fmt.Fprintf(w, "    %s\n", path)
		}
		fmt.Fprintf(w, "  %s\n", exportSensitiveHint)
	}
}

func archiveWorlds(worlds []string) string {
	if len(worlds) == 0 {
		return "none"
	}
	return joinLimited(worlds, 8)
}
