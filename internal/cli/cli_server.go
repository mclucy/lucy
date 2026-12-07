package cli

import (
	"fmt"
	"io"

	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/internal/cli/help"
	"github.com/mclucy/lucy/serverregistry"
	"github.com/mclucy/lucy/terminal/style"
	"github.com/spf13/cobra"
)

type serverForgetDocument struct {
	Path string `json:"path"`
}

type serverRenameDocument struct {
	Previous string   `json:"previous_name"`
	Name     string   `json:"name"`
	Path     string   `json:"path"`
	Warnings []string `json:"warnings,omitempty"`
}

func NewServerCommand(
	contracts *JSONContracts,
	inv *Invocation,
	apps AppProvider,
) *cobra.Command {
	list := Command[[]serverregistry.Entry]{
		Cobra: &cobra.Command{
			Use:     "list",
			Aliases: []string{"ls"},
			Short:   help.ServerListShort,
			Args:    cobra.NoArgs,
		},
		Sink: Query,
		Run: func(cmd *cobra.Command, _ *Output, args []string) ([]serverregistry.Entry, error) {
			return actionServerList(cmd, inv, apps, args)
		},
		Text: renderServerList,
	}
	forget := Command[serverForgetDocument]{
		Cobra: &cobra.Command{
			Use:   "forget <path>",
			Short: help.ServerForgetShort,
			Args:  cobra.ExactArgs(1),
		},
		Sink: Operation,
		Run: func(cmd *cobra.Command, _ *Output, args []string) (serverForgetDocument, error) {
			return actionServerForget(cmd, inv, apps, args)
		},
		Text: renderServerForget,
	}
	rename := Command[serverRenameDocument]{
		Cobra: &cobra.Command{
			Use:               "rename <server> <name>",
			Short:             help.ServerRenameShort,
			Args:              cobra.ExactArgs(2),
			ValidArgsFunction: completeServerRenameArguments,
		},
		Sink: Operation,
		Run: func(cmd *cobra.Command, out *Output, args []string) (serverRenameDocument, error) {
			return actionServerRename(cmd, out, inv, apps, args)
		},
		Text: renderServerRename,
	}
	serverCmd := &cobra.Command{
		Use:   "server",
		Short: help.ServerShort,
		Args:  cobra.NoArgs,
	}
	serverCmd.AddCommand(
		list.Register(contracts, inv),
		forget.Register(contracts, inv),
		rename.Register(contracts, inv),
	)
	return serverCmd
}

func completeServerRenameArguments(
	cmd *cobra.Command,
	args []string,
	toComplete string,
) ([]string, cobra.ShellCompDirective) {
	if len(args) != 0 {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	return completeServerNames(cmd, args, toComplete)
}

// actionServerList reports the registry as it is. Unavailable targets stay in
// the listing with their state and problem instead of being pruned or hidden.
func actionServerList(
	cmd *cobra.Command,
	inv *Invocation,
	apps AppProvider,
	_ []string,
) ([]serverregistry.Entry, error) {
	machine, err := apps()
	if err != nil {
		return nil, err
	}
	entries, err := machine.Registry.List()
	if err != nil {
		return nil, err
	}
	if entries == nil {
		entries = []serverregistry.Entry{}
	}
	return entries, nil
}

// renderServerList renders one aligned row per entry. A name column that is
// empty in the registry stays visible as "-", and a problem wraps below the
// entry instead of hiding the path.
func renderServerList(
	_ *cobra.Command,
	out *Output,
	_ []string,
	entries []serverregistry.Entry,
) error {
	return out.Document(func(writer io.Writer, screen style.Terminal) error {
		return writeServerList(writer, entries, out.inv.Theme, screen.Width)
	})
}

func writeServerList(
	out io.Writer,
	entries []serverregistry.Entry,
	theme style.Theme,
	width int,
) error {
	if len(entries) == 0 {
		_, err := fmt.Fprintln(out, "No servers registered")
		return err
	}
	var facts style.FactTable
	for _, entry := range entries {
		name := entry.Name
		if name == "" {
			name = "-"
		}
		value := string(entry.State) + "  " + entry.Path
		if entry.Problem != "" {
			value += "\n" + theme.Muted(entry.Problem)
		}
		facts.Add(name, value)
	}
	_, err := fmt.Fprintln(out, facts.Render(width, theme))
	return err
}

// actionServerForget removes a registry entry whose recorded server directory
// is gone. The registry decides whether the target is confirmed missing; the
// command reports the forgotten path and never deletes server data.
func actionServerForget(
	cmd *cobra.Command,
	inv *Invocation,
	apps AppProvider,
	args []string,
) (serverForgetDocument, error) {
	machine, err := apps()
	if err != nil {
		return serverForgetDocument{}, err
	}
	entry, err := machine.Registry.Forget(args[0])
	if err != nil {
		return serverForgetDocument{}, err
	}
	return serverForgetDocument{Path: entry.Path}, nil
}

func renderServerForget(
	_ *cobra.Command,
	out *Output,
	_ []string,
	document serverForgetDocument,
) error {
	_, err := fmt.Fprintf(out.Human(), "forgot server %s\n", document.Path)
	return err
}

// actionServerRename changes the manifest name of one registered server. The
// new name may already be in use; registration reports that ambiguity as a
// warning instead of rejecting the rename.
func actionServerRename(
	cmd *cobra.Command,
	out *Output,
	inv *Invocation,
	apps AppProvider,
	args []string,
) (serverRenameDocument, error) {
	machine, err := apps()
	if err != nil {
		return serverRenameDocument{}, err
	}
	entry, err := machine.Registry.Resolve(args[0])
	if err != nil {
		return serverRenameDocument{}, err
	}
	name, err := document.NormalizeName(args[1])
	if err != nil {
		return serverRenameDocument{}, err
	}
	previous, err := machine.Operations.RenameServer(entry.Path, name)
	if err != nil {
		return serverRenameDocument{}, err
	}
	registerWorkspace(entry.Path, out, inv, apps)
	return serverRenameDocument{
		Previous: previous,
		Name:     name,
		Path:     entry.Path,
		Warnings: out.Warnings(),
	}, nil
}

func renderServerRename(
	_ *cobra.Command,
	out *Output,
	_ []string,
	result serverRenameDocument,
) error {
	writer := out.Human()
	switch {
	case result.Previous == "":
		_, err := fmt.Fprintf(writer, "named server %s\n", result.Name)
		return err
	case result.Previous == result.Name:
		_, err := fmt.Fprintf(writer, "server is already named %s\n", result.Name)
		return err
	default:
		_, err := fmt.Fprintf(writer, "renamed %s to %s\n", result.Previous, result.Name)
		return err
	}
}
