package cli

import (
	"fmt"

	"github.com/mclucy/lucy/install"
	"github.com/mclucy/lucy/internal/cli/help"
	"github.com/mclucy/lucy/javainstall"
	"github.com/mclucy/lucy/resolve"
	"github.com/spf13/cobra"
)

const (
	flagInstallLockedName           = "locked"
	flagInstallOfflineName          = "offline"
	flagInstallWithOptionalName     = "with-optional"
	flagInstallAcceptBrokenName     = "accept-broken"
	flagInstallOverwriteName        = "overwrite"
	flagInstallForceName            = "force"
	flagInstallJavaName             = "java"
	flagInstallJavaRepoName         = "add-java-repository"
	flagInstallRefreshBootstrapName = "refresh-bootstrap"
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
		flagInstallLockedName,
		false,
		"Do not resolve new versions; fail when the lock cannot satisfy",
	)
	cmd.Flags().Bool(
		flagInstallOfflineName,
		false,
		"Disallow network acquisition; fail if any file is missing or mismatched",
	)
	cmd.Flags().Bool(
		flagInstallWithOptionalName,
		false,
		"Also install optional dependencies and record them as explicit packages",
	)
	cmd.Flags().Bool(
		flagInstallAcceptBrokenName,
		false,
		"Complete the installation even when required modules are missing or versions do not satisfy their constraints",
	)
	cmd.Flags().Bool(
		flagInstallOverwriteName,
		false,
		"Replace files already present at package destinations",
	)
	cmd.Flags().BoolP(
		flagInstallForceName,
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
		flagInstallRefreshBootstrapName,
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
	locked, _ := cmd.Flags().GetBool(flagInstallLockedName)
	offline, _ := cmd.Flags().GetBool(flagInstallOfflineName)
	withOptional, _ := cmd.Flags().GetBool(flagInstallWithOptionalName)
	acceptBroken, _ := cmd.Flags().GetBool(flagInstallAcceptBrokenName)
	overwrite, _ := cmd.Flags().GetBool(flagInstallOverwriteName)
	force, _ := cmd.Flags().GetBool(flagInstallForceName)
	installJava, _ := cmd.Flags().GetBool(flagInstallJavaName)
	addJavaRepository, _ := cmd.Flags().GetBool(flagInstallJavaRepoName)
	refreshBootstrap, _ := cmd.Flags().GetBool(flagInstallRefreshBootstrapName)
	if addJavaRepository && !installJava {
		return nil, fmt.Errorf("--%s needs --%s", flagInstallJavaRepoName, flagInstallJavaName)
	}
	if locked && withOptional {
		return nil, fmt.Errorf(
			"--%s cannot be combined with --%s",
			flagInstallLockedName,
			flagInstallWithOptionalName,
		)
	}

	mode := install.Converge{
		Basis: install.Basis{
			Acquisition: install.Acquisition{Offline: offline},
			Overwrite:   overwrite || force,
			Strictness:  resolve.StrictnessStrict,
		},
		Dependencies:     install.RequiredDependencies,
		RefreshBootstrap: refreshBootstrap,
	}
	switch {
	case locked:
		mode.Locking = install.LockedRefused
	case withOptional:
		mode.Dependencies = install.OptionalDependencies
	}
	if acceptBroken || force {
		mode.Strictness = resolve.StrictnessAcceptBroken
	}

	machine, err := apps()
	if err != nil {
		return nil, err
	}
	output := out.installProgress()
	defer output.spool.Discard()
	mode.Acquisition.Trace = output.Trace()
	if installJava {
		mode.ProvisionJava = output.provisionJava(
			machine.JavaHost,
			javainstall.Request{
				Interactive:     NewPromptGate(cmd, inv).Available(),
				AllowRepository: addJavaRepository,
			},
			offline,
		)
	}
	result, err := machine.Operations.Sync(cmd.Context(), inv.Directory, mode)
	if err != nil {
		return nil, output.Failure(err)
	}
	return output.prepareResult(result), nil
}
