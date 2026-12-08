package cli

import (
	"errors"
	"fmt"

	"github.com/mclucy/lucy/install"
)

// renderUpgradePreview prints the changes a plan would make before a
// confirmation prompt.
func renderUpgradePreview(output *Output, result *install.Result) {
	renderUpgradeChanges(output, result)
	// The confirmation decides on these warnings, so render them before the
	// prompt instead of after the upgrade.
	for _, warning := range result.Warnings {
		output.Warn(errors.New(warning))
	}
}

// renderUpgradePlan reports the changes an upgrade would make without
// publishing them.
func renderUpgradePlan(output *Output, result *install.Result) error {
	if !renderUpgradeChanges(output, result) {
		fmt.Fprintln(output.Human(), output.inv.Theme.Success("✓")+" Already up to date")
	} else {
		fmt.Fprintln(output.Human(), output.inv.Theme.Muted("No files were changed."))
	}
	for _, warning := range result.Warnings {
		output.Warn(errors.New(warning))
	}
	return nil
}

func renderUpgradeChanges(output *Output, result *install.Result) bool {
	if !result.Changed() {
		return false
	}
	fmt.Fprintln(output.Human(), "Plan:")
	for _, line := range packageChangeLines(result.Packages, output.inv.Theme) {
		fmt.Fprintln(output.Human(), line)
	}
	for _, change := range result.ManifestChanges {
		fmt.Fprintf(
			output.Human(),
			"  %s manifest %s  %s → %s\n",
			output.inv.Theme.Warning("~"),
			change.Reference,
			change.PreviousSelector,
			change.Selector,
		)
	}
	return true
}
