package file

import (
	"fmt"
	"io"

	"github.com/mclucy/lucy/filetrack"
	"github.com/mclucy/lucy/internal/cli"
	"github.com/mclucy/lucy/terminal/style"

	"github.com/spf13/cobra"
)

func newListCmd(
	contracts *cli.JSONContracts,
	inv *cli.Invocation,
) *cobra.Command {
	return (cli.Command[fileListDocument]{
		Cobra: &cobra.Command{
			Use:     "list",
			Aliases: []string{"ls"},
			Short:   ListShort,
			Long:    ListLong,
			Args:    cobra.NoArgs,
		},
		Sink: cli.Query,
		Run: func(_ *cobra.Command, out *cli.Output, _ []string) (
			fileListDocument,
			error,
		) {
			return actionFileList(out, inv)
		},
		Text: renderFileList,
	}).Register(contracts, inv)
}

type fileListDocument struct {
	Statuses []filetrack.Status `json:"statuses"`
	Warnings []string           `json:"warnings"`
}

func actionFileList(
	out *cli.Output,
	inv *cli.Invocation,
) (fileListDocument, error) {
	files, err := filetrack.DeclaredFiles(inv.Directory)
	if err != nil {
		return fileListDocument{}, err
	}

	statuses, err := filetrack.Inspect(inv.Directory, files)
	if err != nil {
		return fileListDocument{}, err
	}
	if statuses == nil {
		statuses = []filetrack.Status{}
	}

	for _, status := range statuses {
		if status.Immutable && status.State == "modified" {
			out.Warn(fmt.Errorf("%s: immutable contents differ; use lucy file update to accept them or lucy file recover to restore the accepted revision", status.Path))
		}
	}
	return fileListDocument{
		Statuses: statuses,
		Warnings: out.Warnings(),
	}, nil
}

func renderFileList(
	_ *cobra.Command,
	out *cli.Output,
	_ []string,
	document fileListDocument,
) error {
	return out.Document(func(writer io.Writer, _ style.Terminal) error {
		if len(document.Statuses) == 0 {
			fmt.Fprintln(writer, "No tracked files.")
			return nil
		}

		pathWidth, stateWidth := 0, 0
		for _, status := range document.Statuses {
			pathWidth = max(pathWidth, len(status.Path))
			stateWidth = max(stateWidth, len(status.State))
		}
		for _, status := range document.Statuses {
			fmt.Fprintf(
				writer,
				"%-*s  %-9s  %-*s  %s\n",
				pathWidth,
				status.Path,
				statusPolicy(status.Immutable),
				stateWidth,
				status.State,
				statusDetail(status),
			)
		}
		return nil
	})
}

func statusPolicy(immutable bool) string {
	if immutable {
		return "immutable"
	}
	return "mutable"
}

// statusDetail reports the accepted hash behind a state, plus the observed
// hash when it differs and the reason when the state could not be observed.
func statusDetail(status filetrack.Status) string {
	if status.Error != "" {
		return status.Error
	}
	if status.Hash == "" {
		return "no accepted hash"
	}
	if status.ActualHash == "" || status.ActualHash == status.Hash {
		return status.Hash
	}
	return status.Hash + " (actual " + status.ActualHash + ")"
}
