package cli

import (
	"fmt"
	"io"

	"github.com/mclucy/lucy/config"
	"github.com/mclucy/lucy/internal/cli/completion"
	"github.com/mclucy/lucy/internal/cli/help"
	"github.com/mclucy/lucy/internal/union"
	"github.com/spf13/cobra"
	"go.yaml.in/yaml/v4"
)

const (
	flagConfigGlobalName = "global"
	flagConfigForceName  = "force"
)

//sumtype:decl
type configValue interface{ isConfigValue() }

type (
	configLayer      struct{ config.Values }
	configJava       struct{ config.Java }
	configGitHub     struct{ config.GitHub }
	configCurseForge struct{ config.CurseForge }
	configStore      struct{ config.Store }
	configScalar     struct {
		Value string `json:"value"`
	}
)

func (configLayer) isConfigValue()      {}
func (configJava) isConfigValue()       {}
func (configGitHub) isConfigValue()     {}
func (configCurseForge) isConfigValue() {}
func (configStore) isConfigValue()      {}
func (configScalar) isConfigValue()     {}

var configValues = union.New([]union.Variant[configValue]{
	{Kind: "layer", Zero: configLayer{}},
	{Kind: "java", Zero: configJava{}},
	{Kind: "github", Zero: configGitHub{}},
	{Kind: "curseforge", Zero: configCurseForge{}},
	{Kind: "store", Zero: configStore{}},
	{Kind: "scalar", Zero: configScalar{}},
}...)

func NewConfigCommand(contracts *JSONContracts, inv *Invocation) *cobra.Command {
	group := &cobra.Command{Use: "config", Short: help.ConfigShort}
	group.PersistentFlags().Bool(flagConfigGlobalName, false,
		"Use the global configuration instead of the workspace configuration")
	get := (Command[configValue]{
		Cobra: &cobra.Command{
			Use:   "get [key]",
			Short: help.ConfigGetShort,
			Args:  cobra.MaximumNArgs(1),
			ValidArgsFunction: func(
				_ *cobra.Command,
				args []string,
				toComplete string,
			) ([]string, cobra.ShellCompDirective) {
				if len(args) >= 1 {
					return completion.CompleteNothing()
				}
				return completion.CompleteNoFiles(completion.FilterByPrefix(
					completion.ConfigKeyCandidates(false), toComplete))
			},
		},
		Sink: Query,
		Run: func(cmd *cobra.Command, _ *Output, args []string) (configValue, error) {
			return actionConfigGet(cmd, inv, args)
		},
		Text:       renderConfigGet,
		Marshalers: configValues.Marshalers(),
	}).Register(contracts, inv)
	set := leaf(contracts, inv, &cobra.Command{
		Use:   "set <key> <value>",
		Short: help.ConfigSetShort,
		Args:  cobra.ExactArgs(2),
		ValidArgsFunction: func(
			cmd *cobra.Command,
			args []string,
			toComplete string,
		) ([]string, cobra.ShellCompDirective) {
			switch len(args) {
			case 0:
				return completion.CompleteNoFiles(completion.FilterByPrefix(
					completion.ConfigKeyCandidates(true), toComplete))
			case 1:
				key := args[0]
				candidates := completion.FilterByPrefix(
					completion.ConfigValueCandidates(
						cmd.Context(), key, inv.Logger), toComplete)
				if key == "java.home" {
					return completion.CompleteFiles(candidates)
				}
				return completion.CompleteNoFiles(candidates)
			default:
				return completion.CompleteNothing()
			}
		},
	}, Operation,
		func(cmd *cobra.Command, _ *Output, args []string) (*config.WriteResult, error) {
			return actionConfigSet(cmd, inv, args)
		}, renderConfigSet)
	create := leaf(contracts, inv, &cobra.Command{
		Use:   "create",
		Short: help.ConfigCreateShort,
		Args:  cobra.NoArgs,
	}, Operation,
		func(cmd *cobra.Command, _ *Output, _ []string) (*config.WriteResult, error) {
			return actionConfigCreate(cmd, inv)
		}, renderConfigCreate)
	create.Flags().BoolP(flagConfigForceName, "f", false, "Overwrite an existing configuration file")
	group.AddCommand(get, set, create)
	return group
}

func actionConfigGet(cmd *cobra.Command, inv *Invocation, args []string) (configValue, error) {
	service, err := config.New(inv.Directory, inv.Logger)
	if err != nil {
		return nil, err
	}
	var key string
	if len(args) != 0 {
		key = args[0]
	}
	value, err := service.Get(key, configScope(cmd))
	if err != nil {
		return nil, err
	}
	if !config.Secret(key) {
		value = config.Redacted(value)
	}
	switch value := value.(type) {
	case *config.Values:
		return configLayer{Values: *value}, nil
	case config.Java:
		return configJava{Java: value}, nil
	case config.GitHub:
		return configGitHub{GitHub: value}, nil
	case config.CurseForge:
		return configCurseForge{CurseForge: value}, nil
	case config.Store:
		return configStore{Store: value}, nil
	case string:
		return configScalar{Value: value}, nil
	}
	return nil, fmt.Errorf("unsupported config value type %T", value)
}

func renderConfigGet(_ *cobra.Command, out *Output, _ []string, value configValue) error {
	writer := out.Human()
	switch value := value.(type) {
	case configScalar:
		_, err := fmt.Fprintln(writer, value.Value)
		return err
	case configLayer:
		return writeConfigValue(writer, value.Values)
	case configJava:
		return writeConfigValue(writer, value.Java)
	case configGitHub:
		return writeConfigValue(writer, value.GitHub)
	case configCurseForge:
		return writeConfigValue(writer, value.CurseForge)
	case configStore:
		return writeConfigValue(writer, value.Store)
	}
	return fmt.Errorf("no configuration result")
}

func actionConfigSet(cmd *cobra.Command, inv *Invocation, args []string) (*config.WriteResult, error) {
	service, err := config.New(inv.Directory, inv.Logger)
	if err != nil {
		return nil, err
	}
	key, value := args[0], args[1]
	result, err := service.Set(key, value, configScope(cmd))
	if err != nil {
		return nil, err
	}
	inv.Logger.Info("configuration updated", "path", result.Path, "key", key,
		"scope", configScopeLabel(cmd), "created", result.Created)
	return result, nil
}

func renderConfigSet(_ *cobra.Command, output *Output, args []string, result *config.WriteResult) error {
	out := output.Human()
	if result.Created {
		if _, err := fmt.Fprintf(out, "Created %s\n", result.Path); err != nil {
			return err
		}
	}
	key, shown := args[0], args[1]
	if config.Secret(key) && shown != "" {
		shown = config.RedactedValue
	}
	_, err := fmt.Fprintf(out, "Set %s to %s\n", key, shown)
	return err
}

func actionConfigCreate(cmd *cobra.Command, inv *Invocation) (*config.WriteResult, error) {
	service, err := config.New(inv.Directory, inv.Logger)
	if err != nil {
		return nil, err
	}
	force, _ := cmd.Flags().GetBool(flagConfigForceName)
	result, err := service.Create(configScope(cmd), config.CreateOptions{Force: force})
	if err != nil {
		return nil, err
	}
	inv.Logger.Info("configuration written", "path", result.Path,
		"scope", configScopeLabel(cmd), "created", result.Created)
	return result, nil
}

func renderConfigCreate(_ *cobra.Command, output *Output, _ []string, result *config.WriteResult) error {
	verb := "Wrote"
	if result.Created {
		verb = "Created"
	}
	_, err := fmt.Fprintf(output.Human(), "%s %s\n", verb, result.Path)
	return err
}

func configScopeLabel(cmd *cobra.Command) string {
	if configScope(cmd) == config.GlobalScope {
		return "global"
	}
	return "workspace"
}

func configScope(cmd *cobra.Command) config.Scope {
	global, _ := cmd.Flags().GetBool(flagConfigGlobalName)
	if global {
		return config.GlobalScope
	}
	return config.WorkspaceScope
}

func writeConfigValue(out io.Writer, value any) error {
	data, err := yaml.Dump(value)
	if err != nil {
		return fmt.Errorf("encode configuration: %w", err)
	}
	_, err = out.Write(data)
	return err
}
