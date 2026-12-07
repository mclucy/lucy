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
	ls := Command[[]*cache.Entry]{
		Cobra: &cobra.Command{
			Use:     "ls",
			Aliases: []string{"list"},
			Short:   help.CacheLsShort,
		},
		Sink: Query,
		Run: func(cmd *cobra.Command, _ *Output, args []string) ([]*cache.Entry, error) {
			return actionCacheLs(cmd, inv, apps, args)
		},
		Text: renderCacheLs,
	}
	clear := Command[cache.ResetReport]{
		Cobra: &cobra.Command{
			Use:     "clear",
			Aliases: []string{"rm"},
			Short:   help.CacheClearShort,
		},
		Sink: Operation,
		Run: func(cmd *cobra.Command, _ *Output, args []string) (cache.ResetReport, error) {
			return actionCacheClear(cmd, inv, apps, args)
		},
		Text: renderCacheClear,
	}
	cacheCmd := &cobra.Command{
		Use:   "cache",
		Short: help.CacheShort,
		RunE: func(cmd *cobra.Command, args []string) error {
			return cmd.Help()
		},
	}
	MarkHelpOnly(cacheCmd)
	cacheCmd.AddCommand(ls.Register(contracts, inv), clear.Register(contracts, inv))
	return cacheCmd
}

func actionCacheLs(
	cmd *cobra.Command,
	inv *Invocation,
	apps AppProvider,
	_ []string,
) ([]*cache.Entry, error) {
	machine, err := apps()
	if err != nil {
		return nil, err
	}
	return machine.Network.All(), nil
}

func renderCacheLs(
	_ *cobra.Command,
	out *Output,
	_ []string,
	entries []*cache.Entry,
) error {
	if len(entries) == 0 {
		_, err := fmt.Fprintln(out.Human(), "Cache is empty")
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
				out.inv.Theme.Muted(style.FormatTTL(entry.Expiration)),
			),
		)
	}
	return out.Document(func(writer io.Writer, screen style.Terminal) error {
		_, err := fmt.Fprintln(writer, facts.Render(screen.Width, out.inv.Theme))
		return err
	})
}

func actionCacheClear(
	cmd *cobra.Command,
	inv *Invocation,
	apps AppProvider,
	_ []string,
) (cache.ResetReport, error) {
	machine, err := apps()
	if err != nil {
		return cache.ResetReport{}, err
	}
	cleared, err := machine.Network.ClearAll()
	if err != nil {
		return cache.ResetReport{}, fmt.Errorf("failed to clear cache: %w", err)
	}
	return cleared, nil
}

func renderCacheClear(
	_ *cobra.Command,
	out *Output,
	_ []string,
	cleared cache.ResetReport,
) error {
	// The cache backend only collects the successful removals; the command
	// presents them, in the order the reset walked the cache directory.
	writer := out.Human()
	for _, removed := range cleared.Removed {
		if _, err := fmt.Fprintf(writer, "removed %s\n", removed); err != nil {
			return err
		}
	}
	_, err := fmt.Fprintf(
		writer,
		"all cache items cleared\nremoved %d files, freed up %s of space\n",
		cleared.FileCount,
		style.FormatBytesBinary(cleared.TotalFreedSize),
	)
	return err
}
