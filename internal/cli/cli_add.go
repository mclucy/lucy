package cli

import (
	"fmt"
	"strings"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/install"
	"github.com/mclucy/lucy/internal/cli/help"
	"github.com/mclucy/lucy/operation"
	"github.com/mclucy/lucy/resolve"
	"github.com/spf13/cobra"
)

const (
	flagWithOptionalName = "with-optional"
	flagLockedName       = "locked"
	flagOfflineName      = "offline"
	flagDowngradeName    = "downgrade"
	flagForceName        = "force"
)

func NewAddCommand(
	contracts *JSONContracts,
	inv *Invocation,
	apps AppProvider,
) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "add",
		Short:   help.AddShort,
		Args:    cobra.MinimumNArgs(1),
		Aliases: []string{"a"},
		PreRunE: func(cmd *cobra.Command, args []string) error {
			ecosystem, _ := cmd.Flags().GetString(FlagEcosystem)
			if ecosystem != "" && !catalog.Ecosystem(ecosystem).Valid() {
				return fmt.Errorf("invalid ecosystem %q", ecosystem)
			}
			return validateAddDowngradeFlags(cmd, args)
		},
	}
	cmd.Flags().Bool(
		flagWithOptionalName,
		false,
		"Also install optional upstream dependencies",
	)
	cmd.Flags().Bool(
		flagLockedName,
		false,
		"Do not resolve new versions; fail when the lock cannot satisfy",
	)
	cmd.Flags().Bool(
		flagOfflineName,
		false,
		"Disallow network access; fail if a needed file is not already available locally",
	)
	cmd.Flags().Int(
		flagDowngradeName,
		0,
		"Step back N versions from the locked version; --downgrade=N, default 1",
	)
	cmd.Flags().Lookup(flagDowngradeName).NoOptDefVal = "1"
	cmd.Flags().Bool(
		flagForceName,
		false,
		"Commit the downgrade despite package conflicts (requires --downgrade)",
	)
	AddEcosystemFlag(cmd)
	return (Command[*install.Result]{
		Cobra: cmd,
		Sink:  Operation,
		Run: func(cmd *cobra.Command, out *Output, args []string) (*install.Result, error) {
			return actionAdd(cmd, out, inv, apps, args)
		},
		Text: renderInstallResult,
	}).Register(contracts, inv)
}

func validateAddDowngradeFlags(cmd *cobra.Command, args []string) error {
	force, _ := cmd.Flags().GetBool(flagForceName)
	if !cmd.Flags().Changed(flagDowngradeName) {
		if force {
			return fmt.Errorf("--%s requires --%s", flagForceName, flagDowngradeName)
		}
		return nil
	}

	steps, _ := cmd.Flags().GetInt(flagDowngradeName)
	if steps < 1 {
		return fmt.Errorf("--%s needs a positive step count", flagDowngradeName)
	}
	if locked, _ := cmd.Flags().GetBool(flagLockedName); locked {
		return fmt.Errorf(
			"--%s cannot be combined with --%s",
			flagDowngradeName,
			flagLockedName,
		)
	}
	if offline, _ := cmd.Flags().GetBool(flagOfflineName); offline {
		return fmt.Errorf(
			"--%s cannot be combined with --%s",
			flagDowngradeName,
			flagOfflineName,
		)
	}
	for _, raw := range args {
		if strings.ContainsRune(raw, '@') {
			return fmt.Errorf(
				"--%s does not accept a version selector: %q",
				flagDowngradeName,
				raw,
			)
		}
	}
	return nil
}

func actionAdd(
	cmd *cobra.Command,
	out *Output,
	inv *Invocation,
	apps AppProvider,
	args []string,
) (*install.Result, error) {
	withOptional, _ := cmd.Flags().GetBool(flagWithOptionalName)
	locked, _ := cmd.Flags().GetBool(flagLockedName)
	offline, _ := cmd.Flags().GetBool(flagOfflineName)
	force, _ := cmd.Flags().GetBool(flagForceName)
	downgrade := cmd.Flags().Changed(flagDowngradeName)
	steps, _ := cmd.Flags().GetInt(flagDowngradeName)

	ecosystem, _ := cmd.Flags().GetString(FlagEcosystem)

	if locked && withOptional {
		return nil, fmt.Errorf(
			"--%s cannot be combined with --%s",
			flagLockedName,
			flagWithOptionalName,
		)
	}

	mode := install.Converge{
		Basis: install.Basis{
			Acquisition: install.Acquisition{Offline: offline},
			Strictness:  resolve.StrictnessStrict,
		},
		Dependencies: install.RequiredDependencies,
	}
	switch {
	case locked:
		mode.Locking = install.LockedRefused
	case withOptional:
		mode.Dependencies = install.OptionalDependencies
	}

	output := out.installProgress()
	defer output.spool.Discard()
	mode.Acquisition.Trace = output.Trace()
	ctx := cmd.Context()
	machine, err := apps()
	if err != nil {
		return nil, err
	}
	var result *install.Result
	if downgrade {
		if force {
			mode.Strictness = resolve.StrictnessAcceptPackageConflicts
		}
		result, err = machine.Operations.Downgrade(
			ctx,
			inv.Directory,
			args,
			catalog.Ecosystem(ecosystem),
			operation.DowngradeOptions{
				Steps:   steps,
				Install: mode,
			},
		)
	} else {
		result, err = machine.Operations.Add(
			ctx,
			inv.Directory,
			args,
			catalog.Ecosystem(ecosystem),
			mode,
		)
	}
	if err != nil {
		return nil, output.Failure(err)
	}
	return output.prepareResult(result), nil
}
