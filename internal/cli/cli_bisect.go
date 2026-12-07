package cli

import (
	"errors"
	"fmt"
	"strings"

	"github.com/mclucy/lucy/internal/bisect"
	"github.com/mclucy/lucy/internal/cli/help"
	"github.com/spf13/cobra"
)

func NewBisectCommand(
	contracts *JSONContracts,
	inv *Invocation,
	apps AppProvider,
) *cobra.Command {
	bisectCmd := &cobra.Command{
		Use:   "bisect",
		Short: help.BisectShort,
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return cmd.Help()
		},
	}
	MarkHelpOnly(bisectCmd)
	bisectCmd.AddCommand(
		registerBisectLeaf(
			contracts,
			inv,
			&cobra.Command{Use: "start", Short: help.BisectStartShort, Args: cobra.NoArgs},
			Operation,
			func(cmd *cobra.Command) (bisectOutput, error) {
				return actionBisectStart(cmd, inv, apps)
			},
			renderBisectOutput,
		),
		registerBisectLeaf(
			contracts,
			inv,
			&cobra.Command{Use: "good", Short: help.BisectGoodShort, Args: cobra.NoArgs},
			Operation,
			func(cmd *cobra.Command) (bisectVerdict, error) {
				return actionBisectGood(cmd, inv, apps)
			},
			renderBisectVerdict,
		),
		registerBisectLeaf(
			contracts,
			inv,
			&cobra.Command{Use: "bad", Short: help.BisectBadShort, Args: cobra.NoArgs},
			Operation,
			func(cmd *cobra.Command) (bisectVerdict, error) {
				return actionBisectBad(cmd, inv, apps)
			},
			renderBisectVerdict,
		),
		registerBisectLeaf(
			contracts,
			inv,
			&cobra.Command{Use: "status", Short: help.BisectStatusShort, Args: cobra.NoArgs},
			Query,
			func(cmd *cobra.Command) (bisectOutput, error) {
				return actionBisectStatus(cmd, inv)
			},
			renderBisectOutput,
		),
		registerBisectLeaf(
			contracts,
			inv,
			&cobra.Command{Use: "reset", Short: help.BisectResetShort, Args: cobra.NoArgs},
			Operation,
			func(cmd *cobra.Command) (bisectOutput, error) {
				return actionBisectReset(cmd, inv, apps)
			},
			renderBisectOutput,
		),
	)
	return bisectCmd
}

// registerBisectLeaf binds one leaf's outcome to its result document.
func registerBisectLeaf[R any](
	contracts *JSONContracts,
	inv *Invocation,
	cmd *cobra.Command,
	sink Sink,
	run func(*cobra.Command) (R, error),
	text func(*cobra.Command, *Output, []string, R) error,
) *cobra.Command {
	return Command[R]{
		Cobra: cmd,
		Sink:  sink,
		Run: func(cmd *cobra.Command, _ *Output, _ []string) (R, error) {
			return run(cmd)
		},
		Text: text,
	}.Register(contracts, inv)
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

func renderBisectOutput(
	_ *cobra.Command,
	output *Output,
	_ []string,
	view bisectOutput,
) error {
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
	if output.State != nil {
		if output.Phase == "active" {
			builder.WriteString(
				fmt.Sprintf(
					"Range: [%d, %d]\n",
					output.State.Left,
					output.State.Right,
				),
			)
		}
		builder.WriteString(
			fmt.Sprintf(
				"Remaining: %d of %d\n",
				output.State.Remaining,
				output.State.Total,
			),
		)
		if output.State.Candidate != nil {
			builder.WriteString(
				fmt.Sprintf(
					"Candidate: %s (midpoint %d)\n",
					output.State.Candidate.Label(),
					output.State.Midpoint,
				),
			)
		}
	}
	if output.Found != nil {
		builder.WriteString("Bad package: ")
		builder.WriteString(output.Found.Label())
		builder.WriteByte('\n')
	}
	if output.Enabled > 0 || output.Disabled > 0 || output.Restored > 0 {
		builder.WriteString(
			fmt.Sprintf(
				"Changed: enabled %d, disabled %d, restored %d\n",
				output.Enabled,
				output.Disabled,
				output.Restored,
			),
		)
	}
	if output.Pending == "reset" {
		builder.WriteString("Pending: rerun `lucy bisect reset` to complete the interrupted reset.\n")
	} else if output.Pending != "" {
		builder.WriteString(
			fmt.Sprintf(
				"Pending: rerun `lucy bisect %s` to complete the interrupted transition or `lucy bisect reset` to abandon the session.\n",
				output.Pending,
			),
		)
	}
	if !output.Complete && output.Pending == "" && output.State != nil && output.State.Candidate != nil {
		builder.WriteString("Start the server, test it, then run `lucy bisect good` or `lucy bisect bad`.")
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

func actionBisectStart(
	cmd *cobra.Command,
	inv *Invocation,
	apps AppProvider,
) (bisectOutput, error) {
	machine, err := apps()
	if err != nil {
		return bisectOutput{}, err
	}
	outcome, err := bisect.Start(
		cmd.Context(),
		inv.Directory,
		inv.Logger,
		machine.Operations,
	)
	if err != nil {
		return bisectOutput{}, err
	}
	output := bisectOutputFrom(outcome)
	if _, none := outcome.(bisect.NoCandidates); none {
		output.Message = "no enabled package requirements found in this manifest"
	} else {
		output.Message = "session started"
	}
	return output, nil
}

func actionBisectGood(
	cmd *cobra.Command,
	inv *Invocation,
	apps AppProvider,
) (bisectVerdict, error) {
	machine, err := apps()
	if err != nil {
		return bisectVerdict{}, err
	}
	outcome, err := bisect.Good(
		cmd.Context(),
		inv.Directory,
		inv.Logger,
		machine.Operations,
	)
	if err != nil {
		return bisectVerdict{}, err
	}
	output := bisectOutputFrom(outcome)
	output.Message = bisectVerdictMessage(outcome, "good")
	return output.verdict(), nil
}

func actionBisectBad(
	cmd *cobra.Command,
	inv *Invocation,
	apps AppProvider,
) (bisectVerdict, error) {
	machine, err := apps()
	if err != nil {
		return bisectVerdict{}, err
	}
	outcome, err := bisect.Bad(
		cmd.Context(),
		inv.Directory,
		inv.Logger,
		machine.Operations,
	)
	if err != nil {
		return bisectVerdict{}, err
	}
	output := bisectOutputFrom(outcome)
	output.Message = bisectVerdictMessage(outcome, "bad")
	return output.verdict(), nil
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

func actionBisectStatus(cmd *cobra.Command, inv *Invocation) (bisectOutput, error) {
	outcome, err := bisect.Status(cmd.Context(), inv.Directory)
	if err != nil {
		return bisectOutput{}, err
	}
	output := bisectOutputFrom(outcome)
	output.Message = bisectStatusMessage(outcome)
	return output, nil
}

func actionBisectReset(
	cmd *cobra.Command,
	inv *Invocation,
	apps AppProvider,
) (bisectOutput, error) {
	machine, err := apps()
	if err != nil {
		return bisectOutput{}, err
	}
	outcome, err := bisect.Reset(
		cmd.Context(),
		inv.Directory,
		inv.Logger,
		machine.Operations,
	)
	if err != nil {
		return bisectOutput{}, err
	}
	output := bisectOutputFrom(outcome)
	output.Message = "session reset"
	return output, nil
}
