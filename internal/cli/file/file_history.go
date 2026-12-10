package file

import (
	"fmt"
	"io"
	"time"

	"github.com/mclucy/lucy/filetrack"
	"github.com/mclucy/lucy/internal/cli"
	"github.com/mclucy/lucy/terminal/style"

	"github.com/spf13/cobra"
)

func newHistoryCmd(contracts *cli.JSONContracts, inv *cli.Invocation) *cobra.Command {
	return (cli.Command[[]filetrack.Event]{
		Cobra: &cobra.Command{
			Use:               "history [path]",
			Short:             HistoryShort,
			Long:              HistoryLong,
			Args:              cobra.MaximumNArgs(1),
			ValidArgsFunction: historyCompletion(inv),
		},
		Sink: cli.Query,
		Run: func(_ *cobra.Command, _ *cli.Output, args []string) ([]filetrack.Event, error) {
			return actionFileHistory(inv, args)
		},
		Text: renderFileHistory,
	}).Register(contracts, inv)
}

func actionFileHistory(
	inv *cli.Invocation,
	args []string,
) ([]filetrack.Event, error) {
	path := ""
	if len(args) == 1 {
		path = args[0]
	}

	events, err := filetrack.History(inv.Directory, path)
	if err != nil {
		return nil, err
	}
	if events == nil {
		events = []filetrack.Event{}
	}
	return events, nil
}

func renderFileHistory(_ *cobra.Command, out *cli.Output, _ []string, events []filetrack.Event) error {
	return out.Document(func(writer io.Writer, _ style.Terminal) error {
		if len(events) == 0 {
			fmt.Fprintln(writer, "No file tracking history.")
			return nil
		}

		for _, event := range events {
			fmt.Fprintf(writer, "#%d  %s  %s\n", event.Sequence, event.Time.UTC().Format(time.RFC3339), event.Operation)
			for _, change := range event.Changes {
				writeChangeLine(writer, event.Operation, change, "    ")
			}
		}
		return nil
	})
}
