package cli

import (
	"context"
	"fmt"

	"charm.land/huh/v2"
	"github.com/mclucy/lucy/install"
	"github.com/mclucy/lucy/internal/cli/help"
	"github.com/spf13/cobra"
)

const flagUpgradeDryRunName = "dry-run"

func NewUpgradeCommand(
	contracts *JSONContracts,
	inv *Invocation,
	apps AppProvider,
) *cobra.Command {
	upgradeCmd := &cobra.Command{
		Use:     "upgrade [packages...]",
		Short:   help.UpgradeShort,
		Aliases: []string{"up", "update"},
		Args:    cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return actionUpgrade(cmd, inv, apps, args)
		},
	}
	RegisterResult[*install.Result](contracts, upgradeCmd)
	upgradeCmd.Flags().Bool(
		flagUpgradeDryRunName,
		false,
		"Resolve and show the changes without applying them",
	)
	return upgradeCmd
}

func actionUpgrade(
	cmd *cobra.Command,
	inv *Invocation,
	apps AppProvider,
	args []string,
) error {
	dryRun, _ := cmd.Flags().GetBool(flagUpgradeDryRunName)
	noInteractive, _ := cmd.Flags().GetBool(FlagNoInteractive)
	jsonMode := JSONMode(cmd) != JSONNone

	machine, err := apps()
	if err != nil {
		return err
	}
	ctx := cmd.Context()
	output := newInstallOutput(cmd, inv)
	defer output.Close()
	plan, err := machine.Operations.PlanUpgrade(
		ctx,
		inv.Directory,
		args,
		install.Acquisition{Trace: output.Trace()},
	)
	if err != nil {
		return output.Failure(err)
	}
	output.EndProgress()
	if dryRun {
		return output.RenderUpgradePlan(plan.Result)
	}
	if !plan.Result.Changed() {
		output.RestartProgress()
		return output.Render(plan.Result)
	}
	if !jsonMode {
		if !noInteractive {
			if !NewPromptGate(cmd, inv).Available() {
				return fmt.Errorf("apply without a prompt with --%s", FlagNoInteractive)
			}
			output.RenderUpgradePreview(plan.Result)
			confirmed, err := promptUpgradeConfirm(ctx, cmd)
			if err != nil {
				return err
			}
			if !confirmed {
				return nil
			}
			// The preview already rendered the plan's warnings.
			plan.Result.Warnings = nil
		}
	}
	output.RestartProgress()
	result, err := machine.Operations.ApplyUpgrade(
		ctx,
		inv.Directory,
		plan,
		install.Acquisition{Trace: output.Trace()},
	)
	if err != nil {
		return output.Failure(err)
	}
	return output.Render(result)
}

func promptUpgradeConfirm(ctx context.Context, cmd *cobra.Command) (bool, error) {
	confirmed := false
	form := huh.NewForm(huh.NewGroup(huh.NewConfirm().
		Title("Apply the planned upgrade?").
		Value(&confirmed))).
		WithInput(cmd.InOrStdin()).
		WithOutput(cmd.ErrOrStderr())
	if err := RunPrompt(ctx, form); err != nil {
		return false, err
	}
	return confirmed, nil
}
