package cli

import (
	"fmt"

	"github.com/mclucy/lucy/install"
	"github.com/mclucy/lucy/javainstall"
	"github.com/mclucy/lucy/resolve"
	"github.com/spf13/cobra"
)

// Flag names the installation commands share. A command registers only the
// flags it documents; readResolutionPolicy ignores an unregistered choice.
const (
	flagLockedName           = "locked"
	flagOfflineName          = "offline"
	flagWithOptionalName     = "with-optional"
	flagAcceptBrokenName     = "accept-broken"
	flagOverwriteName        = "overwrite"
	flagRefreshBootstrapName = "refresh-bootstrap"
	flagForceName            = "force"
)

// resolutionPolicy is the acquisition and resolution choice one command makes.
// It carries the backend enumerations, so no flag boolean reaches
// install.Converge.
type resolutionPolicy struct {
	locking          install.Locking
	dependencies     install.DependencySet
	strictness       resolve.Strictness
	offline          bool
	overwrite        bool
	refreshBootstrap bool
}

func validateResolutionFlags(cmd *cobra.Command) error {
	if flagBool(cmd, flagLockedName) && flagBool(cmd, flagWithOptionalName) {
		return fmt.Errorf("--%s cannot be combined with --%s", flagLockedName, flagWithOptionalName)
	}
	return nil
}

// readResolutionPolicy maps the flags a command registered onto the policy.
func readResolutionPolicy(cmd *cobra.Command) resolutionPolicy {
	policy := resolutionPolicy{
		dependencies:     install.RequiredDependencies,
		strictness:       resolve.StrictnessStrict,
		offline:          flagBool(cmd, flagOfflineName),
		overwrite:        flagBool(cmd, flagOverwriteName),
		refreshBootstrap: flagBool(cmd, flagRefreshBootstrapName),
	}
	switch {
	case flagBool(cmd, flagLockedName):
		policy.locking = install.LockedRefused
	case flagBool(cmd, flagWithOptionalName):
		policy.dependencies = install.OptionalDependencies
	}
	if flagBool(cmd, flagAcceptBrokenName) {
		policy.acceptBroken()
	}
	return policy
}

// converge maps the policy onto the installation mode.
func (p resolutionPolicy) converge() install.Converge {
	return install.Converge{
		Basis: install.Basis{
			Acquisition: install.Acquisition{Offline: p.offline},
			Overwrite:   p.overwrite,
			Strictness:  p.strictness,
		},
		Dependencies:     p.dependencies,
		Locking:          p.locking,
		RefreshBootstrap: p.refreshBootstrap,
	}
}

// acceptBroken completes an installation despite module problems.
func (p *resolutionPolicy) acceptBroken() {
	p.strictness = resolve.StrictnessAcceptBroken
}

// acceptPackageConflicts commits a downgrade that conflicts with other
// packages.
func (p *resolutionPolicy) acceptPackageConflicts() {
	p.strictness = resolve.StrictnessAcceptPackageConflicts
}

// javaPolicy names whether an installation provisions a runtime.
//
//sumtype:decl
type javaPolicy interface{ isJavaPolicy() }

// javaUnmanaged leaves runtime provisioning to the operator.
type javaUnmanaged struct{}

// javaProvisioned installs the runtime the server asks for.
type javaProvisioned struct {
	allowRepository bool
}

func (javaUnmanaged) isJavaPolicy()   {}
func (javaProvisioned) isJavaPolicy() {}

// attachJavaPolicy installs the provisioning hook the policy authorizes.
func attachJavaPolicy(
	policy javaPolicy,
	mode *install.Converge,
	output *installOutput,
	host *javainstall.Host,
	interactive bool,
) {
	switch policy := policy.(type) {
	case javaUnmanaged:
	case javaProvisioned:
		mode.ProvisionJava = output.provisionJava(
			host,
			javainstall.Request{
				Interactive:     interactive,
				AllowRepository: policy.allowRepository,
			},
			mode.Acquisition.Offline,
		)
	}
}

func flagBool(cmd *cobra.Command, name string) bool {
	value, _ := cmd.Flags().GetBool(name)
	return value
}
