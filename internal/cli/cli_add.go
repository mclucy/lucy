package cli

import (
	"fmt"
	"strings"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/install"
	"github.com/mclucy/lucy/internal/cli/completion"
	"github.com/mclucy/lucy/internal/cli/help"
	"github.com/mclucy/lucy/operation"
	"github.com/spf13/cobra"
)

const flagDowngradeName = "downgrade"

func NewAddCommand(
	contracts *JSONContracts,
	inv *Invocation,
	apps AppProvider,
) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "add <package>...",
		Short:   help.AddShort,
		Args:    cobra.MinimumNArgs(1),
		Aliases: []string{"a"},
		ValidArgsFunction: func(
			cmd *cobra.Command,
			_ []string,
			toComplete string,
		) ([]string, cobra.ShellCompDirective) {
			root := completion.CompletionDirectory(cmd, inv.Directory)
			ecosystem, _ := cmd.Flags().GetString(FlagEcosystem)
			if ecosystem == "" {
				ecosystem = completion.EffectivePackageEcosystem(root)
			}
			candidates := completion.PackageRegistryPrefixCandidates()
			candidates = append(
				candidates, completion.LockPackageCandidates(root, catalog.Ecosystem(ecosystem))...)
			allowVersion := !cmd.Flags().Changed(flagDowngradeName)
			offered := completion.CompletePackageToken(
				toComplete, candidates, allowVersion)
			completions, directive := completion.CompleteNoFiles(offered)
			// A provider prefix keeps the cursor inside the reference so the
			// user can complete the project after the colon.
			if providerPrefixesOnly(offered) {
				directive |= cobra.ShellCompDirectiveNoSpace
			}
			return completions, directive
		},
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
	completion.RegisterFlagCandidates(
		cmd,
		FlagEcosystem,
		completion.StaticCandidateProvider(
			completion.StaticPackageEcosystemCandidates()),
	)
	return (Command[*install.Result]{
		Cobra: cmd,
		Sink:  Operation,
		Run: func(cmd *cobra.Command, out *Output, args []string) (*install.Result, error) {
			return actionAdd(cmd, out, inv, apps, args)
		},
		Text: renderInstallResult,
	}).Register(contracts, inv)
}

// providerPrefixesOnly reports whether the offered candidates are provider
// prefixes and at least one exists. A package name in the set means the token
// is a real reference, so no-space would be wrong there.
func providerPrefixesOnly(candidates []completion.CompletionCandidate) bool {
	if len(candidates) == 0 {
		return false
	}
	for _, candidate := range candidates {
		if !strings.HasSuffix(candidate.Value, ":") {
			return false
		}
	}
	return true
}

func validateAddDowngradeFlags(cmd *cobra.Command, args []string) error {
	if !cmd.Flags().Changed(flagDowngradeName) {
		if flagBool(cmd, flagForceName) {
			return fmt.Errorf("--%s requires --%s", flagForceName, flagDowngradeName)
		}
		return nil
	}

	steps, _ := cmd.Flags().GetInt(flagDowngradeName)
	if steps < 1 {
		return fmt.Errorf("--%s needs a positive step count", flagDowngradeName)
	}
	if flagBool(cmd, flagLockedName) {
		return fmt.Errorf(
			"--%s cannot be combined with --%s",
			flagDowngradeName,
			flagLockedName,
		)
	}
	if flagBool(cmd, flagOfflineName) {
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
	policy := readResolutionPolicy(cmd)
	downgrade := cmd.Flags().Changed(flagDowngradeName)
	steps, _ := cmd.Flags().GetInt(flagDowngradeName)
	if downgrade && flagBool(cmd, flagForceName) {
		policy.acceptPackageConflicts()
	}
	mode := policy.converge()
	ecosystem, _ := cmd.Flags().GetString(FlagEcosystem)

	if err := validateResolutionFlags(cmd); err != nil {
		return nil, err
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
