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
	"github.com/mclucy/lucy/internal/cli/completion"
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

// searchOptions are the validated flags of one invocation.
type searchOptions struct {
	sort      Sort
	client    bool
	ecosystem catalog.Ecosystem
	registry  catalog.Provider
}

func NewCommand(
	contracts *cli.JSONContracts,
	inv *cli.Invocation,
	apps cli.AppProvider,
) *cobra.Command {
	cmd := &cobra.Command{
		Use:               "search <query>",
		Short:             help.SearchShort,
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: cobra.NoFileCompletions,
		PreRunE: func(cmd *cobra.Command, _ []string) error {
			_, err := searchFlags(cmd)
			return err
		},
	}
	cmd.Flags().String(flagSortName, "relevance",
		"Sort results by SORT (relevance, downloads, newest)")
	cmd.Flags().BoolP(flagIncludeClientName, "c", false,
		"Also show client-only mods in results")
	cmd.Flags().String(
		flagEcosystemName,
		"",
		"Filter results by ecosystem (fabric, quilt, forge, neoforge, bukkit, paper)",
	)
	cmd.Flags().StringP(flagRegistryName, "s", "", "Restrict results to REGISTRY")
	cli.AddLongFlag(cmd)
	searchCompletion(cmd, flagSortName, StaticSortCandidates())
	searchCompletion(cmd, flagEcosystemName,
		completion.StaticSearchEcosystemCandidates())
	searchCompletion(cmd, flagRegistryName,
		completion.StaticSearchRegistryCandidates())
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
				rendered := renderSearchResults(results, long, inv.Theme, screen)
				if rendered == "" {
					return nil
				}
				_, err := io.WriteString(writer, rendered)
				return err
			})
		},
	}).Register(contracts, inv)
}

// searchCompletion registers candidates for one flag. Shell completion never
// offers file names here.
func searchCompletion(
	cmd *cobra.Command,
	flag string,
	candidates []completion.CompletionCandidate,
) {
	_ = cmd.RegisterFlagCompletionFunc(flag, func(
		_ *cobra.Command,
		_ []string,
		toComplete string,
	) ([]string, cobra.ShellCompDirective) {
		filtered := completion.FilterByPrefix(candidates, toComplete)
		return completion.ToCobraCompletions(filtered),
			cobra.ShellCompDirectiveNoFileComp
	})
}

// searchFlags reads and validates the flags. Cobra calls it before the action
// so a bad flag fails before any provider runs.
func searchFlags(cmd *cobra.Command) (searchOptions, error) {
	sortName, _ := cmd.Flags().GetString(flagSortName)
	if !Sort(sortName).Valid() {
		return searchOptions{}, errors.New(
			`--sort must be one of "relevance", "downloads", "newest"`)
	}
	ecosystemArg, _ := cmd.Flags().GetString(flagEcosystemName)
	ecosystem, err := searchEcosystem(ecosystemArg)
	if err != nil {
		return searchOptions{}, err
	}
	registryArg, _ := cmd.Flags().GetString(flagRegistryName)
	registry, err := searchRegistry(registryArg)
	if err != nil {
		return searchOptions{}, err
	}
	client, _ := cmd.Flags().GetBool(flagIncludeClientName)
	return searchOptions{
		sort:      Sort(sortName),
		client:    client,
		ecosystem: ecosystem,
		registry:  registry,
	}, nil
}

func actionSearch(
	cmd *cobra.Command,
	inv *cli.Invocation,
	apps cli.AppProvider,
	args []string,
) ([]upstream.SearchResponse, error) {
	ctx := cmd.Context()
	options, err := searchFlags(cmd)
	if err != nil {
		return nil, err
	}
	machine, err := apps()
	if err != nil {
		return nil, err
	}

	audience := upstream.AudienceServer
	if options.client {
		audience = upstream.AudienceAny
	}
	query := upstream.Query{
		Keyword:         args[0],
		Audience:        audience,
		FilterEcosystem: options.ecosystem,
	}
	providers, err := machine.Router.ResolveSearchProviders(
		query.FilterEcosystem, options.registry)
	if err != nil {
		errArg := query.FilterEcosystem.String()
		if options.registry != catalog.ProviderUnspecified {
			errArg = options.registry.String()
		}
		return nil, fmt.Errorf("%w: %s", err, errArg)
	}

	results, errs := machine.Router.SearchMany(ctx, providers, query)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	applySearchSort(results, options.sort)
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
		return catalog.EcosystemUnspecified,
			fmt.Errorf("invalid --ecosystem %q", value)
	}
	return ecosystem, nil
}

func searchRegistry(value string) (catalog.Provider, error) {
	provider, ok := catalog.ParseProvider(value)
	isExplicit := provider != catalog.ProviderUnspecified &&
		provider != catalog.ProviderUnknown
	if !ok || (isExplicit && !provider.IsPackageRegistry()) {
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
		if !isNoResultsError(providerErr.Err) {
			joined = append(joined, providerErr)
		}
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
		StyleFunc(func(row, col int) lipgloss.Style {
			if col == 0 {
				return lipgloss.NewStyle().Bold(true).PaddingRight(1)
			}
			return lipgloss.NewStyle().Faint(true)
		})

	for _, item := range items {
		// The row label is the installable project name. A title only fills an
		// absent description, because search exists to discover that name.
		summary := item.Description
		if summary == "" && item.Title != "" && item.Title != item.ProjectName {
			summary = item.Title
		}
		t.Row(truncateText("  "+searchResultReference(item), nameWidth),
			truncateText(summary, descWidth))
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
			desc := strings.NewReplacer("\n", " ", "\r", "").
				Replace(item.Description)
			wrapWidth := min(80, terminal.Width) - 2
			for line := range strings.SplitSeq(
				lipgloss.Wrap(desc, wrapWidth, ""),
				"\n",
			) {
				sb.WriteString("  " + line + "\n")
			}
		}
		if stats := searchStatsLine(item); stats != "" {
			sb.WriteString("  " + theme.Muted(stats) + "\n")
		}
		sb.WriteString(
			"  " + theme.Muted(searchResultReference(item)) + "\n",
		)
	}
}

func searchSectionHeader(
	response upstream.SearchResponse,
	theme style.Theme,
) string {
	count := strconv.Itoa(len(response.Items))
	header := theme.Muted(
		"Results from " + response.Provider.Title() + " (" + count + ")",
	)
	if response.Provider == catalog.ProviderModrinth && len(response.Items) == 100 {
		return header + "\n" + theme.Muted("* only showing the top 100") + "\n"
	}
	return header + "\n"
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

// timeAgoUnits maps an age limit to the unit that reports it, in increasing
// order. The first entry handles anything younger than a minute.
var timeAgoUnits = []struct {
	limit time.Duration
	unit  time.Duration
	name  string
}{
	{time.Minute, time.Second, ""},
	{time.Hour, time.Minute, "minute"},
	{24 * time.Hour, time.Hour, "hour"},
	{30 * 24 * time.Hour, 24 * time.Hour, "day"},
	{365 * 24 * time.Hour, 30 * 24 * time.Hour, "month"},
	{1<<63 - 1, 365 * 24 * time.Hour, "year"},
}

func timeAgo(t time.Time) string {
	d := time.Since(t)
	for _, unit := range timeAgoUnits {
		if d < unit.limit {
			if unit.name == "" {
				return "just now"
			}
			return ago(int(d/unit.unit), unit.name)
		}
	}
	return "just now"
}

func ago(count int, unit string) string {
	if count == 1 {
		return "1 " + unit + " ago"
	}
	return strconv.Itoa(count) + " " + unit + "s ago"
}

func truncateText(s string, maxLen int) string {
	s = strings.NewReplacer("\n", " ", "\r", "").Replace(s)
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen-3] + "..."
}
