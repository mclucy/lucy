package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"charm.land/huh/v2"
	"github.com/mclucy/lucy/config"
	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/install"
	"github.com/mclucy/lucy/internal/cli/help"
	"github.com/mclucy/lucy/operation"
	serverpkg "github.com/mclucy/lucy/server"
	"github.com/mclucy/lucy/terminal/report"
	versionpkg "github.com/mclucy/lucy/version"
	"github.com/mclucy/lucy/workspace/discovery"
	"github.com/spf13/cobra"
)

func NewInitCommand(
	contracts *JSONContracts,
	inv *Invocation,
	apps AppProvider,
) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "init",
		Short: help.InitShort,
		Args:  cobra.NoArgs,
	}
	addServerRecordFlags(cmd, initRecordText)
	return (Command[*initResult]{
		Cobra: cmd,
		Sink:  Operation,
		Run: func(cmd *cobra.Command, out *Output, args []string) (*initResult, error) {
			return actionInit(cmd, out, inv, apps, args)
		},
		Text: renderInitResult,
	}).Register(contracts, inv)
}

// initResult adds workspace configuration publication to the install result
// that other operations share.
type initResult struct {
	*install.Result
	PublishedConfig bool `json:"published_config"`
}

func actionInit(
	cmd *cobra.Command,
	out *Output,
	inv *Invocation,
	apps AppProvider,
	_ []string,
) (*initResult, error) {
	ctx := cmd.Context()
	name, _ := cmd.Flags().GetString(flagServerNameName)
	if cmd.Flags().Changed(flagServerNameName) {
		if _, err := document.NormalizeName(name); err != nil {
			return nil, fmt.Errorf("--%s: %w", flagServerNameName, err)
		}
	}
	expectation, err := initExpectation(cmd)
	if err != nil {
		return nil, err
	}
	mcdrVersion, _ := cmd.Flags().GetString(flagServerMCDRVersionName)
	force, _ := cmd.Flags().GetBool(flagServerForceName)
	opts := operation.InitOptions{
		Name:        name,
		MCDRVersion: mcdrVersion,
		Expectation: expectation,
		Force:       force,
	}

	machine, err := apps()
	if err != nil {
		return nil, err
	}
	output := out.installProgress()
	defer output.spool.Discard()
	opts.Trace = output.Trace()
	opts.PromptRuntime = func(observed discovery.Result) (*discovery.Installation, error) {
		output.EndProgress()
		// The prompt owns the terminal while it runs; later phases still need
		// a renderer after it returns.
		defer output.RestartProgress()
		return promptRuntime(ctx, cmd, inv, observed)
	}
	result, err := machine.Operations.Initialize(ctx, inv.Directory, opts)
	if err != nil {
		return nil, output.Failure(initializationFailure(err, result))
	}
	output.EndProgress()
	reportSetupWarnings(out, result.Warnings)
	reportDiscoveryFindings(&result.Discovery, out)
	return &initResult{
		Result: &install.Result{
			Schema:  install.ResultSchema,
			Outcome: install.Adopted{},
			Server: install.ServerChange{
				Change:    install.Unchanged{},
				Product:   result.Lock.Server.Product,
				Minecraft: result.Lock.Server.Minecraft,
				Version:   result.Lock.Server.CoreVersion,
			},
			Packages:          []install.PackageChange{},
			Phases:            []install.Phase{},
			TotalPackages:     len(result.Lock.Packages),
			PublishedManifest: true,
			PublishedLock:     result.PublishedLock,
			Warnings:          out.Warnings(),
		},
		PublishedConfig: result.PublishedConfig,
	}, nil
}

// renderInitResult names the files initialization wrote and the server it
// recorded.
func renderInitResult(
	_ *cobra.Command,
	out *Output,
	_ []string,
	result *initResult,
) error {
	written := []string{document.ManifestFilename}
	if result.PublishedLock {
		written = append(written, document.LockFilename)
	}
	if result.PublishedConfig {
		written = append(written, config.WorkspaceFilename)
	}
	_, err := fmt.Fprintf(
		out.Human(),
		"Wrote %s for Minecraft %s (%s)\n  Recorded %s\n",
		writtenFilesLabel(written),
		result.Server.Minecraft,
		result.Server.Product,
		packageCountLabel(result.TotalPackages),
	)
	return err
}

// writtenFilesLabel names the files a command wrote in running prose.
func writtenFilesLabel(paths []string) string {
	if len(paths) < 2 {
		return strings.Join(paths, "")
	}
	return strings.Join(paths[:len(paths)-1], ", ") + " and " + paths[len(paths)-1]
}

// initializationFailure turns a typed selection failure into an actionable
// report. The commands name observed installations by identity.
func initializationFailure(err error, result *operation.InitResult) error {
	var unreadable []string
	if result != nil {
		unreadable = unreadableFindingLines(&result.Discovery)
	}
	var selectionErr *discovery.SelectionError
	if !errors.As(err, &selectionErr) {
		if len(unreadable) == 0 {
			return err
		}
		return &report.Detail{
			Title: err.Error(),
			Lines: unreadable,
			Cause: err,
		}
	}
	detail := &report.Detail{Cause: err}
	var commands []string
	if selectionErr.Outcome == nil {
		return err
	}
	switch outcome := selectionErr.Outcome.(type) {
	case discovery.AmbiguousSelection:
		detail.Title = "several server runtimes share this directory"
		commands = installationCommands(outcome.Matches)
	case discovery.UnmatchedSelection:
		detail.Title = "no installed server matches the requested filters"
		detail.Lines = observedInstallationLines(outcome.Observed)
	case discovery.MissingDeclaredSelection:
		detail.Title = "the declared server installation is missing"
	case discovery.InvalidSelection:
		detail.Title = "no launchable server installation was found"
	case discovery.UnsupportedSelection:
		detail.Title = "the selection request is not supported"
	case discovery.NoSelection, discovery.Selected:
		return err
	}
	detail.Lines = append(detail.Lines, commands...)
	detail.Lines = append(detail.Lines, unreadable...)
	if len(commands) > 0 {
		detail.Hint = "Run one of these commands to select the server to initialize."
	} else if _, unmatched := selectionErr.Outcome.(discovery.UnmatchedSelection); unmatched {
		detail.Hint = "Omit --core, --core-version, and --minecraft to choose interactively, or pass values that match an installed server."
	}
	return detail
}

func installationCommands(installations []discovery.Installation) []string {
	var commands []string
	seen := map[string]bool{}
	for i := range installations {
		identity := installations[i].Identity
		if !identity.IsValid() {
			continue
		}
		command := identitySelectionCommand(identity)
		if command == "" || seen[command] {
			continue
		}
		seen[command] = true
		commands = append(commands, command)
	}
	return commands
}

func observedInstallationLines(installations []discovery.Installation) []string {
	lines := make([]string, 0, len(installations))
	seen := map[string]bool{}
	for i := range installations {
		identity := installations[i].Identity
		if !identity.IsValid() {
			continue
		}
		label := installationIdentityLabel(identity)
		if seen[label] {
			continue
		}
		seen[label] = true
		lines = append(lines, label)
	}
	return lines
}

// initExpectation builds the invocation filter from the selection flags. It
// never supplies facts; discovery still has to observe a matching runtime.
func initExpectation(cmd *cobra.Command) (*discovery.Expectation, error) {
	core, _ := cmd.Flags().GetString(flagServerCoreName)
	core = strings.TrimSpace(core)
	coreVersion, err := concreteInitVersion(cmd, flagServerCoreVersionName)
	if err != nil {
		return nil, err
	}
	minecraft, err := concreteInitVersion(cmd, flagServerMinecraftName)
	if err != nil {
		return nil, err
	}
	if core == "" && coreVersion == "" && minecraft == "" {
		return nil, nil
	}
	if coreVersion != "" && core == "" {
		return nil, fmt.Errorf("--%s needs --%s", flagServerCoreVersionName, flagServerCoreName)
	}
	product, known := serverpkg.ParseProduct(core)
	if !known {
		product = serverpkg.Product(strings.ToLower(core))
	}
	return &discovery.Expectation{
		Product:     product,
		Minecraft:   minecraft,
		CoreVersion: coreVersion,
	}, nil
}

func concreteInitVersion(
	cmd *cobra.Command,
	name string,
) (versionpkg.Version, error) {
	raw, _ := cmd.Flags().GetString(name)
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	value := versionpkg.Version(raw)
	if value.IsInvalid() || value.CanInfer() {
		return "", fmt.Errorf("--%s expects an exact version, got %q", name, raw)
	}
	return value, nil
}

func promptRuntime(
	ctx context.Context,
	cmd *cobra.Command,
	inv *Invocation,
	observed discovery.Result,
) (*discovery.Installation, error) {
	// A closed gate returns no selection, so Initialize reports the typed
	// ambiguous-selection error whose commands name identities exactly.
	if !NewPromptGate(cmd, inv).Available() {
		return nil, nil
	}
	options := make([]huh.Option[int], 0, len(observed.Installations))
	for i := range observed.Installations {
		installation := &observed.Installations[i]
		if !installation.Identity.IsValid() {
			continue
		}
		options = append(options, huh.NewOption(
			installationIdentityLabel(installation.Identity),
			i,
		))
	}
	if len(options) == 0 {
		return nil, nil
	}
	selected := -1
	form := huh.NewForm(huh.NewGroup(huh.NewSelect[int]().
		Title("Select the server to initialize").
		Description("Use --core, --core-version, and --minecraft to make this selection without a prompt.").
		Options(options...).Value(&selected))).
		WithInput(cmd.InOrStdin()).WithOutput(cmd.ErrOrStderr())
	if err := RunPrompt(ctx, form); err != nil {
		return nil, fmt.Errorf("server selection cancelled: %w", err)
	}
	if selected < 0 || selected >= len(observed.Installations) {
		return nil, nil
	}
	return &observed.Installations[selected], nil
}
