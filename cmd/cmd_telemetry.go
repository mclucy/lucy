package cmd

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/mclucy/lucy/bootstrap"
	"github.com/mclucy/lucy/internal/cli"
	telemetrycli "github.com/mclucy/lucy/internal/cli/telemetry"
	"github.com/mclucy/lucy/internal/fsutil"
	"github.com/mclucy/lucy/internal/telemetry"
	"github.com/mclucy/lucy/log"
	"github.com/mclucy/lucy/resolve"
	"github.com/mclucy/lucy/terminal/report"
	"github.com/mclucy/lucy/workspace/discovery"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// registerTelemetryCommands attaches the telemetry control and agent report
// commands. Telemetry initialization stays with the runner: the commands read
// the state this method publishes through a live handle.
func (r *Runner) registerTelemetryCommands() {
	status := telemetrycli.NewCommand(r.contracts, r.invocation, &r.telemetryState)
	status.AddCommand(telemetrycli.NewUploadCommand(r.uploadDetachedTelemetry))
	r.root.AddCommand(
		status,
		telemetrycli.NewAgentReportCommand(
			r.contracts,
			r.invocation,
			&r.telemetryState,
			r.spawnTelemetryUpload,
		),
	)
}

func telemetryClientConfig() telemetry.Config {
	version, commit := buildVersion()
	return telemetry.Config{
		Disabled:    !isTelemetryRelease(),
		Endpoint:    os.Getenv("LUCY_TELEMETRY_ENDPOINT"),
		Channel:     telemetryChannel(version),
		LucyVersion: version,
		LucyCommit:  commit,
	}
}

func (r *Runner) startTelemetry() time.Time {
	started := time.Now()
	r.invocation.TelemetryEnabled = false
	local := !isTelemetryRelease()
	config := telemetryClientConfig()
	config.HTTPClient = r.httpClient
	client, err := telemetry.New(config)
	r.telemetryState = telemetrycli.State{Client: client, Err: err, Local: local}
	return started
}

// telemetryChannel derives the release channel from the build version. Only
// alpha and beta channels collect by default, so a stable release must not
// inherit the alpha default.
func telemetryChannel(version string) string {
	lower := strings.ToLower(version)
	switch {
	case strings.Contains(lower, "beta"):
		return "beta"
	case strings.Contains(lower, "alpha"):
		return "alpha"
	default:
		return "stable"
	}
}

func (r *Runner) finishTelemetry(started time.Time, commandErr error) {
	client := r.telemetryState.Client
	if client == nil {
		return
	}
	defer client.Close()
	command := r.invocationCommand()
	policy := invocationTelemetryPolicy(command, commandErr)
	if !policy.collect {
		return
	}
	ended := time.Now()
	if ended.Before(started) {
		ended = started
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	r.recordInvocation(ctx, command, started, ended, commandErr)
	if !policy.flush {
		r.invocation.Logger.Debug("telemetry flush skipped", "reason", "offline")
		return
	}
	if !r.telemetryUploadWanted(client) {
		r.invocation.Logger.Debug("telemetry upload skipped", "reason", "inactive")
		return
	}
	r.spawnTelemetryUpload()
}

// telemetryUploadWanted reports whether a detached uploader has any work to
// consider. The startup projection answers this for ordinary commands;
// commands that fail before or outside it consult the persisted policy.
func (r *Runner) telemetryUploadWanted(client *telemetry.Client) bool {
	if r.invocation.TelemetryEnabled {
		return true
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	enabled, err := client.Enabled(ctx)
	return err == nil && enabled
}

// uploadDetachedTelemetry drains the outbox in the detached child. Failures
// stay silent: they cannot change a command result, and the parent has exited.
func (r *Runner) uploadDetachedTelemetry(ctx context.Context) error {
	logger, _ := log.New(os.Getenv(telemetryLogFileEnv), "debug", nil)
	if logger != nil {
		defer logger.Close()
		logger.Debug("telemetry upload child started")
	}
	config := telemetryClientConfig()
	if logger != nil {
		config.Logger = logger
	}
	client, err := telemetry.New(config)
	if err != nil {
		if logger != nil {
			logger.Warn(err)
		}
		return nil
	}
	defer client.Close()
	ctx, cancel := context.WithTimeout(ctx, telemetryUploadTimeout)
	defer cancel()
	result, flushErr := client.Flush(ctx)
	logTelemetryFlush(logger, result, flushErr)
	return nil
}

type telemetryInvocationPolicy struct {
	collect bool
	flush   bool
}

// invocationTelemetryPolicy governs automatic telemetry, not explicit
// telemetry commands. Failed guidance invocations remain observable, but a
// successful schema inspection is guidance and does not queue or flush.
func invocationTelemetryPolicy(command *cobra.Command, commandErr error) telemetryInvocationPolicy {
	if cli.TelemetryExempt(command) {
		return telemetryInvocationPolicy{}
	}
	for current := command; current.Parent() != nil; current = current.Parent() {
		if current.Parent() == current.Root() {
			switch current.Name() {
			case "completion", "__complete", "__completeNoDesc", "help", "man":
				return telemetryInvocationPolicy{}
			case "schema":
				if commandErr == nil {
					return telemetryInvocationPolicy{}
				}
			}
		}
	}
	if commandErr == nil {
		if cli.IsHelpOnly(command) || !command.Runnable() {
			return telemetryInvocationPolicy{}
		}
		for current := command; current != nil; current = current.Parent() {
			for _, name := range []string{"help", "version"} {
				if flag := current.Flags().Lookup(name); flag != nil && flag.Value.String() == "true" {
					return telemetryInvocationPolicy{}
				}
			}
		}
	}
	policy := telemetryInvocationPolicy{collect: true, flush: true}
	if telemetryBoolFlag(command, "offline") {
		policy.flush = false
	}
	return policy
}

// recordInvocation records the terminal event and, for failures, a diagnostic
// report. An unidentified build skips this call so harness traffic cannot pass
// as user activity, but it still flushes records queued by identified builds.
func (r *Runner) recordInvocation(ctx context.Context, command *cobra.Command, started, ended time.Time, commandErr error) {
	client := r.telemetryState.Client
	outcome := r.invocationOutcome(commandErr, ended.Sub(started))

	localLog := r.telemetryLocalLog()
	id := telemetry.NewUUID()
	if localLog {
		r.invocation.Logger.Debug("telemetry invocation", "invocation_id", id)
	}
	event := telemetry.Event{
		InvocationID: id,
		Operation:    strings.TrimPrefix(command.CommandPath(), "lucy "),
		Outcome:      outcome,
		OccurredAt:   started,
	}
	submission, enqueueErr := client.RecordEvent(ctx, event)
	r.logTelemetrySubmission("event", submission, enqueueErr)

	var report telemetry.Report
	switch value := outcome.(type) {
	case telemetry.Success, telemetry.Canceled:
	case telemetry.Failure:
		switch value.Kind {
		case telemetry.FailureReported:
			report = telemetry.FailureReport{
				InvocationID: id,
				Body:         failureReportBody(command, commandErr, value.Code),
			}
		case telemetry.FailurePanic:
			if panicFailure, ok := errors.AsType[*panicError](commandErr); ok {
				report = telemetry.PanicReport{
					InvocationID: id,
					Body:         failureReportBody(command, commandErr, value.Code),
					Stack:        telemetryPanicFunctions(panicFailure.stack),
				}
			}
		case telemetry.FailureUnreported:
		}
	}
	if report == nil {
		return
	}
	reportSubmission, reportErr := client.SubmitReport(ctx, report)
	r.logTelemetrySubmission("report", reportSubmission, reportErr)
}

// invocationOutcome classifies one command result for the event and its report.
func (r *Runner) invocationOutcome(commandErr error, duration time.Duration) telemetry.Outcome {
	if commandErr == nil {
		return telemetry.Success{Duration: duration}
	}
	if errors.Is(commandErr, context.Canceled) || errors.Is(commandErr, context.DeadlineExceeded) {
		return telemetry.Canceled{Reason: r.telemetryCancelReason(commandErr)}
	}
	kind := telemetry.FailureReported
	code := cli.CodeCommandFailed
	_, panicked := errors.AsType[*panicError](commandErr)
	exit, hasExit := errors.AsType[*cli.ExitError](commandErr)
	switch {
	case r.telemetryUsageError(commandErr):
		code, kind = cli.CodeInvalidInvocation, telemetry.FailureUnreported
	case panicked:
		kind = telemetry.FailurePanic
	case hasExit && exit != nil && exit.Silent:
		kind = telemetry.FailureUnreported
	}
	if detail, ok := errors.AsType[*report.Detail](commandErr); ok && detail != nil && detail.Code != "" {
		code = detail.Code
	} else if code == cli.CodeCommandFailed {
		if mapped := telemetryFailureCode(commandErr); mapped != "" {
			code = mapped
		}
	}
	return telemetry.Failure{Code: code, Kind: kind}
}

func (r *Runner) telemetryCancelReason(err error) telemetry.CancelReason {
	switch {
	case errors.Is(err, cli.ErrPromptAborted):
		return telemetry.CancelPromptAborted
	case errors.Is(err, context.DeadlineExceeded),
		r.runContext != nil && errors.Is(r.runContext.Err(), context.DeadlineExceeded):
		return telemetry.CancelDeadline
	default:
		return telemetry.CancelRequested
	}
}

// failureReportBody renders the machine-readable evidence the CLI allows into
// telemetry transport.
func failureReportBody(command *cobra.Command, commandErr error, code string) string {
	failure := cli.NewFailure(command, commandErr, "", code)
	return cli.EncodeFailure(failure, cli.ReportProjection{
		Command: command.CommandPath(),
		Message: commandErr.Error(),
	})
}

func telemetryPanicFunctions(stack []byte) []string {
	var functions []string
	for _, line := range strings.Split(string(stack), "\n") {
		if !strings.HasPrefix(line, "github.com/mclucy/lucy/") {
			continue
		}
		name, _, found := strings.CutLast(line, "(")
		if !found || len(name) > 160 {
			continue
		}
		if strings.Trim(name, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789._/-()*") != "" {
			continue
		}
		functions = append(functions, name)
		if len(functions) == 32 {
			break
		}
	}
	return functions
}

// telemetryUsageError recognizes framework rejections and structured usage
// documents, including schema's invalid command path and unsupported output.
func (r *Runner) telemetryUsageError(err error) bool {
	return r.flagParsingFailed || cli.IsUsageError(err)
}

// telemetryFailureCode maps typed failure causes to the fixed event codes used
// by durable aggregation. An explicit report.Detail code is applied later and
// keeps precedence.
func telemetryFailureCode(err error) string {
	if err == nil {
		return ""
	}
	if selection, ok := errors.AsType[*discovery.SelectionError](err); ok && selection != nil {
		switch selection.Outcome.(type) {
		case discovery.AmbiguousSelection:
			return "workspace.selection_ambiguous"
		case discovery.UnmatchedSelection:
			return "workspace.selection_unmatched"
		case discovery.MissingDeclaredSelection:
			return "workspace.missing_declared"
		case discovery.InvalidSelection, discovery.NoSelection,
			discovery.UnsupportedSelection:
			return "workspace.no_launchable_server"
		case discovery.Selected:
		}
	}
	if errors.Is(err, fsutil.ErrLocked) {
		return "workspace.lock_busy"
	}
	if errors.Is(err, bootstrap.ErrNoJava) {
		return "runtime.no_java"
	}
	if _, ok := errors.AsType[*resolve.SearchLimitError](err); ok {
		return "resolve.search_limit"
	}
	if errors.Is(err, fs.ErrPermission) {
		return "io.permission_denied"
	}
	return ""
}

func telemetryFlagSource(command *cobra.Command, name string) *pflag.Flag {
	if command == nil {
		return nil
	}
	if flag := command.Flags().Lookup(name); flag != nil {
		return flag
	}
	if flag := command.InheritedFlags().Lookup(name); flag != nil {
		return flag
	}
	if root := command.Root(); root != nil {
		return root.PersistentFlags().Lookup(name)
	}
	return nil
}

func telemetryBoolFlag(command *cobra.Command, name string) bool {
	flag := telemetryFlagSource(command, name)
	if flag == nil {
		return false
	}
	value, err := strconv.ParseBool(flag.Value.String())
	return err == nil && value
}

func (r *Runner) telemetryLocalLog() bool {
	return r.invocation.Logger != nil && r.invocation.Logger.FilePath() != ""
}

func (r *Runner) logTelemetrySubmission(kind string, submission telemetry.Submission, err error) {
	logger := r.invocation.Logger
	if logger == nil {
		return
	}
	switch {
	case err != nil:
		logger.Debug("telemetry " + kind + " enqueue failed")
	case submission.Queued:
		logger.Debug("telemetry " + kind + " queued")
	case submission.Reason == telemetry.SkipDisabled,
		submission.Reason == telemetry.SkipEnvironment:
		logger.Debug("telemetry "+kind+" skipped", "reason", string(submission.Reason))
	default:
		logger.Debug("telemetry "+kind+" not queued", "reason", string(submission.Reason))
	}
}

func logTelemetryFlush(logger *log.Logger, result telemetry.FlushResult, err error) {
	if logger == nil {
		return
	}
	if err != nil {
		logger.Debug("telemetry flush failed")
		return
	}
	if result.Skipped {
		logger.Debug("telemetry flush skipped", "reason", string(result.Reason))
		return
	}
	logger.Debug(
		"telemetry flush completed",
		"attempted", result.Attempted,
		"accepted", result.Accepted,
		"rejected", result.Rejected,
		"remaining", result.Remaining,
	)
}
