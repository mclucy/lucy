package search

import (
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"charm.land/lipgloss/v2/table"
	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/internal/cli"
	"github.com/mclucy/lucy/internal/cli/help"
	"github.com/mclucy/lucy/terminal/style"
	"github.com/mclucy/lucy/upstream"
	"github.com/spf13/cobra"
)

const (
	flagSortName          = "sort"
	flagIncludeClientName = "include-client"
	flagEcosystemName     = cli.FlagEcosystem
	flagRegistryName      = "registry"
)

func NewCommand(
	contracts *cli.JSONContracts,
	inv *cli.Invocation,
	apps cli.AppProvider,
) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "search",
		Short: help.SearchShort,
		Args:  cobra.ExactArgs(1),
		ValidArgsFunction: func(
			cmd *cobra.Command,
			args []string,
			toComplete string,
		) ([]string, cobra.ShellCompDirective) {
			return nil, cobra.ShellCompDirectiveNoFileComp
		},
		PreRunE: func(cmd *cobra.Command, args []string) error {
			sort, _ := cmd.Flags().GetString(flagSortName)
			if !Sort(sort).Valid() {
				return errors.New("--sort must be one of \"relevance\", \"downloads\", \"newest\"")
			}
			ecosystem, _ := cmd.Flags().GetString(flagEcosystemName)
			if _, err := searchEcosystem(ecosystem); err != nil {
				return err
			}
			registry, _ := cmd.Flags().GetString(flagRegistryName)
			_, err := searchRegistry(registry)
			return err
		},
	}
	cmd.Flags().String(
		flagSortName,
		"relevance",
		"Sort results by SORT (relevance, downloads, newest)",
	)
	cmd.Flags().BoolP(
		flagIncludeClientName,
		"c",
		false,
		"Also show client-only mods in results",
	)
	cmd.Flags().String(
		flagEcosystemName,
		"",
		"Filter results by ecosystem (fabric, quilt, forge, neoforge, bukkit, paper)",
	)
	cmd.Flags().StringP(
		flagRegistryName,
		"s",
		"",
		"Restrict results to REGISTRY",
	)
	cli.AddLongFlag(cmd)
	_ = cmd.RegisterFlagCompletionFunc(
		flagRegistryName,
		func(cmd *cobra.Command, args []string, toComplete string) (
			[]string,
			cobra.ShellCompDirective,
		) {
			candidates := cli.FilterByPrefix(
				cli.StaticSearchRegistryCandidates(),
				toComplete,
			)
			return cli.ToCobraCompletions(candidates), cobra.ShellCompDirectiveNoFileComp
		},
	)
	_ = cmd.RegisterFlagCompletionFunc(
		flagSortName,
		func(cmd *cobra.Command, args []string, toComplete string) (
			[]string,
			cobra.ShellCompDirective,
		) {
			candidates := cli.FilterByPrefix(StaticSortCandidates(), toComplete)
			return cli.ToCobraCompletions(candidates), cobra.ShellCompDirectiveNoFileComp
		},
	)
	_ = cmd.RegisterFlagCompletionFunc(
		flagEcosystemName,
		func(cmd *cobra.Command, args []string, toComplete string) (
			[]string,
			cobra.ShellCompDirective,
		) {
			candidates := cli.FilterByPrefix(
				cli.StaticSearchEcosystemCandidates(),
				toComplete,
			)
			return cli.ToCobraCompletions(candidates), cobra.ShellCompDirectiveNoFileComp
		},
	)
	return (cli.Command[[]upstream.SearchResponse]{
		Cobra: cmd,
		Sink:  cli.Query,
		Run: func(cmd *cobra.Command, _ *cli.Output, args []string) (
			[]upstream.SearchResponse,
			error,
		) {
			return actionSearch(cmd, inv, apps, args)
		},
		Text: func(
			cmd *cobra.Command,
			out *cli.Output,
			_ []string,
			results []upstream.SearchResponse,
		) error {
			long, _ := cmd.Flags().GetBool(cli.FlagLong)
			return out.Document(func(
				writer io.Writer,
				screen style.Terminal,
			) error {
				rendered := renderSearchResults(
					results,
					long,
					inv.Theme,
					screen,
				)
				if rendered == "" {
					return nil
				}
				_, err := io.WriteString(writer, rendered)
				return err
			})
		},
	}).Register(contracts, inv)
}

func actionSearch(
	cmd *cobra.Command,
	inv *cli.Invocation,
	apps cli.AppProvider,
	args []string,
) ([]upstream.SearchResponse, error) {
	ctx := cmd.Context()
	machine, err := apps()
	if err != nil {
		return nil, err
	}
	sortOrder, _ := cmd.Flags().GetString(flagSortName)
	client, _ := cmd.Flags().GetBool(flagIncludeClientName)
	ecosystemArg, _ := cmd.Flags().GetString(flagEcosystemName)
	resolvedEcosystem, err := searchEcosystem(ecosystemArg)
	if err != nil {
		return nil, err
	}
	registryArg, _ := cmd.Flags().GetString(flagRegistryName)
	specifiedRegistry, err := searchRegistry(registryArg)
	if err != nil {
		return nil, err
	}

	audience := upstream.AudienceServer
	if client {
		audience = upstream.AudienceAny
	}
	query := upstream.Query{
		Keyword:         args[0],
		Audience:        audience,
		FilterEcosystem: resolvedEcosystem,
	}

	providers, err := machine.Router.ResolveSearchProviders(
		query.FilterEcosystem,
		specifiedRegistry,
	)
	if err != nil {
		errArg := query.FilterEcosystem.String()
		if specifiedRegistry != catalog.ProviderUnspecified {
			errArg = specifiedRegistry.String()
		}
		return nil, fmt.Errorf("%w: %s", err, errArg)
	}

	results, errs := machine.Router.SearchMany(ctx, providers, query)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	applySearchSort(results, Sort(sortOrder))

	if err := searchResultError(results, errs); err != nil {
		return nil, err
	}

	for _, providerErr := range errs {
		if isNoResultsError(providerErr.Err) {
			// Keep the provider in the result so its empty section answers
			// where the missing results came from.
			results = append(results, upstream.SearchResponse{
				Provider: providerErr.Provider,
				Items:    []upstream.SearchResult{},
			})
			continue
		}
		// Another provider can answer, so a failure here is diagnostic. When
		// every provider fails, searchResultError already fails the command.
		inv.Logger.Warn(fmt.Errorf(
			"could not search %s: %w",
			providerErr.Provider.Title(),
			providerErr.Err,
		))
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return results, nil
}

func searchEcosystem(value string) (catalog.Ecosystem, error) {
	if value == "" {
		return catalog.EcosystemUnspecified, nil
	}

	ecosystem := catalog.Ecosystem(strings.ToLower(strings.TrimSpace(value)))
	if !ecosystem.IsSearchable() {
		return catalog.EcosystemUnspecified, fmt.Errorf("invalid --ecosystem %q", value)
	}
	return ecosystem, nil
}

func searchRegistry(value string) (catalog.Provider, error) {
	provider, ok := catalog.ParseProvider(value)
	isExplicitSource := provider != catalog.ProviderUnspecified && provider != catalog.ProviderUnknown
	if !ok || (isExplicitSource && !provider.IsPackageRegistry()) {
		return catalog.ProviderUnknown, fmt.Errorf("invalid --registry %q", value)
	}
	return provider, nil
}

func searchResultError(
	results []upstream.SearchResponse,
	providerErrors []upstream.ProviderError,
) error {
	if len(results) > 0 || len(providerErrors) == 0 {
		return nil
	}
	joined := make([]error, 0, len(providerErrors))
	for _, providerErr := range providerErrors {
		if isNoResultsError(providerErr.Err) {
			continue
		}
		joined = append(joined, providerErr)
	}
	if len(joined) == 0 {
		return nil
	}
	return errors.Join(joined...)
}

func isNoResultsError(err error) bool {
	return err != nil && strings.HasPrefix(err.Error(), "no projects found")
}

// searchResultReference is the source-qualified identity package commands
// accept. Search shows it so a row is installable without another lookup.
func searchResultReference(item upstream.SearchResult) string {
	return catalog.Ref{
		Name:     catalog.Name(item.ProjectName),
		Provider: item.Provider,
	}.String()
}

// renderSearchResults renders every provider section in the selected detail
// level. Section headers and the empty case are shared by both levels.
func renderSearchResults(
	results []upstream.SearchResponse,
	long bool,
	theme style.Theme,
	terminal style.Terminal,
) string {
	var sb strings.Builder
	for index, response := range results {
		if index > 0 {
			sb.WriteString("\n")
		}
		sb.WriteString(searchSectionHeader(response, theme))
		if len(response.Items) == 0 {
			sb.WriteString(theme.Muted("  (no results)") + "\n")
			continue
		}
		if long {
			renderSearchLongItems(&sb, response.Items, theme, terminal)
		} else {
			renderSearchCompactItems(&sb, response.Items, theme, terminal)
		}
	}
	return sb.String()
}

func renderSearchCompactItems(
	sb *strings.Builder,
	items []upstream.SearchResult,
	theme style.Theme,
	screen style.Terminal,
) {
	width := max(20, screen.Width)
	nameWidth := 0
	for _, item := range items {
		nameWidth = max(nameWidth, len("  "+searchResultReference(item)))
	}
	nameWidth = min(nameWidth, max(10, width/2))
	descWidth := max(4, width-nameWidth-1)

	t := table.New().
		Border(lipgloss.HiddenBorder()).
		BorderTop(false).
		BorderBottom(false).
		BorderLeft(false).
		BorderRight(false).
		BorderColumn(false).
		BorderRow(false).
		BorderHeader(false).
		Wrap(false).
		StyleFunc(
			func(row, col int) lipgloss.Style {
				if col == 0 {
					return lipgloss.NewStyle().Bold(true).PaddingRight(1)
				}
				return lipgloss.NewStyle().Faint(true)
			},
		)

	for _, item := range items {
		// The row label is the installable project name. A title only fills an
		// absent description, because search exists to discover that name.
		summary := item.Description
		if summary == "" && item.Title != "" && item.Title != item.ProjectName {
			summary = item.Title
		}
		t.Row(
			truncateText("  "+searchResultReference(item), nameWidth),
			truncateText(summary, descWidth),
		)
	}
	sb.WriteString(t.String())
	sb.WriteString("\n")
}

func renderSearchLongItems(
	sb *strings.Builder,
	items []upstream.SearchResult,
	theme style.Theme,
	terminal style.Terminal,
) {
	for index, item := range items {
		if index > 0 {
			sb.WriteString("\n")
		}
		displayName := item.ProjectName
		if item.Title != "" {
			displayName = item.Title
		}
		sb.WriteString("  " + theme.Accent(displayName) + "\n")

		if item.Description != "" {
			desc := strings.ReplaceAll(item.Description, "\n", " ")
			desc = strings.ReplaceAll(desc, "\r", "")
			wrapWidth := min(80, terminal.Width) - 2
			wrapped := lipgloss.Wrap(desc, wrapWidth, "")
			for line := range strings.SplitSeq(wrapped, "\n") {
				sb.WriteString("  " + line + "\n")
			}
		}

		stats := searchStatsLine(item)
		if stats != "" {
			sb.WriteString("  " + theme.Muted(stats) + "\n")
		}

		installID := searchResultReference(item)
		sb.WriteString("  " + theme.Muted(installID) + "\n")
	}
}

func searchSectionHeader(
	res upstream.SearchResponse,
	theme style.Theme,
) string {
	header := theme.Muted(
		"Results from " + res.Provider.Title() +
			" (" + strconv.Itoa(len(res.Items)) + ")",
	)
	var sb strings.Builder
	sb.WriteString(header + "\n")
	if res.Provider == catalog.ProviderModrinth && len(res.Items) == 100 {
		sb.WriteString(theme.Muted("* only showing the top 100") + "\n")
	}
	return sb.String()
}

func searchStatsLine(item upstream.SearchResult) string {
	var sb strings.Builder
	if item.Downloads > 0 {
		sb.WriteString(formatDownloads(item.Downloads) + " downloads")
	}
	if !item.LastUpdated.IsZero() {
		if sb.Len() > 0 {
			sb.WriteString(", last updated ")
		} else {
			sb.WriteString("Last updated ")
		}
		sb.WriteString(timeAgo(item.LastUpdated))
	}
	return sb.String()
}

func formatDownloads(n int64) string {
	switch {
	case n >= 1_000_000_000:
		return fmt.Sprintf("%.1fB", float64(n)/1e9)
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	case n >= 1_000:
		return fmt.Sprintf("%.1fK", float64(n)/1e3)
	default:
		return strconv.FormatInt(n, 10)
	}
}

func timeAgo(t time.Time) string {
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		m := int(d.Minutes())
		if m == 1 {
			return "1 minute ago"
		}
		return strconv.Itoa(m) + " minutes ago"
	case d < 24*time.Hour:
		h := int(d.Hours())
		if h == 1 {
			return "1 hour ago"
		}
		return strconv.Itoa(h) + " hours ago"
	case d < 30*24*time.Hour:
		days := int(d.Hours() / 24)
		if days == 1 {
			return "1 day ago"
		}
		return strconv.Itoa(days) + " days ago"
	case d < 365*24*time.Hour:
		months := int(d.Hours() / 24 / 30)
		if months <= 1 {
			return "1 month ago"
		}
		return strconv.Itoa(months) + " months ago"
	default:
		years := int(d.Hours() / 24 / 365)
		if years == 1 {
			return "1 year ago"
		}
		return strconv.Itoa(years) + " years ago"
	}
}

func truncateText(s string, maxLen int) string {
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", "")
	if len(s) <= maxLen {
		return s
	}
	if maxLen <= 3 {
		return s[:maxLen]
	}
	return s[:maxLen-3] + "..."
}
