package cli

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/mclucy/lucy/resolve"
	"github.com/mclucy/lucy/terminal/report"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

const (
	// ErrorSchema versions the machine-readable failure document.
	ErrorSchema = 1

	// CodeCommandFailed marks an action that failed for an unclassified
	// reason.
	CodeCommandFailed = "command.failed"
	// CodeInvalidInvocation marks a command line that could not be parsed or
	// validated before the action ran.
	CodeInvalidInvocation = "usage.invalid_invocation"
	// CodeOperationCancelled marks an action interrupted through its context.
	CodeOperationCancelled = "operation.cancelled"
	// CodeResolveNoMatchingBuild marks a version request with no matching
	// builds.
	CodeResolveNoMatchingBuild = "resolve.no_matching_build"
	// CodeResolveNoCompatibleBuild marks a project whose builds do not fit
	// this server.
	CodeResolveNoCompatibleBuild = "resolve.no_compatible_build"
)

// SetJSONRendering overrides the rendering selected when the output was
// created. The command boundary uses it when flags fail before parsing.
func (o *Output) SetJSONRendering(mode JSONRendering) { o.json = mode }

type usageKind uint8

const (
	usageNone usageKind = iota
	usageInvalid
	usageFramework
)

// usageFrameworkPrefixes are the errors Cobra produces before a command runs.
var usageFrameworkPrefixes = []string{
	"flag needs an argument:", "unknown flag:", "unknown shorthand flag:",
	"unknown command", "invalid argument",
}

// usageInvalidPrefixes are the errors a command's own arguments produce.
var usageInvalidPrefixes = []string{
	"accepts ", "requires at least ", "required flag(s)",
}

func classifyUsage(err error) usageKind {
	if err == nil {
		return usageNone
	}
	message := err.Error()
	if slicesHasPrefix(message, usageFrameworkPrefixes) {
		return usageFramework
	}
	if detail, ok := err.(*report.Detail); ok && detail != nil && strings.HasPrefix(detail.Code, "usage.") {
		return usageInvalid
	}
	if slicesHasPrefix(message, usageInvalidPrefixes) {
		return usageInvalid
	}
	switch wrapped := err.(type) {
	case interface{ Unwrap() []error }:
		for _, child := range wrapped.Unwrap() {
			if usage := classifyUsage(child); usage != usageNone {
				return usage
			}
		}
	case interface{ Unwrap() error }:
		return classifyUsage(wrapped.Unwrap())
	}
	return usageNone
}

func slicesHasPrefix(message string, prefixes []string) bool {
	for _, prefix := range prefixes {
		if strings.HasPrefix(message, prefix) {
			return true
		}
	}
	return false
}

func IsUsageError(err error) bool { return classifyUsage(err) != usageNone }

// UsageHint names the flags this command accepts when the framework rejected
// an unknown flag or shorthand before the command ran. Mistaking a sibling
// command's flag for this one is the common failure, and the flag list answers
// it without a second round trip to --help. It returns an empty string for
// every other failure.
func UsageHint(cmd *cobra.Command, err error) string {
	if _, ok := unknownFlagName(err); !ok {
		return ""
	}
	names := localFlagNames(cmd)
	if len(names) == 0 {
		return ""
	}
	return cmd.CommandPath() + " accepts " + strings.Join(names, ", ") + "."
}

// unknownFlagName reports the rejected flag, spelled as the caller wrote it.
func unknownFlagName(err error) (string, bool) {
	if err == nil {
		return "", false
	}
	message := err.Error()
	if name, ok := strings.CutPrefix(message, "unknown flag: "); ok {
		return name, true
	}
	rest, ok := strings.CutPrefix(message, "unknown shorthand flag: ")
	if !ok || len(rest) < 3 || rest[0] != '\'' {
		return "", false
	}
	end := strings.Index(rest[1:], "'")
	if end <= 0 {
		return "", false
	}
	return "-" + rest[1:1+end], true
}

// localFlagNames lists the flags this command answers to, sorted for a stable
// message: everything it declares itself, plus the persistent flags of the
// command groups above it, such as `lucy config --global`. The root's
// persistent set stays out because it is identical for every command and does
// not explain this rejection, and so do the framework's --help and --version.
func localFlagNames(cmd *cobra.Command) []string {
	if cmd == nil {
		return nil
	}
	collected := map[string]bool{}
	collect := func(flags *pflag.FlagSet) {
		flags.VisitAll(func(flag *pflag.Flag) {
			if flag.Name != "help" && flag.Name != "version" && !flag.Hidden {
				collected["--"+flag.Name] = true
			}
		})
	}
	collect(cmd.LocalNonPersistentFlags())
	if root := cmd.Root(); cmd != root {
		collect(cmd.PersistentFlags())
		for parent := cmd.Parent(); parent != nil && parent != root; parent = parent.Parent() {
			collect(parent.PersistentFlags())
		}
	}
	names := make([]string, 0, len(collected))
	for name := range collected {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// WriteError renders one failure. Machine mode writes a single document to
// stderr; human mode keeps the structured detail formatting and names the log
// file. The command boundary calls it exactly once per failure.
func (o *Output) WriteError(err error, logPath string) {
	if err == nil || o == nil || o.cmd == nil {
		return
	}
	if o.JSON() {
		failure := NewFailure(o.cmd, err, logPath, "")
		_ = o.writeJSON(o.cmd.ErrOrStderr(), &failure, failureJSON, jsontext.AllowInvalidUTF8(true))
		return
	}
	o.WriteHumanError(o.cmd.ErrOrStderr(), err, logPath, nil)
}

func (o *Output) WriteHumanError(writer io.Writer, err error, logPath string, framework func()) {
	detail := errorDetail(err)
	if detail == nil && framework != nil && classifyUsage(err) == usageFramework {
		framework()
		if hint := UsageHint(o.cmd, err); hint != "" {
			fmt.Fprintf(writer, "  %s %s\n", o.inv.Theme.Note("hint:"), hint)
		}
	} else {
		document := newFailureFields(o.cmd, err, detail, logPath, "")
		report.RenderDetail(writer, &report.Detail{
			Title: document.Title,
			Lines: document.Details,
			Hint:  document.Hint,
		}, o.inv.Theme)
	}
	if logPath != "" {
		fmt.Fprintf(writer, "  %s %s\n", o.inv.Theme.Muted("log:"), logPath)
	}
}

func newFailureFields(cmd *cobra.Command, err error, detail *report.Detail, logPath, code string) FailureFields {
	document := FailureFields{
		Schema:  ErrorSchema,
		Details: []string{},
		Log:     logPath,
	}
	if detail != nil {
		document.Title = plain(detail.Title)
		for _, line := range detail.Lines {
			document.Details = append(document.Details, plain(line))
		}
		document.Hint = plain(detail.Hint)
		document.Code = detail.Code
		if document.Title == "" && detail.Cause != nil {
			document.Title = plain(detail.Cause.Error())
		}
		document.Details = append(document.Details, joinedDetails(err, detail)...)
	} else if err != nil {
		lines := errorLines(err)
		if len(lines) > 0 {
			document.Title = lines[0]
			document.Details = append(document.Details, lines[1:]...)
		}
	}
	if document.Title == "" {
		document.Title = "command failed"
	}
	if document.Code == "" {
		document.Code = errorCode(err)
	}
	if code != "" {
		document.Code = code
	}
	if document.Hint == "" && document.Code == CodeInvalidInvocation {
		if document.Hint = UsageHint(cmd, err); document.Hint == "" {
			document.Hint = "Run --help for usage."
		}
	}
	return document
}

func NewFailure(cmd *cobra.Command, err error, logPath, code string) Failure {
	document := newFailureFields(cmd, err, errorDetail(err), logPath, code)
	document.Facts = collectFacts(err)
	_, panicked := errors.AsType[interface {
		error
		CommandPanicked()
	}](err)
	switch {
	case strings.HasPrefix(document.Code, "usage."):
		return UsageFailure{FailureFields: document}
	case document.Code == CodeOperationCancelled:
		return CancelledFailure{FailureFields: document}
	case panicked:
		return PanicFailure{FailureFields: document}
	case strings.HasPrefix(document.Code, "resolve."),
		len(document.Facts.Failures) != 0, document.Facts.SearchLimit.Attempts > 0:
		return ResolveFailure{FailureFields: document}
	default:
		return OperationFailure{FailureFields: document}
	}
}

func errorDetail(err error) *report.Detail {
	var detail *report.Detail
	if errors.As(err, &detail) && detail != nil {
		return detail
	}
	var failure *resolve.Failure
	if errors.As(err, &failure) && failure != nil {
		return resolutionDetail(failure)
	}
	return nil
}

// joinedDetails keeps secondary failures, such as a log file that fails to
// close, inside the primary failure's document instead of dropping them or
// writing a second document. It skips the child that supplied the primary
// detail, so a second wrapper of that detail keeps its own text, and children
// that only wrap the primary's cause.
func joinedDetails(err error, primary *report.Detail) []string {
	joined, ok := err.(interface{ Unwrap() []error })
	if !ok {
		return nil
	}
	skipPrimary := true
	var lines []string
	for _, child := range joined.Unwrap() {
		var detail *report.Detail
		wrapsPrimary := errors.As(child, &detail) && detail == primary
		if wrapsPrimary && skipPrimary {
			skipPrimary = false
			continue
		}
		if !wrapsPrimary && primary.Cause != nil && errors.Is(child, primary.Cause) {
			continue
		}
		lines = append(lines, errorLines(child)...)
	}
	return lines
}

func errorLines(err error) []string {
	raw := strings.Split(plain(err.Error()), "\n")
	lines := make([]string, 0, len(raw))
	for _, line := range raw {
		if line = strings.TrimSuffix(line, "\r"); line != "" {
			lines = append(lines, line)
		}
	}
	return lines
}

func errorCode(err error) string {
	switch {
	case IsUsageError(err):
		return CodeInvalidInvocation
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return CodeOperationCancelled
	}
	var failure *resolve.Failure
	if errors.As(err, &failure) && failure != nil {
		if failure.Aborted {
			return CodeCommandFailed
		}
		if len(failure.Groups) == 1 {
			if _, ok := failure.Groups[0].Rejection.(resolve.RejectedVersionMismatch); ok {
				return CodeResolveNoMatchingBuild
			}
		}
		return CodeResolveNoCompatibleBuild
	}
	return CodeCommandFailed
}

func plain(value string) string { return ansi.Strip(value) }
