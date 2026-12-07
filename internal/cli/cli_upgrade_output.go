package cli

import (
	"errors"
	"fmt"

	"github.com/mclucy/lucy/install"
)

// RenderUpgradePreview prints the changes a plan would make before a
// confirmation prompt.
func (o *installOutput) RenderUpgradePreview(result *install.Result) {
	if result == nil || o.JSON() {
		return
	}
	o.renderUpgradeChanges(result)
	// The confirmation decides on these warnings, so render them before the
	// prompt instead of after the upgrade.
	for _, warning := range result.Warnings {
		o.Warn(errors.New(warning))
	}
}

// RenderUpgradePlan reports the changes an upgrade would make without
// publishing them. Machine output keeps the install result shape and clears
// the publication flags the plan would set while applying.
func (o *installOutput) RenderUpgradePlan(result *install.Result) error {
	if result == nil {
		return nil
	}
	result.Warnings = append(result.Warnings, warningMessages(javaWarnings(result.Java))...)
	result.Warnings = append(result.Warnings, o.Warnings()...)
	if o.JSON() {
		planned := *result
		planned.PublishedManifest = false
		planned.PublishedLock = false
		return installJSON.Write(o.Output, &planned)
	}
	if !o.renderUpgradeChanges(result) {
		fmt.Fprintln(o.Human(), o.inv.Theme.Success("✓")+" Already up to date")
	} else {
		fmt.Fprintln(o.Human(), o.inv.Theme.Muted("No files were changed."))
	}
	for _, warning := range result.Warnings {
		o.Warn(errors.New(warning))
	}
	return nil
}

func (o *installOutput) renderUpgradeChanges(result *install.Result) bool {
	if !result.Changed() {
		return false
	}
	fmt.Fprintln(o.Human(), "Plan:")
	for _, line := range packageChangeLines(result.Packages, o.inv.Theme) {
		fmt.Fprintln(o.Human(), line)
	}
	for _, change := range result.ManifestChanges {
		fmt.Fprintf(
			o.Human(),
			"  %s manifest %s  %s → %s\n",
			o.inv.Theme.Warning("~"),
			change.Reference,
			change.PreviousSelector,
			change.Selector,
		)
	}
	return true
}
