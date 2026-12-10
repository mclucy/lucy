package cli

import (
	"fmt"
	"path/filepath"

	"github.com/mclucy/lucy/internal/cli/completion"
	"github.com/mclucy/lucy/internal/fsutil"
	"github.com/mclucy/lucy/internal/workspacewrite"
	"github.com/mclucy/lucy/serverregistry"
	"github.com/spf13/cobra"
)

func RegisterServerSelection(root *cobra.Command) {
	root.PersistentFlags().String(completion.FlagServer, "", "Run the command in the registered server's directory")
	_ = root.RegisterFlagCompletionFunc(completion.FlagServer, completeServerNames)
}

// ResolveServer applies the parsed --server selection to inv. It resolves the
// registered name to its absolute directory; the process working directory is
// never changed. Completion commands are not server selections.
func ResolveServer(
	cmd *cobra.Command,
	registry *serverregistry.Registry,
	inv *Invocation,
) error {
	if cmd.Name() == "__complete" || cmd.Name() == "__completeNoDesc" {
		return nil
	}
	flags := cmd.Root().PersistentFlags()
	if !flags.Changed(completion.FlagServer) {
		return nil
	}
	name, err := flags.GetString(completion.FlagServer)
	if err != nil {
		return err
	}
	entry, err := registry.Resolve(name)
	if err != nil {
		return err
	}
	inv.Directory = entry.Path
	inv.Logger.Debug(
		"server selected",
		"name", name,
		"directory", entry.Path,
	)
	return nil
}

func completeServerNames(
	_ *cobra.Command,
	_ []string,
	prefix string,
) ([]string, cobra.ShellCompDirective) {
	return completion.CompleteNoFiles(
		completion.FilterByPrefix(
			completion.RegisteredServerCandidates(),
			prefix,
		),
	)
}

func registerWorkspace(
	root string,
	output *Output,
	inv *Invocation,
	apps AppProvider,
) {
	if err := workspacewrite.SafePath(root, ".lucy/"+workspacewrite.LockFileName); err != nil {
		output.Warn(fmt.Errorf("could not add this server to the server list: %w", err))
		return
	}
	// Do not recreate .lucy if deinit removed it after the operation returned.
	writer, err := fsutil.TryLockFile(filepath.Join(root, ".lucy", workspacewrite.LockFileName))
	if err != nil {
		output.Warn(fmt.Errorf("could not add this server to the server list: %w", err))
		return
	}
	defer func() {
		if err := writer.Close(); err != nil {
			inv.Logger.Debug("could not release the server registration lock", "error", err)
		}
	}()
	machine, err := apps()
	if err != nil {
		output.Warn(fmt.Errorf("could not add this server to the server list: %w", err))
		return
	}
	duplicates, err := machine.Registry.Register(root)
	if err != nil {
		output.Warn(fmt.Errorf("could not add this server to the server list: %w", err))
		return
	}
	inv.Logger.Debug("server registration checked", "directory", root)
	for _, duplicate := range duplicates {
		output.Warn(fmt.Errorf(
			"server name %q is already used by %s; --server cannot choose between them",
			duplicate.Name,
			duplicate.Path,
		))
	}
}
