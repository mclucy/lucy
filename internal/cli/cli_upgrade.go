package cli

import (
	"context"
	"fmt"

	"charm.land/huh/v2"
	"github.com/mclucy/lucy/install"
	"github.com/mclucy/lucy/internal/cli/completion"
	"github.com/mclucy/lucy/internal/cli/help"
	"github.com/mclucy/lucy/internal/union"
	"github.com/spf13/cobra"
)

const flagUpgradeDryRunName = "dry-run"

// upgradeOutcome is what one upgrade invocation produced.
//
//sumtype:decl
type upgradeOutcome interface{ isUpgradeOutcome() }

// upgradePlanned reports a preview that wrote nothing.
type upgradePlanned struct{ install.Result }

// upgradeApplied reports the installation that wrote the workspace.
type upgradeApplied struct{ install.Result }

// upgradeDeclined reports that the operator rejected the previewed change.
type upgradeDeclined struct{}

func (upgradePlanned) isUpgradeOutcome()  {}
func (upgradeApplied) isUpgradeOutcome()  {}
func (upgradeDeclined) isUpgradeOutcome() {}

var upgradeOutcomes = union.New([]union.Variant[upgradeOutcome]{
	{Kind: "planned", Zero: upgradePlanned{}},
	{Kind: "applied", Zero: upgradeApplied{}},
	{Kind: "declined", Zero: upgradeDeclined{}},
}...)

func NewUpgradeCommand(
	contracts *JSONContracts,
	inv *Invocation,
	apps AppProvider,
) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "upgrade [packages...]",
		Short:   help.UpgradeShort,
		Aliases: []string{"up", "update"},
		Args:    cobra.ArbitraryArgs,
		ValidArgsFunction: func(
			cmd *cobra.Command,
			_ []string,
			toComplete string,
		) ([]string, cobra.ShellCompDirective) {
			root := completion.CompletionDirectory(cmd, inv.Directory)
			candidates := completion.ManifestRootCandidates(root, "")
			return completion.CompleteNoFiles(completion.CompletePackageToken(
				toComplete, candidates, false))
		},
	}
	cmd.Flags().Bool(
		flagUpgradeDryRunName,
		false,
		"Resolve and show the changes without applying them",
	)
	return (Command[upgradeOutcome]{
		Cobra:      cmd,
		Sink:       Operation,
		Marshalers: upgradeOutcomes.Marshalers(),
		Run: func(cmd *cobra.Command, out *Output, args []string) (upgradeOutcome, error) {
			return actionUpgrade(cmd, out, inv, apps, args)
		},
		Text: renderUpgradeOutcome,
	}).Register(contracts, inv)
}

func actionUpgrade(
	cmd *cobra.Command,
	out *Output,
	inv *Invocation,
	apps AppProvider,
	args []string,
) (upgradeOutcome, error) {
	dryRun := flagBool(cmd, flagUpgradeDryRunName)
	noInteractive := flagBool(cmd, FlagNoInteractive)

	machine, err := apps()
	if err != nil {
		return nil, err
	}
	ctx := cmd.Context()
	output := out.installProgress()
	defer output.spool.Discard()
	plan, err := machine.Operations.PlanUpgrade(
		ctx,
		inv.Directory,
		args,
		install.Acquisition{Trace: output.Trace()},
	)
	if err != nil {
		return nil, output.Failure(err)
	}
	output.EndProgress()
	planned := plan.Result
	if dryRun {
		preview := *output.prepareResult(planned)
		preview.PublishedManifest = false
		preview.PublishedLock = false
		return upgradePlanned{Result: preview}, nil
	}
	if !planned.Changed() {
		output.RestartProgress()
		return upgradeApplied{Result: *output.prepareResult(planned)}, nil
	}
	if !out.JSON() && !noInteractive {
		if !NewPromptGate(cmd, inv).Available() {
			return nil, fmt.Errorf("apply without a prompt with --%s", FlagNoInteractive)
		}
		renderUpgradePreview(out, output.prepareResult(planned))
		confirmed, err := promptUpgradeConfirm(ctx, cmd)
		if err != nil {
			return nil, err
		}
		if !confirmed {
			return upgradeDeclined{}, nil
		}
		// The preview already rendered the plan's warnings.
		planned.Warnings = nil
	}
	output.RestartProgress()
	result, err := machine.Operations.ApplyUpgrade(
		ctx,
		inv.Directory,
		plan,
		install.Acquisition{Trace: output.Trace()},
	)
	if err != nil {
		return nil, output.Failure(err)
	}
	return upgradeApplied{Result: *output.prepareResult(result)}, nil
}

func renderUpgradeOutcome(
	cmd *cobra.Command,
	output *Output,
	_ []string,
	outcome upgradeOutcome,
) error {
	switch outcome := outcome.(type) {
	case upgradePlanned:
		return renderUpgradePlan(output, &outcome.Result)
	case upgradeApplied:
		return renderInstallResult(cmd, output, nil, &outcome.Result)
	case upgradeDeclined:
		return nil
	}
	return nil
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
