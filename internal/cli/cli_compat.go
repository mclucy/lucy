package cli

import (
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// Temporary machine-readable failure type for the schema command, which the
// typed failure union has not adopted yet.
type ErrorDocument struct {
	Schema  int            `json:"schema"`
	Kind    string         `json:"kind"`
	Code    string         `json:"code"`
	Title   string         `json:"title"`
	Details []string       `json:"details"`
	Hint    string         `json:"hint,omitempty"`
	Facts   map[string]any `json:"facts,omitempty"`
	Log     string         `json:"log"`
}

// JSONModeFromArgs reports the output flags without mistaking another flag's
// value for an option. The command pipeline reads the same flags.
func JSONModeFromArgs(cmd *cobra.Command, args []string) JSONRendering {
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
				pretty = boolValue(value)
			case FlagJSONCompact:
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
	if compact {
		return JSONCompact
	}
	if pretty {
		return JSONPretty
	}
	return JSONNone
}

func boolValue(value string) bool {
	parsed, err := strconv.ParseBool(value)
	return err == nil && parsed
}
