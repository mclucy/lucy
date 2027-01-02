package cli

import (
	"strconv"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// Output style flag names. The whole family is registered once as root
// persistent flags and applies to every subcommand.
const (
	FlagJSON          = "json"
	FlagJSONCompact   = "json-compact"
	FlagLong          = "long"
	FlagNoColor       = "no-color"
	FlagNoInteractive = "no-interactive"
	FlagNoStyle       = "no-style"
	FlagLogo          = "logo"
	FlagLogFile       = "log-file"
	FlagPrintLogs     = "print-logs"
	FlagLogLevel      = "log-level"
	FlagEcosystem     = "ecosystem"
)

// JSONRendering names the machine-readable rendering of a command result.
type JSONRendering int

const (
	// JSONNone renders the human-facing view.
	JSONNone JSONRendering = iota
	// JSONPretty prints JSON indented with two spaces.
	JSONPretty
	// JSONCompact prints JSON on a single line.
	JSONCompact
)

// JSONMode reports the JSON rendering a command's flags select.
// --json-compact wins over --json when both are set.
func JSONMode(cmd *cobra.Command) JSONRendering {
	if compact, _ := cmd.Flags().GetBool(FlagJSONCompact); compact {
		return JSONCompact
	}
	if pretty, _ := cmd.Flags().GetBool(FlagJSON); pretty {
		return JSONPretty
	}
	return JSONNone
}

// ScanArgs observes raw options without changing Cobra's flag values before
// agent defaults are applied. Only arguments before -- can name a shortcut.
func ScanArgs(cmd *cobra.Command, args []string, visit func(name, value string)) []string {
	flags := pflag.NewFlagSet(cmd.Name(), pflag.ContinueOnError)
	flags.ParseErrorsAllowlist.UnknownFlagsHandling = pflag.IgnoreUnknownFlag
	flags.BoolP("help", "h", false, "")
	flags.AddFlagSet(cmd.Flags())
	flags.AddFlagSet(cmd.InheritedFlags())
	flags.AddFlagSet(cmd.PersistentFlags())
	err := flags.ParseAll(args, func(flag *pflag.Flag, value string) error {
		visit(flag.Name, value)
		return nil
	})
	if err != nil {
		return nil
	}
	if dash := flags.ArgsLenAtDash(); dash >= 0 {
		return flags.Args()[:dash]
	}
	return flags.Args()
}

// JSONRequestFromArgs finds output flags without treating flag values as options.
func JSONRequestFromArgs(cmd *cobra.Command, args []string) (mode JSONRendering, explicit bool) {
	pretty, compact := false, false
	ScanArgs(cmd, args, func(name, value string) {
		switch name {
		case FlagJSON:
			explicit = true
			pretty, _ = strconv.ParseBool(value)
		case FlagJSONCompact:
			explicit = true
			compact, _ = strconv.ParseBool(value)
		}
	})
	switch {
	case compact:
		return JSONCompact, explicit
	case pretty:
		return JSONPretty, explicit
	}
	return JSONNone, explicit
}

func AddLongFlag(cmd *cobra.Command) {
	cmd.Flags().BoolP(FlagLong, "l", false, "Show hidden or collapsed output")
}

func AddLogoFlag(cmd *cobra.Command) {
	cmd.Flags().String(
		FlagLogo,
		"small",
		"Status ASCII logo: none, small, or large (large is opt-in)",
	)
}

// AddEcosystemFlag adds an optional mod or plugin type to a command.
func AddEcosystemFlag(cmd *cobra.Command) {
	cmd.Flags().String(FlagEcosystem, "", "Mod or plugin type (fabric, forge, neoforge, bukkit, paper, mcdr)")
}
