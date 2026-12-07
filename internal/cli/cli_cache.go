package cli

import (
	"fmt"
	"io"
	"slices"

	"github.com/mclucy/lucy/cache"
	"github.com/mclucy/lucy/internal/cli/help"
	"github.com/mclucy/lucy/terminal/style"
	"github.com/spf13/cobra"
)

func NewCacheCommand(
	contracts *JSONContracts,
	inv *Invocation,
	apps AppProvider,
) *cobra.Command {
	cacheLsCmd := &cobra.Command{
		Use:     "ls",
		Aliases: []string{"list"},
		Short:   help.CacheLsShort,
		RunE: func(cmd *cobra.Command, args []string) error {
			return actionCacheLs(cmd, inv, apps, args)
		},
	}
	cacheClearCmd := &cobra.Command{
		Use:     "clear",
		Aliases: []string{"rm"},
		Short:   help.CacheClearShort,
		RunE: func(cmd *cobra.Command, args []string) error {
			return actionCacheClear(cmd, inv, apps, args)
		},
	}
	cacheCmd := &cobra.Command{
		Use:   "cache",
		Short: help.CacheShort,
		RunE: func(cmd *cobra.Command, args []string) error {
			return cmd.Help()
		},
	}
	MarkHelpOnly(cacheCmd)
	RegisterResult[[]*cache.Entry](contracts, cacheLsCmd)
	RegisterResult[cache.ResetReport](contracts, cacheClearCmd)
	cacheCmd.AddCommand(cacheLsCmd, cacheClearCmd)
	return cacheCmd
}

func actionCacheLs(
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
	entries := machine.Network.All()
	if output.JSON() {
		return output.WriteJSON(entries)
	}

	if len(entries) == 0 {
		_, err := fmt.Fprintln(output.Human(), "Cache is empty")
		return err
	}

	slices.SortFunc(entries, func(a, b *cache.Entry) int {
		return b.CreatedAt.Compare(a.CreatedAt)
	})

	var facts style.FactTable
	facts.Add("Cache", fmt.Sprintf("%d entries", len(entries)))
	for _, entry := range entries {
		facts.Add(
			entry.Key,
			fmt.Sprintf(
				"%s  %s  %s",
				entry.Kind,
				style.FormatBytesBinary(entry.Size),
				inv.Theme.Muted(style.FormatTTL(entry.Expiration)),
			),
		)
	}

	return output.Document(func(out io.Writer, screen style.Terminal) error {
		_, err := fmt.Fprintln(
			out,
			facts.Render(screen.Width, inv.Theme),
		)
		return err
	})
}

func actionCacheClear(
	cmd *cobra.Command,
	inv *Invocation,
	apps AppProvider,
	_ []string,
) error {
	output := NewOutput(cmd, inv, Operation)
	machine, err := apps()
	if err != nil {
		return err
	}
	cleared, err := machine.Network.ClearAll()
	if err != nil {
		return fmt.Errorf("failed to clear cache: %w", err)
	}

	if output.JSON() {
		return output.WriteJSON(cleared)
	}

	// The cache backend only collects the successful removals; the command
	// presents them, in the order the reset walked the cache directory.
	out := output.Human()
	for _, removed := range cleared.Removed {
		if _, err := fmt.Fprintf(out, "removed %s\n", removed); err != nil {
			return err
		}
	}
	_, err = fmt.Fprintf(
		out,
		"all cache items cleared\nremoved %d files, freed up %s of space\n",
		cleared.FileCount,
		style.FormatBytesBinary(cleared.TotalFreedSize),
	)
	return err
}
