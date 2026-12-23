package cli

import (
	"fmt"

	"github.com/mclucy/lucy/install"
	"github.com/mclucy/lucy/internal/cli/help"
	"github.com/spf13/cobra"
)

const (
	flagAllowPartialName    = "allow-partial"
	flagInstallJavaName     = "java"
	flagInstallJavaRepoName = "add-java-repository"
)

func NewInstallCommand(
	contracts *JSONContracts,
	inv *Invocation,
	apps AppProvider,
) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "install",
		Short:   help.InstallShort,
		Args:    cobra.NoArgs,
		Aliases: []string{"i"},
	}
	cmd.Flags().Bool(
		flagLockedName,
		false,
		"Do not resolve new versions; fail when the lock cannot satisfy",
	)
	cmd.Flags().Bool(
		flagAllowPartialName,
		false,
		"Replay the current lock and skip packages that cannot be downloaded or verified",
	)
	cmd.Flags().Bool(
		flagOfflineName,
		false,
		"Use only locally available artifacts",
	)
	cmd.Flags().Bool(
		flagWithOptionalName,
		false,
		"Also install optional dependencies and record them as explicit packages",
	)
	cmd.Flags().Bool(
		flagAcceptBrokenName,
		false,
		"Complete the installation even when required modules are missing or versions do not satisfy their constraints",
	)
	cmd.Flags().Bool(
		flagOverwriteName,
		false,
		"Replace files already present at package destinations",
	)
	cmd.Flags().BoolP(
		flagForceName,
		"f",
		false,
		"Combine --accept-broken and --overwrite",
	)
	cmd.Flags().Bool(
		flagInstallJavaName,
		false,
		"Also install the Java runtime the server asks for when no installed runtime meets it",
	)
	cmd.Flags().Bool(
		flagInstallJavaRepoName,
		false,
		"Let --java add the Java vendor's package repository to the system package manager",
	)
	cmd.Flags().Bool(
		flagRefreshBootstrapName,
		false,
		"Run bootstrap again instead of reusing the current runtime or a snapshot",
	)
	return (Command[*install.Result]{
		Cobra: cmd,
		Sink:  Operation,
		Run: func(cmd *cobra.Command, out *Output, args []string) (*install.Result, error) {
			return actionInstall(cmd, out, inv, apps, args)
		},
		Text: renderInstallResult,
	}).Register(contracts, inv)
}

func actionInstall(
	cmd *cobra.Command,
	out *Output,
	inv *Invocation,
	apps AppProvider,
	_ []string,
) (*install.Result, error) {
	installJava := flagBool(cmd, flagInstallJavaName)
	allowRepository := flagBool(cmd, flagInstallJavaRepoName)
	if allowRepository && !installJava {
		return nil, fmt.Errorf("--%s needs --%s", flagInstallJavaRepoName, flagInstallJavaName)
	}
	if err := validateResolutionFlags(cmd); err != nil {
		return nil, err
	}

	policy := readResolutionPolicy(cmd)
	if flagBool(cmd, flagForceName) {
		policy.overwrite = true
		policy.acceptBroken()
	}
	mode := policy.converge()
	mode.AllowPartial = flagBool(cmd, flagAllowPartialName)
	if mode.AllowPartial && mode.Dependencies == install.OptionalDependencies {
		return nil, fmt.Errorf("--%s cannot be combined with --%s", flagAllowPartialName, flagWithOptionalName)
	}
	java := javaPolicy(javaUnmanaged{})
	if installJava {
		java = javaProvisioned{allowRepository: allowRepository}
	}

	machine, err := apps()
	if err != nil {
		return nil, err
	}
	output := out.installProgress()
	defer output.spool.Discard()
	mode.Acquisition.Trace = output.Trace()
	attachJavaPolicy(java, &mode, output, machine.JavaHost, NewPromptGate(cmd, inv).Available())
	result, err := machine.Operations.Sync(cmd.Context(), inv.Directory, mode)
	if err != nil {
		return nil, output.Failure(err)
	}
	return output.prepareResult(result), nil
}
