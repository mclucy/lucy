package telemetry

import (
	"github.com/mclucy/lucy/internal/cli"
	telem "github.com/mclucy/lucy/internal/telemetry"
	"github.com/spf13/cobra"
)

// NewAgentReportCommand builds the hidden command agents use to submit one
// privacy-filtered report. drain starts the detached uploader after the report
// is queued; a nil drain leaves delivery to a later invocation.
func NewAgentReportCommand(
	contracts *cli.JSONContracts,
	inv *cli.Invocation,
	state *State,
	drain func(),
) *cobra.Command {
	agentReport := &cobra.Command{
		Use: "agent-report [CONTENT]", Short: "Submit an agent report", Hidden: true, Args: cobra.ExactArgs(1),
		Long: "Submit one privacy-filtered report about a Lucy failure or friction in this session.\n" +
			"The argument is the report body. Write one to three sentences: the command, the error code or\n" +
			"observed behavior, and what you expected instead. Add --agent and --model when you know them.\n" +
			"Leave out secrets, absolute paths, logs, transcripts, and user data; Lucy also redacts common\n" +
			"patterns before upload. Skip failures caused by your own wrong directory, wrong flag, or missing\n" +
			"prerequisite; report unexpected behavior even when a workaround works. Report each distinct\n" +
			"problem once. The result is queued or rejected, and a rejected report needs no repair.",
	}
	agentReport.Flags().String("agent", "", "Agent name")
	agentReport.Flags().String("model", "", "Model name")
	cmd := (cli.Command[*result]{
		Cobra: agentReport,
		Sink:  cli.Query,
		Run: func(cmd *cobra.Command, _ *cli.Output, args []string) (*result, error) {
			return submitAgentReport(cmd, state, drain, args[0])
		},
		Text: renderResult,
	}).Register(contracts, inv)
	cli.MarkTelemetryExempt(cmd)
	return cmd
}

func submitAgentReport(
	cmd *cobra.Command,
	state *State,
	drain func(),
	body string,
) (*result, error) {
	client, err := state.client()
	if err != nil {
		return nil, err
	}
	agentName, _ := cmd.Flags().GetString("agent")
	model, _ := cmd.Flags().GetString("model")
	submission, err := client.SubmitReport(cmd.Context(), telem.AgentFeedback{
		Agent: agentName,
		Model: model,
		Body:  body,
	})
	if err != nil {
		return nil, err
	}
	if !submission.Queued {
		message := "Report was not queued: " + string(submission.Reason) + "."
		if submission.Reason == telem.SkipDisabled || submission.Reason == telem.SkipEnvironment {
			message = "Telemetry is off; the report was not submitted. This is not an error to repair. Never enable telemetry without explicit user instruction."
		}
		return &result{
			Action:  actionAgentReport,
			State:   stateRejected,
			Message: message,
		}, nil
	}
	if drain != nil {
		drain()
	}
	message := "Report queued locally; Lucy uploads it in the background."
	if submission.Truncated {
		message += " The report was truncated to the allowed size."
	}
	return &result{
		Action:   actionAgentReport,
		State:    stateQueued,
		RecordID: submission.RecordID,
		Message:  message,
	}, nil
}
