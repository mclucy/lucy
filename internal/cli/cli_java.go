package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"

	"charm.land/huh/v2"
	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/internal/cli/completion"
	"github.com/mclucy/lucy/internal/cli/help"
	"github.com/mclucy/lucy/java"
	"github.com/mclucy/lucy/javaruntime"
	"github.com/mclucy/lucy/log"
	"github.com/mclucy/lucy/operation"
	"github.com/mclucy/lucy/terminal/report"
	"github.com/mclucy/lucy/terminal/style"
	"github.com/spf13/cobra"
)

const flagJavaDistributionName = "distribution"

// javaChoices lists the long-term support releases that the interactive form
// offers next to the installed major versions.
var javaChoices = []int{8, 11, 17, 21, 25}

func NewJavaCommand(
	contracts *JSONContracts,
	inv *Invocation,
	apps AppProvider,
) *cobra.Command {
	javaCmd := &cobra.Command{
		Use:   "java",
		Short: help.JavaShort,
		Args:  cobra.NoArgs,
		RunE:  func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	MarkHelpOnly(javaCmd)
	list := leaf(contracts, inv, &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   help.JavaListShort,
		Args:    cobra.NoArgs,
	}, Query,
		func(cmd *cobra.Command, _ *Output, args []string) (javaListView, error) {
			return actionJavaList(cmd, inv, apps, args)
		}, renderJavaList)
	use := leaf(contracts, inv, &cobra.Command{
		Use:   "use [version|auto]",
		Short: help.JavaUseShort,
		Long:  help.JavaUseLong,
		Args:  cobra.MaximumNArgs(1),
	}, Operation,
		func(cmd *cobra.Command, _ *Output, args []string) (*operation.JavaChangeResult, error) {
			return actionJavaUse(cmd, inv, apps, args)
		}, renderJavaUse)
	use.ValidArgsFunction = func(
		cmd *cobra.Command,
		args []string,
		toComplete string,
	) ([]string, cobra.ShellCompDirective) {
		if len(args) >= 1 {
			return completion.CompleteNothing()
		}
		root := completion.CompletionDirectory(cmd, inv.Directory)
		return completion.CompleteNoFiles(completion.FilterByPrefix(
			completion.JavaVersionCandidates(cmd.Context(), root, inv.Logger),
			toComplete,
		))
	}
	use.Flags().String(flagJavaDistributionName, "",
		"Pin a Java distribution in lucy.yaml, or auto to accept any")
	completion.RegisterFlagCandidates(use, flagJavaDistributionName,
		completion.StaticCandidateProvider(
			completion.JavaDistributionCandidates()))
	javaCmd.AddCommand(list, use)
	return javaCmd
}

// javaListView is the machine-readable `java list` result.
type javaListView struct {
	Requirement *javaruntime.Requirement `json:"requirement,omitempty"`
	Selection   javaruntime.Check        `json:"selection,omitempty"`
	Runtimes    []javaRuntimeView        `json:"runtimes"`
}

type javaRuntimeView struct {
	javaruntime.Runtime
	Selected bool     `json:"selected"`
	Problems []string `json:"problems,omitempty"`
}

func actionJavaList(cmd *cobra.Command, inv *Invocation, apps AppProvider, _ []string) (javaListView, error) {
	ctx := cmd.Context()
	requirement, err := lockedJavaRequirement(inv.Directory, inv)
	if err != nil {
		return javaListView{}, err
	}
	runtimes, err := javaruntime.Discover(ctx, inv.Logger)
	if err != nil {
		return javaListView{}, err
	}
	view := javaListView{Requirement: requirement, Runtimes: []javaRuntimeView{}}
	if requirement != nil {
		machine, err := apps()
		if err != nil {
			return javaListView{}, err
		}
		settings, err := machine.Settings(inv.Directory)
		if err != nil {
			return javaListView{}, err
		}
		home, configPath, err := settings.JavaHome()
		if err != nil {
			return javaListView{}, err
		}
		if view.Selection, err = javaruntime.Select(ctx,
			javaruntime.Config{Home: home, ConfigPath: configPath}, *requirement, inv.Logger); err != nil {
			return javaListView{}, err
		}
	}
	for _, runtime := range runtimes {
		entry := javaRuntimeView{Runtime: runtime}
		if requirement != nil {
			entry.Problems = requirement.Misses(runtime)
		}
		if view.Selection != nil {
			if selected, ok := view.Selection.Selected(); ok {
				entry.Selected = selected.Home == runtime.Home
			}
		}
		view.Runtimes = append(view.Runtimes, entry)
	}
	return view, nil
}

func renderJavaList(
	cmd *cobra.Command,
	out *Output,
	_ []string,
	view javaListView,
) error {
	if err := out.Document(func(writer io.Writer, _ style.Terminal) error {
		if view.Requirement == nil {
			fmt.Fprintf(writer, "No %s; run lucy install to resolve the Java the server asks for.\n",
				document.LockFilename)
		} else {
			writeJavaRequirement(writer, view.Requirement, out.inv.Theme)
		}
		if configured, ok := view.Selection.(javaruntime.Configured); ok {
			fmt.Fprintf(writer, "%s selects %s\n", configured.ConfigPath, configured.Home)
		}
		fmt.Fprintln(writer)
		if len(view.Runtimes) == 0 {
			fmt.Fprintln(writer, "No Java runtime found.")
		}
		for _, entry := range view.Runtimes {
			writeJavaRuntime(writer, entry, view.Requirement != nil, out.inv.Theme)
		}
		return nil
	}); err != nil {
		return err
	}
	if view.Selection != nil {
		reporter := report.New(cmd.ErrOrStderr(), out.inv.Theme)
		for _, warning := range javaWarnings(view.Selection) {
			reporter.Warn(warning)
		}
	}
	return nil
}

func writeJavaRequirement(out io.Writer, requirement *javaruntime.Requirement, theme style.Theme) {
	target := strconv.Itoa(requirement.Target())
	fmt.Fprintf(out, "%s %s\n", theme.Accent("Requires"),
		javaSpecLabel(target, requirement.Distribution))
	width := 0
	for _, c := range requirement.Constraints {
		width = max(width, len(c.Source()))
	}
	for _, c := range requirement.Constraints {
		fmt.Fprintf(out, "  %-*s  %s\n", width, c.Source(), theme.Muted(c.Expression()))
	}
}

func writeJavaRuntime(out io.Writer, entry javaRuntimeView, checked bool, theme style.Theme) {
	marker := " "
	switch {
	case !checked:
	case len(entry.Problems) == 0:
		marker = theme.Success("✓")
	default:
		marker = theme.Failure("✗")
	}
	fmt.Fprintf(out, "%s %-3d %-12s %-22s %s",
		marker, entry.Major, entry.Version, entry.Build(), theme.Muted(entry.Home))
	if entry.Selected {
		fmt.Fprint(out, " "+theme.Accent("(selected)"))
	}
	fmt.Fprintln(out)
}

func actionJavaUse(cmd *cobra.Command, inv *Invocation, apps AppProvider, args []string) (*operation.JavaChangeResult, error) {
	root := inv.Directory
	machine, err := apps()
	if err != nil {
		return nil, err
	}
	change, err := javaChangeFromFlags(cmd, args)
	if err != nil {
		return nil, err
	}
	if change == nil {
		gate := NewPromptGate(cmd, inv)
		if !gate.Available() {
			return nil, fmt.Errorf(
				"specify a Java version, auto, or --%s; interactive selection is unavailable "+
					"with --no-interactive or without a terminal", flagJavaDistributionName)
		}
		policy, err := promptJavaChange(cmd.Context(), root, gate, inv.Logger)
		if err != nil {
			return nil, err
		}
		change = func(document.JavaSelection) document.JavaSelection { return policy }
	}
	return machine.Operations.SetJava(root, change)
}

func renderJavaUse(_ *cobra.Command, out *Output, _ []string, result *operation.JavaChangeResult) error {
	writer := out.Human()
	if _, err := fmt.Fprintf(writer, "%s: %s\n", document.ManifestFilename, javaOverrideLabel(result.Java)); err != nil {
		return err
	}
	if result.PublishedManifest {
		_, err := fmt.Fprintf(writer, "Run lucy install to update %s.\n", document.LockFilename)
		return err
	}
	return nil
}

func javaChangeFromFlags(cmd *cobra.Command, args []string) (func(document.JavaSelection) document.JavaSelection, error) {
	versionSet := len(args) == 1
	distributionSet := cmd.Flags().Changed(flagJavaDistributionName)
	if !versionSet && !distributionSet {
		return nil, nil
	}
	var (
		version      int
		err          error
		distribution java.Distribution
	)
	if versionSet {
		if version, err = document.ParseJavaMajor(args[0]); err != nil {
			return nil, err
		}
	}
	if distributionSet {
		raw, _ := cmd.Flags().GetString(flagJavaDistributionName)
		if distribution, err = document.ParseJavaDistribution(raw); err != nil {
			return nil, err
		}
	}
	return func(current document.JavaSelection) document.JavaSelection {
		major, brand := current.Major(), current.Distribution()
		if versionSet {
			major = version
		}
		if distributionSet {
			brand = distribution
		}
		return document.SelectJava(major, brand)
	}, nil
}

// promptJavaChange asks for the Java version and distribution that lucy.yaml
// pins. Each answer starts at the current value.
func promptJavaChange(ctx context.Context, root string, gate PromptGate, logger *log.Logger) (document.JavaSelection, error) {
	d, err := document.ManifestFile(root).Read()
	if err != nil {
		return document.JavaSelection{}, err
	}
	runtimes, err := javaruntime.Discover(ctx, logger)
	if err != nil {
		return document.JavaSelection{}, err
	}
	version, distribution := d.Server.Java.Major(), d.Server.Java.Distribution()
	majors := slices.Clone(javaChoices)
	for _, runtime := range runtimes {
		majors = append(majors, runtime.Major)
	}
	if version != 0 {
		majors = append(majors, version)
	}
	slices.Sort(majors)
	majors = slices.Compact(majors)
	slices.Reverse(majors)
	versionOptions := []huh.Option[int]{huh.NewOption("auto (the version Mojang recommends)", 0)}
	for _, major := range majors {
		versionOptions = append(versionOptions, huh.NewOption("Java "+strconv.Itoa(major), major))
	}
	distributionOptions := []huh.Option[java.Distribution]{
		huh.NewOption("auto (any distribution)", java.DistributionAny),
	}
	for _, known := range java.Distributions {
		distributionOptions = append(distributionOptions,
			huh.NewOption(known.Title()+" ("+string(known)+")", known))
	}
	form := huh.NewForm(huh.NewGroup(
		huh.NewSelect[int]().
			Title("Java version in "+document.ManifestFilename).
			Options(versionOptions...).
			Value(&version),
		huh.NewSelect[java.Distribution]().
			Title("Java distribution in "+document.ManifestFilename).
			Options(distributionOptions...).
			Value(&distribution),
	)).WithInput(gate.Input()).WithOutput(gate.Output())
	if err := RunPrompt(ctx, form); err != nil {
		return document.JavaSelection{}, err
	}
	return document.SelectJava(version, distribution), nil
}

// lockedJavaRequirement returns the Java requirement of the lock in root, or
// nil when the workspace has no lock.
func lockedJavaRequirement(root string, inv *Invocation) (*javaruntime.Requirement, error) {
	lock, err := document.LockFile(root).Read()
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	requirement := javaruntime.RequirementOf(lock, inv.Logger)
	return &requirement, nil
}

// javaWarnings turns the problems of a Java check into warnings, with a hint
// that names the command that fixes them.
func javaWarnings(check javaruntime.Check) []error {
	if check == nil || check.Satisfied() {
		return nil
	}
	problems := check.Problems()
	warnings := make([]error, 0, len(problems)+1)
	for _, problem := range problems {
		warnings = append(warnings, errors.New(problem))
	}
	if _, ok := check.(javaruntime.Configured); ok {
		return append(warnings, errors.New(
			"run lucy config set java.home <home> to select another Java runtime, "+
				"or lucy config set java.home '' to let Lucy choose"))
	}
	target := check.Target()
	return append(warnings, fmt.Errorf("run lucy install --java to install Java %d (%s)",
		target.Major, javaDistributionLabel(target.Distribution)))
}

func javaDistributionLabel(distribution java.Distribution) string {
	if distribution == java.DistributionAny {
		return "any distribution"
	}
	return distribution.Title()
}

func javaSpecLabel(version string, distribution java.Distribution) string {
	return "Java " + version + " from " + javaDistributionLabel(distribution)
}

func javaOverrideLabel(override document.JavaSelection) string {
	version := "auto"
	if major := override.Major(); major != 0 {
		version = strconv.Itoa(major)
	}
	return javaSpecLabel(version, override.Distribution())
}
