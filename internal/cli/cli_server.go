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
	serverListCmd := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   help.ServerListShort,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return actionServerList(cmd, inv, apps, args)
		},
	}
	serverForgetCmd := &cobra.Command{
		Use:   "forget <path>",
		Short: help.ServerForgetShort,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return actionServerForget(cmd, inv, apps, args)
		},
	}
	serverRenameCmd := &cobra.Command{
		Use:               "rename <server> <name>",
		Short:             help.ServerRenameShort,
		Args:              cobra.ExactArgs(2),
		ValidArgsFunction: completeServerRenameArguments,
		RunE: func(cmd *cobra.Command, args []string) error {
			return actionServerRename(cmd, inv, apps, args)
		},
	}
	serverCmd := &cobra.Command{
		Use:   "server",
		Short: help.ServerShort,
		Args:  cobra.NoArgs,
	}
	RegisterResult[[]serverregistry.Entry](contracts, serverListCmd)
	RegisterResult[serverForgetDocument](contracts, serverForgetCmd)
	RegisterResult[serverRenameDocument](contracts, serverRenameCmd)
	serverCmd.AddCommand(serverListCmd, serverForgetCmd, serverRenameCmd)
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
) error {
	output := NewOutput(cmd, inv, Query)
	machine, err := apps()
	if err != nil {
		return err
	}
	entries, err := machine.Registry.List()
	if err != nil {
		return err
	}
	if output.JSON() {
		if entries == nil {
			entries = []serverregistry.Entry{}
		}
		return output.WriteJSON(entries)
	}
	return output.Document(func(out io.Writer, screen style.Terminal) error {
		return writeServerList(out, entries, inv.Theme, screen.Width)
	})
}

// writeServerList renders one aligned row per entry. A name column that is
// empty in the registry stays visible as "-", and a problem wraps below the
// entry instead of hiding the path.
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
) error {
	output := NewOutput(cmd, inv, Operation)
	machine, err := apps()
	if err != nil {
		return err
	}
	entry, err := machine.Registry.Forget(args[0])
	if err != nil {
		return err
	}
	if output.JSON() {
		return output.WriteJSON(serverForgetDocument{Path: entry.Path})
	}
	_, err = fmt.Fprintf(output.Human(), "forgot server %s\n", entry.Path)
	return err
}

// actionServerRename changes the manifest name of one registered server. The
// new name may already be in use; registration reports that ambiguity as a
// warning instead of rejecting the rename.
func actionServerRename(
	cmd *cobra.Command,
	inv *Invocation,
	apps AppProvider,
	args []string,
) error {
	output := NewOutput(cmd, inv, Operation)
	machine, err := apps()
	if err != nil {
		return err
	}
	entry, err := machine.Registry.Resolve(args[0])
	if err != nil {
		return err
	}
	name, err := document.NormalizeName(args[1])
	if err != nil {
		return err
	}
	previous, err := machine.Operations.RenameServer(entry.Path, name)
	if err != nil {
		return err
	}
	registerWorkspace(entry.Path, output, inv, apps)

	result := serverRenameDocument{
		Previous: previous,
		Name:     name,
		Path:     entry.Path,
		Warnings: output.Warnings(),
	}
	if output.JSON() {
		return output.WriteJSON(result)
	}
	out := output.Human()
	switch {
	case previous == "":
		_, err = fmt.Fprintf(out, "named server %s\n", name)
	case previous == name:
		_, err = fmt.Fprintf(out, "server is already named %s\n", name)
	default:
		_, err = fmt.Fprintf(out, "renamed %s to %s\n", previous, name)
	}
	return err
}
