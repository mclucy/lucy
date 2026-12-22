package cmd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"

	"charm.land/fang/v2"
	"github.com/mclucy/lucy/app"
	"github.com/mclucy/lucy/cache"
	"github.com/mclucy/lucy/config"
	"github.com/mclucy/lucy/internal/cipher"
	"github.com/mclucy/lucy/internal/cli"
	"github.com/mclucy/lucy/internal/cli/compile"
	"github.com/mclucy/lucy/internal/cli/completion"
	docscli "github.com/mclucy/lucy/internal/cli/docs"
	"github.com/mclucy/lucy/internal/cli/file"
	"github.com/mclucy/lucy/internal/cli/info"
	"github.com/mclucy/lucy/internal/cli/search"
	telemetrycli "github.com/mclucy/lucy/internal/cli/telemetry"
	"github.com/mclucy/lucy/linkmode"
	"github.com/mclucy/lucy/log"
	"github.com/mclucy/lucy/serverregistry"
	"github.com/mclucy/lucy/terminal/report"
	"github.com/mclucy/lucy/terminal/style"
	"github.com/spf13/cobra"
)

var (
	version          string
	commit           string
	official         string
	telemetryRelease string
)

const agentInstructions = "Instructions for agents:\n" +
	"The --help flag is human-oriented. Use `lucy docs list` to view all available documentation,\n" +
	"`lucy docs grep` to search, and `lucy docs read` to read one or more articles. `--json-compact` and\n" +
	"`--no-interactive` will be on by default for you. You can use tools like `jq` to process\n" +
	"command outputs. Use `lucy schema` to list JSON result contracts, `lucy schema COMMAND` to\n" +
	"read a result schema, and `lucy schema --error` to read the shared failure schema.\n" +
	"If telemetry is off, a rejected agent report is not an error to repair. Never turn telemetry on\n" +
	"without an explicit instruction from the user."

const agentReportInstructions = "\nWhen a Lucy command fails, panics, or returns a confusing result, report it once without asking:\n" +
	"`lucy agent-report \"<text>\" --agent <your harness> --model <your model>`. Write one to three\n" +
	"sentences: the command, the error code or observed behavior, and what you expected. Leave out\n" +
	"secrets, absolute paths, logs, transcripts, and user data. Skip failures caused by your own wrong\n" +
	"directory, wrong flag, or missing prerequisite; report unexpected behavior even when a workaround\n" +
	"works. A rejected report needs no retry."

// RunnerOptions supplies the invocation directory, streams, and network transport.
// Directory must be absolute. A nil HTTPClient creates a client owned by the run.
type RunnerOptions struct {
	Directory  string
	Stdin      io.Reader
	Stdout     io.Writer
	Stderr     io.Writer
	HTTPClient *http.Client
}

// Runner owns one invocation: its command tree, JSON contracts, streams, and
// output state. Construct a runner per run; nothing is shared between runs.
type Runner struct {
	root           *cobra.Command
	contracts      *cli.JSONContracts
	args           []string
	stdin          io.Reader
	stdout         io.Writer
	stderr         io.Writer
	executing      *cobra.Command
	loggingReady   bool
	logPath        string
	selectedJSON   cli.JSONRendering
	machineResult  bytes.Buffer
	resultWriter   io.Writer
	flagParseError bool
	agentHelpDone  bool
	invocation     *cli.Invocation
	services       func() (*app.App, error)
	app            *app.App
	httpClient     *http.Client
	ownsHTTPClient bool
	directory      string
	telemetryState telemetrycli.State
	runContext     context.Context
}

// unconfiguredServices reports that no command ran the composition step.
func unconfiguredServices() (*app.App, error) {
	return nil, errors.New("services are not configured")
}

// NewRunner prepares an isolated invocation with a fresh command tree, fresh
// JSON contracts, and the given streams.
func NewRunner(args []string, options RunnerOptions) *Runner {
	r := &Runner{
		contracts:  cli.NewJSONContracts(),
		args:       args,
		stdin:      options.Stdin,
		stdout:     options.Stdout,
		stderr:     options.Stderr,
		invocation: cli.NewInvocation(options.Directory, nil),
		services:   unconfiguredServices,
		directory:  options.Directory,
	}
	if r.httpClient = options.HTTPClient; r.httpClient == nil {
		transport, ok := http.DefaultTransport.(*http.Transport)
		if !ok {
			transport = &http.Transport{Proxy: http.ProxyFromEnvironment}
		}
		r.httpClient = &http.Client{Transport: transport.Clone()}
		r.ownsHTTPClient = true
	}
	r.root = NewRootCommand(r.contracts, r.invocation, func() (*app.App, error) { return r.services() })
	r.registerTelemetryCommands()
	r.root.SetArgs(r.args)
	r.root.SetIn(r.stdin)
	r.root.SetOut(r.stdout)
	r.root.SetErr(r.stderr)
	r.root.PersistentPreRunE = r.persistentPreRunE
	return r
}

// NewRootCommand builds a fresh root with its persistent flags and
// subcommands bound to contracts.
func NewRootCommand(contracts *cli.JSONContracts, invocation *cli.Invocation, services func() (*app.App, error)) *cobra.Command {
	root := &cobra.Command{
		Use:   "lucy",
		Short: "The Minecraft server package manager",
	}
	completion.DisableFileCompletionByDefault(root)
	cli.RegisterServerSelection(root)
	flags := root.PersistentFlags()
	flags.String(cli.FlagLogLevel, "info", "Level mirrored by --print-logs; the log file always records debug")
	flags.String(cli.FlagLogFile, log.DefaultFile(), "Write diagnostic logs to this file")
	completion.RegisterFlagCandidates(
		root,
		cli.FlagLogLevel,
		completion.StaticCandidateProvider(completion.StaticLogLevelCandidates()),
	)
	completion.RegisterPathFlag(root, cli.FlagLogFile)
	for _, flag := range []struct{ name, usage string }{
		{cli.FlagPrintLogs, "Mirror diagnostic logs to stderr; machine output keeps stderr clean"},
		{cli.FlagJSON, "Print JSON indented with 2 spaces"},
		{cli.FlagJSONCompact, "Print JSON without indentation; wins over --json"},
		{cli.FlagNoColor, "Disable colored output"},
		{cli.FlagNoInteractive, "Disable prompts and animated output; fail instead of asking"},
		{cli.FlagNoStyle, "Same as --no-color --no-interactive"},
	} {
		flags.Bool(flag.name, false, flag.usage)
	}

	displayVersion, displayCommit := buildVersion()
	docs := docscli.NewCommand(invocation)
	contracts.Ignore(docs)
	root.AddCommand(
		cli.NewAddCommand(contracts, invocation, services),
		cli.NewBisectCommand(contracts, invocation, services),
		cli.NewCacheCommand(contracts, invocation, services),
		cli.NewConfigCommand(contracts, invocation),
		cli.NewCreateCommand(contracts, invocation, services),
		cli.NewDeinitCommand(contracts, invocation, services),
		docs,
		cli.NewExecCommand(contracts, invocation, services),
		file.NewCommand(contracts, invocation, services),
		cli.NewImportCommand(contracts, invocation, services),
		cli.NewInitCommand(contracts, invocation, services),
		cli.NewInstallCommand(contracts, invocation, services),
		cli.NewJavaCommand(contracts, invocation, services),
		cli.NewLeavesCommand(contracts, invocation, services),
		cli.NewRemoveCommand(contracts, invocation, services),
		cli.NewRunCommand(contracts, invocation, services),
		cli.NewServerCommand(contracts, invocation, services),
		cli.NewStoreCommand(contracts, invocation, services),
		cli.NewTreeCommand(contracts, invocation, services),
		cli.NewUpgradeCommand(contracts, invocation, services),
		compile.NewCommand(invocation),
		info.NewCommand(contracts, invocation, services),
		cli.NewStatusCommand(contracts, invocation, services),
		search.NewCommand(contracts, invocation, services),
		cli.NewSchemaCommand(contracts, invocation),
		cli.NewSelfUpdateCommand(contracts, invocation, services, cli.BuildInfo{
			Version:  displayVersion,
			Commit:   displayCommit,
			Official: isOfficialBuild(),
		}),
	)
	return root
}

func (r *Runner) persistentPreRunE(cmd *cobra.Command, _ []string) error {
	r.executing = cmd
	r.selectedJSON = r.effectiveRendering(cmd)
	r.configurePresentation(cmd, r.selectedJSON)
	if !filepath.IsAbs(r.directory) {
		return fmt.Errorf("invocation directory must be absolute")
	}
	if isGuidanceCommand(cmd) {
		return nil
	}
	if telemetrycli.IsCommand(cmd) {
		return nil
	}
	if err := r.configureLogging(cmd); err != nil {
		return err
	}
	r.loggingReady = true
	paths, pathErr := (app.Paths{}).Resolve()
	if pathErr != nil {
		usesServer := cmd.Name() != "__complete" && cmd.Name() != "__completeNoDesc" &&
			cmd.Root().PersistentFlags().Changed(completion.FlagServer)
		if usesServer || !toleratesUnreadableSettings(cmd) {
			return pathErr
		}
		r.invocation.Logger.Warn(pathErr)
	} else if err := cli.ResolveServer(cmd, serverregistry.NewAt(paths.Data), r.invocation); err != nil {
		return err
	}
	r.services = sync.OnceValues(func() (*app.App, error) {
		return r.composeServices(cmd, paths, pathErr)
	})
	if n := cmd.Name(); n != "__complete" && n != "__completeNoDesc" {
		r.invocation.Logger.Info("action invoked", "action", cmd.CommandPath(), "directory", r.invocation.Directory)
	}
	return nil
}

// isGuidanceCommand reports whether cmd or one of its ancestors only renders
// documentation or shell completion. Those surfaces need no workspace, server,
// or services, so the invocation skips logging, path resolution, and
// composition for them.
func isGuidanceCommand(cmd *cobra.Command) bool {
	for current := cmd; current != nil; current = current.Parent() {
		if isGuidanceName(current.Name()) {
			return true
		}
	}
	return false
}

func isGuidanceName(name string) bool {
	switch name {
	case "help", "man", "completion", "__complete", "__completeNoDesc":
		return true
	}
	return false
}

func (r *Runner) configurePresentation(cmd *cobra.Command, mode cli.JSONRendering) {
	noStyle, _ := cmd.Flags().GetBool(cli.FlagNoStyle)
	noColor, _ := cmd.Flags().GetBool(cli.FlagNoColor)
	noInteractive, _ := cmd.Flags().GetBool(cli.FlagNoInteractive)
	r.invocation.Theme = style.New(!noStyle && !noColor)
	r.invocation.ASCII = noStyle
	r.invocation.Interactive = mode == cli.JSONNone && !noStyle && !noInteractive
	if mode == cli.JSONNone {
		var input io.Reader
		if r.invocation.Interactive {
			input = r.stdin
		}
		r.invocation.Stdout, r.invocation.Stderr = style.DetectTerminals(input, r.stdout, r.stderr)
	}
}

// composeServices assembles the machine-scoped application from the paths the
// command already resolved. Commands that never call the provider pay nothing
// beyond that path resolution.
func (r *Runner) composeServices(cmd *cobra.Command, paths app.Paths, pathErr error) (*app.App, error) {
	if pathErr != nil {
		if cmd.Name() != "self-update" {
			return nil, pathErr
		}
		// Binary repair only needs the network cache, not machine data.
		root := cache.DefaultRoot()
		r.app = &app.App{
			Paths:   app.Paths{Cache: root},
			Network: cache.New(root, cache.DefaultCacheConfig(), r.httpClient, r.invocation.Logger),
		}
		return r.app, nil
	}
	settingsPath, settingsErr := paths.GlobalSettingsPath()
	if settingsErr != nil {
		r.invocation.Logger.Debug("global settings unavailable", "error", settingsErr)
	}
	settings, err := config.Open(r.invocation.Directory, settingsPath, r.invocation.Logger)
	if err != nil {
		return nil, err
	}
	proxy, proxyErr := settings.GitHubProxy()
	key, keyErr := settings.CurseForgeAPIKey()
	link, linkErr := configuredLinkMode(settings)
	if err := errors.Join(proxyErr, keyErr, linkErr); err != nil {
		if !toleratesUnreadableSettings(cmd) {
			return nil, fmt.Errorf("%w\nrun `lucy config` to inspect or repair machine settings", err)
		}
		r.invocation.Logger.Warn(err)
	}
	key = strings.TrimSpace(key)
	configuredKey := key != ""
	if key == "" {
		if embedded, decodeErr := cipher.Decode(); decodeErr != nil {
			r.invocation.Logger.Debug("embedded CurseForge key unavailable", "error", decodeErr)
		} else {
			key = strings.TrimSpace(embedded)
		}
	}
	r.invocation.Logger.Debug("machine settings applied",
		"github_proxy_configured", proxy != "",
		"curseforge_key_configured", configuredKey)
	machine, err := app.New(app.Options{
		Paths:         paths,
		Logger:        r.invocation.Logger,
		HTTPClient:    r.httpClient,
		LinkMode:      link,
		GitHubProxy:   proxy,
		CurseForgeKey: key,
	})
	if err != nil {
		return nil, err
	}
	r.app = machine
	return machine, nil
}

// configuredLinkMode reads store.link and names the key in a value the
// installer cannot use, so the command fails before it stages anything.
// Machine settings that cannot be read leave the default in place.
func configuredLinkMode(settings *config.Service) (linkmode.Mode, error) {
	value, err := settings.Setting("store.link")
	if err != nil {
		return linkmode.Clone, err
	}
	link, err := linkmode.Parse(strings.TrimSpace(value))
	if err != nil {
		return linkmode.Clone, fmt.Errorf("config store.link: %w", err)
	}
	return link, nil
}

// toleratesUnreadableSettings reports whether cmd stays runnable while machine
// settings are unreadable. These surfaces either repair the configuration or
// repair the binary.
func toleratesUnreadableSettings(cmd *cobra.Command) bool {
	for current := cmd; current != nil; current = current.Parent() {
		switch current.Name() {
		case "config", "docs", "schema", "self-update", "__complete", "__completeNoDesc":
			return true
		}
	}
	return false
}

func (r *Runner) configureLogging(cmd *cobra.Command) error {
	flags := cmd.Root().PersistentFlags()
	path, _ := flags.GetString(cli.FlagLogFile)
	level, _ := flags.GetString(cli.FlagLogLevel)
	printLogs, _ := flags.GetBool(cli.FlagPrintLogs)
	var mirror io.Writer
	if printLogs && r.effectiveRendering(cmd) == cli.JSONNone {
		mirror = r.stderr
	}
	if path != "" && !filepath.IsAbs(path) {
		path = filepath.Join(r.directory, path)
	}
	r.logPath = path
	if err := r.invocation.Logger.Close(); err != nil {
		return err
	}
	logger, err := log.New(path, level, mirror)
	if err != nil {
		return err
	}
	r.invocation.Logger = logger
	if r.telemetryState.Client != nil && invocationTelemetryPolicy(cmd, nil).collect {
		if enabled, stateErr := r.telemetryState.Client.Enabled(cmd.Context()); stateErr == nil && enabled {
			r.invocation.TelemetryEnabled = true
		}
	}
	return nil
}

// applyAgentDefaults makes the non-interactive and compact-JSON behaviors
// implicit for detected agents. Explicit flags still win because parsing runs
// after these defaults are installed.
func (r *Runner) applyAgentDefaults(cmd *cobra.Command) {
	detected := agentDetected()
	r.setPersistentBoolDefault(cli.FlagNoInteractive, detected)
	r.setPersistentBoolDefault(cli.FlagJSONCompact, false)
	if !detected || !r.contracts.Supports(cmd) {
		return
	}
	// Live scripts own the terminal. Only a dry run returns a JSON result.
	if cmd.Parent() == r.root && (cmd.Name() == "exec" || cmd.Name() == "run") {
		var dryRun bool
		cli.ScanArgs(cmd, r.args, func(name, value string) {
			if name == "dry-run" {
				dryRun, _ = strconv.ParseBool(value)
			}
		})
		if !dryRun {
			return
		}
	}
	if _, explicit := cli.JSONRequestFromArgs(cmd, r.args); !explicit {
		r.setPersistentBoolDefault(cli.FlagJSONCompact, true)
	}
}

func (r *Runner) setPersistentBoolDefault(name string, value bool) {
	flag := r.root.PersistentFlags().Lookup(name)
	if flag == nil {
		return
	}
	text := "false"
	if value {
		text = "true"
	}
	_ = flag.Value.Set(text)
	flag.DefValue = text
}

// injectAgentInstructions adds the agent notice to every help text. Help is
// rendered from Long, so this works for both fang and Cobra help paths.
func (r *Runner) injectAgentInstructions() {
	if r.agentHelpDone || !agentDetected() {
		return
	}
	r.agentHelpDone = true
	block := "\n\n" + agentInstructions
	if r.telemetryState.Client != nil {
		if enabled, err := r.telemetryState.Client.Enabled(context.Background()); err == nil && enabled {
			block += agentReportInstructions
		}
	}
	var walk func(*cobra.Command)
	walk = func(cmd *cobra.Command) {
		switch {
		case cmd.Long != "":
			cmd.Long += block
		case cmd.Short != "":
			cmd.Long = cmd.Short + block
		}
		for _, child := range cmd.Commands() {
			walk(child)
		}
	}
	walk(r.root)
}

// effectiveRendering reports the rendering requested by the actual
// invocation. Parsed flags win; otherwise the raw command line is inspected,
// so a failure that happens before Cobra parses flags still honors --json and
// --json-compact.
func (r *Runner) effectiveRendering(cmd *cobra.Command) cli.JSONRendering {
	if r.contracts.Ignores(cmd) {
		return cli.JSONNone
	}
	mode, explicit := cli.JSONRequestFromArgs(cmd, r.args)
	if cmd.Flags().Parsed() && !r.flagParseError {
		mode = cli.JSONMode(cmd)
	} else if !explicit {
		if compact, _ := cmd.Root().PersistentFlags().GetBool(cli.FlagJSONCompact); compact {
			mode = cli.JSONCompact
		}
	}
	if mode == cli.JSONNone && r.contracts.IsNative(cmd) {
		return cli.JSONPretty
	}
	return mode
}

// invocationCommand finds the command the raw command line addresses, even
// when Cobra stopped before recording the executing command.
func (r *Runner) invocationCommand() *cobra.Command {
	if r.executing != nil {
		return r.executing
	}
	if command, _, _ := r.root.Find(r.args); command != nil {
		return command
	}
	return r.root
}

// renderError renders a failure through the framework's format for usage
// mistakes and the CLI's structured detail otherwise. Machine mode defers
// rendering to the CLI boundary so the log file can close first and a close
// failure joins the same document.
func (r *Runner) renderError(w io.Writer, styles fang.Styles, err error) {
	r.renderExecutionError(w, err, func() {
		fang.DefaultErrorHandler(w, styles, err)
	})
}

func (r *Runner) renderExecutionError(w io.Writer, err error, framework func()) {
	if err == nil {
		return
	}
	var exitErr *cli.ExitError
	if errors.As(err, &exitErr) && exitErr.Silent {
		return
	}
	command := r.invocationCommand()
	if mode := r.effectiveRendering(command); mode != cli.JSONNone {
		r.selectedJSON = mode
		return
	}
	cli.NewOutput(command, r.invocation, cli.Operation).
		WriteHumanError(w, err, r.failureLogPath(err), framework)
}

func (r *Runner) failureLogPath(err error) string {
	if cli.IsUsageError(err) {
		return ""
	}
	return r.invocation.Logger.FilePath()
}

// Close releases the invocation's diagnostics and owned HTTP connections.
func (r *Runner) Close() error {
	var serviceErr error
	if r.app != nil {
		serviceErr = r.app.Close()
	}
	if r.ownsHTTPClient {
		r.httpClient.CloseIdleConnections()
	}
	return errors.Join(serviceErr, r.invocation.Logger.Close())
}

// WriteError renders a failure through the same mode-aware funnel outside
// command execution. main uses it for a log file that fails to close.
func (r *Runner) WriteError(err error) {
	if err == nil {
		return
	}
	command := r.invocationCommand()
	if mode := r.effectiveRendering(command); mode != cli.JSONNone {
		r.selectedJSON = mode
	}
	output := cli.NewOutput(command, r.invocation, cli.Operation)
	output.SetJSONRendering(r.selectedJSON)
	output.WriteError(err, r.failureLogPath(err))
}

// JSONSelected reports whether the actual invocation selected machine output.
func (r *Runner) JSONSelected() bool { return r.selectedJSON != cli.JSONNone }

// FlushOutput publishes a machine result only after command cleanup succeeds.
func (r *Runner) FlushOutput() error {
	if !r.JSONSelected() || r.resultWriter == nil {
		return nil
	}
	if _, err := r.machineResult.WriteTo(r.resultWriter); err != nil {
		return fmt.Errorf("write output: %w", err)
	}
	return nil
}

// panicError reports an unexpected panic through the ordinary failure
// funnel. The message stays stable for machine output; the stack goes to the
// diagnostic log.
type panicError struct {
	value any
	stack []byte
}

func (e *panicError) Error() string { return fmt.Sprintf("internal error: %v", e.value) }

func (*panicError) CommandPanicked() {}

// Execute runs the invocation. Per-run state is reset first, so a runner
// always starts from a clean parse result and output buffer.
func (r *Runner) Execute(ctx context.Context) (err error) {
	r.invocation.ScriptPlan = nil
	r.runContext = ctx
	started := r.startTelemetry()
	defer func() { r.finishTelemetry(started, err) }()
	defer func() {
		recovered := recover()
		if recovered == nil {
			return
		}
		stack := debug.Stack()
		err = &panicError{value: recovered, stack: stack}
		path := r.root.CommandPath()
		if r.executing != nil {
			path = r.executing.CommandPath()
		}
		r.invocation.Logger.Error(fmt.Errorf("%s panicked: %v\n%s", path, recovered, stack))
		// A panic unwinds past Fang's error handler.
		r.renderExecutionError(r.stderr, err, nil)
	}()
	displayVersion, displayCommit := buildVersion()
	r.executing = nil
	r.loggingReady = false
	r.flagParseError = false
	if r.app != nil {
		_ = r.app.Close()
		r.app = nil
	}
	r.services = unconfiguredServices
	command := r.resolveScriptShortcut()
	r.applyAgentDefaults(command)
	r.injectAgentInstructions()
	r.selectedJSON = r.effectiveRendering(command)
	r.root.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		r.flagParseError = true
		return err
	})
	r.machineResult.Reset()
	r.resultWriter = nil
	if r.JSONSelected() {
		r.resultWriter = r.root.OutOrStdout()
		r.root.SetOut(&r.machineResult)
		defer r.root.SetOut(r.resultWriter)
		// Fang probes terminal colors before invoking its error handler.
		// Machine mode must not emit those queries on the real stdout.
		r.root.SilenceErrors = true
		r.root.SilenceUsage = true
		r.root.Version = displayVersion
		_, err = r.root.ExecuteContextC(ctx)
	} else {
		err = fang.Execute(ctx, r.root,
			fang.WithVersion(displayVersion),
			fang.WithCommit(displayCommit),
			fang.WithErrorHandler(r.renderError))
	}
	if err != nil {
		command := r.executing
		if command == nil {
			var findErr error
			command, _, findErr = r.root.Find(r.args)
			if command == nil {
				command = r.root
			}
			if findErr != nil {
				// Unknown commands fail before Cobra parses the persistent
				// flags. Keep the flag failure for the log without rendering a
				// second human error.
				if flagErr := r.root.ParseFlags(r.args); flagErr != nil {
					err = errors.Join(err, flagErr)
				}
			}
			if configureErr := r.configureLogging(command); configureErr != nil {
				if !r.JSONSelected() {
					report.New(r.stderr, r.invocation.Theme).Error(configureErr)
				}
				return errors.Join(err, configureErr)
			}
			r.loggingReady = true
		}
		if r.loggingReady {
			var exitErr *cli.ExitError
			if !errors.As(err, &exitErr) || !exitErr.Silent {
				r.invocation.Logger.Error(fmt.Errorf("%s failed: %w", command.CommandPath(), err))
			}
		}
		return err
	}
	if r.loggingReady && r.executing != nil {
		if n := r.executing.Name(); n != "__complete" && n != "__completeNoDesc" {
			r.invocation.Logger.Info("action completed", "action", r.executing.CommandPath())
		}
	}
	return nil
}
