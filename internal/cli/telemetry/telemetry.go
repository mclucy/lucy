// Package telemetry adapts the local telemetry client to the `lucy telemetry`
// and `lucy agent-report` commands.
package telemetry

import (
	"errors"
	"fmt"

	"github.com/mclucy/lucy/internal/cli"
	telem "github.com/mclucy/lucy/internal/telemetry"
	"github.com/spf13/cobra"
)

// State is the telemetry handle the root wiring publishes to this command
// tree. The wiring fills it before commands execute, so handlers read the
// client at action time rather than at construction.
type State struct {
	// Client is the run's telemetry client. It stays nil until the root
	// wiring initializes telemetry, and when construction failed.
	Client *telem.Client
	// Err reports why Client is unavailable.
	Err error
	// Local reports a local development build, which disables collection even
	// when the saved preference is on.
	Local bool
}

// client returns the run's telemetry client or the reason it is unavailable.
func (s *State) client() (*telem.Client, error) {
	if s.Err != nil {
		return nil, fmt.Errorf("telemetry state: %w", s.Err)
	}
	if s.Client == nil {
		return nil, errors.New("telemetry state is unavailable")
	}
	return s.Client, nil
}

// NewCommand builds the telemetry command that controls collection and shows
// local statistics.
func NewCommand(
	contracts *cli.JSONContracts,
	inv *cli.Invocation,
	state *State,
) *cobra.Command {
	status := (cli.Command[*telem.Stats]{
		Cobra: &cobra.Command{
			Use:   "telemetry",
			Short: "Control telemetry and inspect local statistics",
			Args:  cobra.NoArgs,
		},
		Sink: cli.Query,
		Run: func(cmd *cobra.Command, _ *cli.Output, _ []string) (*telem.Stats, error) {
			return actionStats(cmd, state)
		},
		Text: renderStats,
	}).Register(contracts, inv)
	status.AddCommand((cli.Command[*telem.Stats]{
		Cobra: &cobra.Command{
			Use:   "stats",
			Short: "Show local telemetry upload statistics",
			Args:  cobra.NoArgs,
		},
		Sink: cli.Query,
		Run: func(cmd *cobra.Command, _ *cli.Output, _ []string) (*telem.Stats, error) {
			return actionStats(cmd, state)
		},
		Text: renderStats,
	}).Register(contracts, inv))
	for _, setting := range []toggle{
		{name: "on", action: actionOn, state: stateOn},
		{name: "off", action: actionOff, state: stateOff},
	} {
		status.AddCommand(registerControl(contracts, inv, state, setting))
	}
	status.AddCommand((cli.Command[*result]{
		Cobra: &cobra.Command{
			Use:   "reset-id",
			Short: "Reset the client ID and local statistics",
			Args:  cobra.NoArgs,
		},
		Sink: cli.Query,
		Run: func(cmd *cobra.Command, _ *cli.Output, _ []string) (*result, error) {
			return resetIdentity(cmd, state)
		},
		Text: renderResult,
	}).Register(contracts, inv))
	cli.MarkTelemetryExempt(status)
	return status
}

// IsCommand reports whether command belongs to the telemetry command tree.
func IsCommand(command *cobra.Command) bool {
	for current := command; current != nil; current = current.Parent() {
		if current.Name() == "telemetry" || current.Name() == "agent-report" {
			return true
		}
	}
	return false
}

// action names one telemetry control operation.
type action string

const (
	actionOn          action = "on"
	actionOff         action = "off"
	actionResetID     action = "reset-id"
	actionAgentReport action = "agent-report"
)

// resultState names the state a control operation reached.
type resultState string

const (
	stateOn       resultState = "on"
	stateOff      resultState = "off"
	stateReset    resultState = "reset"
	stateQueued   resultState = "queued"
	stateRejected resultState = "rejected"
)

// result is the JSON document of a telemetry control command.
type result struct {
	Action   action      `json:"action"`
	State    resultState `json:"state"`
	RecordID string      `json:"record_id,omitempty"`
	Message  string      `json:"message,omitempty"`
}

// toggle pairs one on/off leaf with the outcome it records.
type toggle struct {
	name   string
	action action
	state  resultState
}

func registerControl(
	contracts *cli.JSONContracts,
	inv *cli.Invocation,
	state *State,
	setting toggle,
) *cobra.Command {
	return (cli.Command[*result]{
		Cobra: &cobra.Command{
			Use:   setting.name,
			Short: "Turn telemetry " + setting.name,
			Args:  cobra.NoArgs,
		},
		Sink: cli.Query,
		Run: func(cmd *cobra.Command, _ *cli.Output, _ []string) (*result, error) {
			return setEnabled(cmd, state, setting)
		},
		Text: renderResult,
	}).Register(contracts, inv)
}

func setEnabled(cmd *cobra.Command, state *State, setting toggle) (*result, error) {
	client, err := state.client()
	if err != nil {
		return nil, err
	}
	enabled := setting.action == actionOn
	if err := client.SetEnabled(cmd.Context(), enabled); err != nil {
		return nil, err
	}
	message := "Telemetry is enabled."
	actionState := setting.state
	if !enabled {
		message = "Telemetry is off; pending local records were deleted. Existing remote data was not changed."
	} else if effective, err := client.Enabled(cmd.Context()); err != nil {
		return nil, err
	} else if !effective {
		actionState = stateOff
		if state.Local {
			message = "The saved preference is on, but telemetry is disabled in local development builds."
		} else {
			message = "The saved preference is on, but telemetry remains off due to the environment."
		}
	}
	return &result{
		Action:  setting.action,
		State:   actionState,
		Message: message,
	}, nil
}

func resetIdentity(cmd *cobra.Command, state *State) (*result, error) {
	client, err := state.client()
	if err != nil {
		return nil, err
	}
	if _, err := client.ResetIdentity(cmd.Context()); err != nil {
		return nil, err
	}
	return &result{
		Action:  actionResetID,
		State:   stateReset,
		Message: "The client ID and local statistics were reset. Existing remote data was not changed.",
	}, nil
}

func renderResult(
	_ *cobra.Command,
	output *cli.Output,
	_ []string,
	value *result,
) error {
	_, err := fmt.Fprintln(output.Human(), value.Message)
	return err
}
