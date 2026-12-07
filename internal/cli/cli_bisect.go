package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/mclucy/lucy/internal/bisect"
	"github.com/mclucy/lucy/internal/cli/help"
	"github.com/mclucy/lucy/log"
	"github.com/mclucy/lucy/operation"
	"github.com/spf13/cobra"
)

// bisectLeaf names one state transition and the message it reports.
type bisectLeaf struct {
	name    string
	short   string
	sink    Sink
	verdict bool
	run     func(context.Context, string, *log.Logger, *operation.Service) (bisect.Outcome, error)
	message func(bisect.Outcome) string
}

var bisectLeaves = []bisectLeaf{
	{
		name: "start", short: help.BisectStartShort, sink: Operation, run: bisect.Start,
		message: func(outcome bisect.Outcome) string {
			if _, none := outcome.(bisect.NoCandidates); none {
				return "no enabled package requirements found in this manifest"
			}
			return "session started"
		},
	},
	{
		name: "good", short: help.BisectGoodShort, sink: Operation, verdict: true, run: bisect.Good,
		message: func(outcome bisect.Outcome) string { return bisectVerdictMessage(outcome, "good") },
	},
	{
		name: "bad", short: help.BisectBadShort, sink: Operation, verdict: true, run: bisect.Bad,
		message: func(outcome bisect.Outcome) string { return bisectVerdictMessage(outcome, "bad") },
	},
	{
		name: "reset", short: help.BisectResetShort, sink: Operation, run: bisect.Reset,
		message: func(bisect.Outcome) string { return "session reset" },
	},
}

func NewBisectCommand(
	contracts *JSONContracts,
	inv *Invocation,
	apps AppProvider,
) *cobra.Command {
	bisectCmd := &cobra.Command{
		Use:   "bisect",
		Short: help.BisectShort,
		Args:  cobra.NoArgs,
		RunE:  func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	MarkHelpOnly(bisectCmd)
	for _, spec := range bisectLeaves {
		cmd := &cobra.Command{Use: spec.name, Short: spec.short, Args: cobra.NoArgs}
		if spec.verdict {
			bisectCmd.AddCommand(leaf(contracts, inv, cmd, spec.sink,
				func(cmd *cobra.Command, _ *Output, _ []string) (bisectVerdict, error) {
					view, err := actionBisectTransition(cmd, inv, apps, spec)
					if err != nil {
						return bisectVerdict{}, err
					}
					return view.verdict(), nil
				}, renderBisectVerdict))
			continue
		}
		bisectCmd.AddCommand(leaf(contracts, inv, cmd, spec.sink,
			func(cmd *cobra.Command, _ *Output, _ []string) (bisectOutput, error) {
				return actionBisectTransition(cmd, inv, apps, spec)
			}, renderBisectOutput))
	}
	bisectCmd.AddCommand(leaf(contracts, inv, &cobra.Command{
		Use:   "status",
		Short: help.BisectStatusShort,
		Args:  cobra.NoArgs,
	}, Query,
		func(cmd *cobra.Command, _ *Output, _ []string) (bisectOutput, error) {
			outcome, err := bisect.Status(cmd.Context(), inv.Directory)
			if err != nil {
				return bisectOutput{}, err
			}
			output := bisectOutputFrom(outcome)
			output.Message = bisectStatusMessage(outcome)
			return output, nil
		}, renderBisectOutput))
	return bisectCmd
}

type bisectOutput struct {
	Message  string       `json:"message"`
	Phase    string       `json:"phase,omitempty"`
	Pending  string       `json:"pending,omitempty"`
	Complete bool         `json:"complete"`
	Found    *bisect.Mod  `json:"found,omitempty"`
	State    *bisect.View `json:"state,omitempty"`
	Enabled  int          `json:"enabled"`
	Disabled int          `json:"disabled"`
	Restored int          `json:"restored"`
	Warnings []string     `json:"warnings,omitempty"`
}

// bisectVerdict is the result of a verdict command. A recorded answer always
// reports the session it observed, so the phase and view are not optional.
type bisectVerdict struct {
	Message  string      `json:"message"`
	Phase    string      `json:"phase"`
	Pending  string      `json:"pending,omitempty"`
	Complete bool        `json:"complete"`
	Found    *bisect.Mod `json:"found,omitempty"`
	State    bisect.View `json:"state"`
	Enabled  int         `json:"enabled"`
	Disabled int         `json:"disabled"`
	Restored int         `json:"restored"`
	Warnings []string    `json:"warnings,omitempty"`
}

func (view bisectOutput) verdict() bisectVerdict {
	state := bisect.View{}
	if view.State != nil {
		state = *view.State
	}
	return bisectVerdict{
		Message:  view.Message,
		Phase:    view.Phase,
		Pending:  view.Pending,
		Complete: view.Complete,
		Found:    view.Found,
		State:    state,
		Enabled:  view.Enabled,
		Disabled: view.Disabled,
		Restored: view.Restored,
		Warnings: view.Warnings,
	}
}

func (view bisectVerdict) output() bisectOutput {
	return bisectOutput{
		Message:  view.Message,
		Phase:    view.Phase,
		Pending:  view.Pending,
		Complete: view.Complete,
		Found:    view.Found,
		State:    &view.State,
		Enabled:  view.Enabled,
		Disabled: view.Disabled,
		Restored: view.Restored,
		Warnings: view.Warnings,
	}
}

func actionBisectTransition(
	cmd *cobra.Command,
	inv *Invocation,
	apps AppProvider,
	spec bisectLeaf,
) (bisectOutput, error) {
	machine, err := apps()
	if err != nil {
		return bisectOutput{}, err
	}
	outcome, err := spec.run(cmd.Context(), inv.Directory, inv.Logger, machine.Operations)
	if err != nil {
		return bisectOutput{}, err
	}
	output := bisectOutputFrom(outcome)
	output.Message = spec.message(outcome)
	return output, nil
}

func bisectOutputFrom(outcome bisect.Outcome) bisectOutput {
	output := bisectOutput{}
	switch outcome := outcome.(type) {
	case bisect.StatusResult:
		applyBisectSession(&output, outcome.Session)
	case bisect.TransitionResult:
		applyBisectSession(&output, outcome.Session)
		output.Enabled = outcome.Enabled
		output.Disabled = outcome.Disabled
		output.Warnings = outcome.Warnings
	case bisect.ResolvedResult:
		applyBisectSession(&output, outcome.Session)
		output.Restored = outcome.Restored
		output.Warnings = outcome.Warnings
	case bisect.ResetResult:
		output.Complete = true
		output.Restored = outcome.Restored
		output.Warnings = outcome.Warnings
	case bisect.NoCandidates:
		output.Complete = true
	}
	return output
}

func applyBisectSession(output *bisectOutput, session bisect.Session) {
	if session == nil {
		return
	}
	view := session.View()
	output.State = &view
	output.Pending = sessionPending(session)
	switch session := session.(type) {
	case *bisect.Active:
		output.Phase = "active"
	case *bisect.Found:
		output.Phase = "found"
		output.Complete = true
		output.Found = &session.Mod
	case *bisect.Exhausted:
		output.Phase = "exhausted"
		output.Complete = true
	}
}

func sessionPending(session bisect.Session) string {
	var pending bisect.Pending
	switch session := session.(type) {
	case *bisect.Active:
		pending = session.Pending
	case *bisect.Found:
		pending = session.Pending
	case *bisect.Exhausted:
		pending = session.Pending
	}
	if pending == nil {
		return ""
	}
	return pending.Command()
}

func renderBisectVerdict(
	cmd *cobra.Command,
	output *Output,
	warnings []string,
	verdict bisectVerdict,
) error {
	return renderBisectOutput(cmd, output, warnings, verdict.output())
}

func renderBisectOutput(_ *cobra.Command, output *Output, _ []string, view bisectOutput) error {
	if _, err := fmt.Fprintln(output.Human(), formatBisectOutput(view)); err != nil {
		return err
	}
	for _, warning := range view.Warnings {
		output.Warn(errors.New(warning))
	}
	return nil
}

func formatBisectOutput(output bisectOutput) string {
	var builder strings.Builder
	builder.WriteString("Bisect: ")
	builder.WriteString(output.Message)
	builder.WriteByte('\n')
	if state := output.State; state != nil {
		if output.Phase == "active" {
			fmt.Fprintf(&builder, "Range: [%d, %d]\n", state.Left, state.Right)
		}
		fmt.Fprintf(&builder, "Remaining: %d of %d\n", state.Remaining, state.Total)
		if state.Candidate != nil {
			fmt.Fprintf(&builder, "Candidate: %s (midpoint %d)\n", state.Candidate.Label(), state.Midpoint)
		}
	}
	if output.Found != nil {
		builder.WriteString("Bad package: ")
		builder.WriteString(output.Found.Label())
		builder.WriteByte('\n')
	}
	if output.Enabled > 0 || output.Disabled > 0 || output.Restored > 0 {
		fmt.Fprintf(&builder, "Changed: enabled %d, disabled %d, restored %d\n",
			output.Enabled, output.Disabled, output.Restored)
	}
	switch {
	case output.Pending == "reset":
		builder.WriteString("Pending: rerun `lucy bisect reset` to complete the interrupted reset.\n")
	case output.Pending != "":
		fmt.Fprintf(&builder,
			"Pending: rerun `lucy bisect %s` to complete the interrupted transition or `lucy bisect reset` to abandon the session.\n",
			output.Pending)
	default:
		if !output.Complete && output.State != nil && output.State.Candidate != nil {
			builder.WriteString("Start the server, test it, then run `lucy bisect good` or `lucy bisect bad`.")
		}
	}
	return strings.TrimRight(builder.String(), "\n")
}

// bisectStatusMessage names the observed session state.
func bisectStatusMessage(outcome bisect.Outcome) string {
	status, ok := outcome.(bisect.StatusResult)
	if !ok {
		return "session active"
	}
	if pending := sessionPending(status.Session); pending != "" {
		return fmt.Sprintf("session interrupted during %s", pending)
	}
	switch status.Session.(type) {
	case *bisect.Active:
		return "session active"
	case *bisect.Found:
		return "session complete: bad package identified"
	case *bisect.Exhausted:
		return "session complete: no bad package found"
	}
	return "session active"
}

// bisectVerdictMessage names the outcome of the verdict a leaf completed.
func bisectVerdictMessage(outcome bisect.Outcome, verdict string) string {
	switch outcome := outcome.(type) {
	case bisect.TransitionResult:
		if outcome.Marked != nil {
			return fmt.Sprintf("marked %s %s", outcome.Marked.Label(), verdict)
		}
	case bisect.ResolvedResult:
		switch outcome.Session.(type) {
		case *bisect.Active:
		case *bisect.Found:
			return "found bad package"
		case *bisect.Exhausted:
			return "all remaining packages are good; no bad package found"
		}
	case bisect.StatusResult, bisect.ResetResult, bisect.NoCandidates:
	}
	return "unknown transition"
}
