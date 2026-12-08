package cli

import (
	"strconv"
	"strings"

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

// JSONRequestFromArgs finds output flags without treating flag values as options.
func JSONRequestFromArgs(cmd *cobra.Command, args []string) (mode JSONRendering, explicit bool) {
	pretty, compact := false, false
	flagSets := [3]*pflag.FlagSet{cmd.Flags(), cmd.InheritedFlags(), cmd.PersistentFlags()}
	findFlag := func(name string, shorthand bool) *pflag.Flag {
		for _, flags := range flagSets {
			if shorthand {
				if flag := flags.ShorthandLookup(name); flag != nil {
					return flag
				}
			} else if flag := flags.Lookup(name); flag != nil {
				return flag
			}
		}
		return nil
	}
	for index := 0; index < len(args); index++ {
		arg := args[index]
		if arg == "--" {
			break
		}
		if name, long := strings.CutPrefix(arg, "--"); long {
			name, value, assigned := strings.Cut(name, "=")
			flag := findFlag(name, false)
			if flag != nil && flag.NoOptDefVal == "" && !assigned {
				index++
				continue
			}
			if !assigned {
				value = "true"
			}
			switch name {
			case FlagJSON:
				explicit = true
				pretty = boolValue(value)
			case FlagJSONCompact:
				explicit = true
				compact = boolValue(value)
			}
			continue
		}
		if shorthand, short := strings.CutPrefix(arg, "-"); short {
			for len(shorthand) > 0 {
				flag := findFlag(shorthand[:1], true)
				if flag == nil {
					break
				}
				shorthand = shorthand[1:]
				if flag.NoOptDefVal == "" {
					if shorthand == "" {
						index++
					}
					break
				}
				if strings.HasPrefix(shorthand, "=") {
					break
				}
			}
		}
	}
	switch {
	case compact:
		return JSONCompact, explicit
	case pretty:
		return JSONPretty, explicit
	}
	return JSONNone, explicit
}

func boolValue(value string) bool {
	parsed, err := strconv.ParseBool(value)
	return err == nil && parsed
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
