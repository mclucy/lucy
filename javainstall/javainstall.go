// Package javainstall installs a Java runtime through the most native method
// the host offers. The order is a Java version manager the user already runs,
// then the system package manager, then a vendor repository the user consented
// to, and last a per-user download. Lucy never changes the default Java of the
// user or the system.
package javainstall

import (
	"github.com/mclucy/lucy/java"
)

// Request names the Java runtime to install and the choices of the invoking
// command.
type Request struct {
	Major        int
	Distribution java.Distribution
	// Interactive reports that a terminal can answer password and agreement
	// prompts. A non-interactive request never elevates.
	Interactive bool
	// AllowRepository records the user's consent to add a vendor package
	// repository to the system package manager.
	AllowRepository bool
}

// Method names the mechanism that performs an installation.
type Method string

const (
	MethodSDKMAN   Method = "sdkman"
	MethodMise     Method = "mise"
	MethodAsdf     Method = "asdf"
	MethodHomebrew Method = "brew"
	MethodScoop    Method = "scoop"
	MethodWinget   Method = "winget"
	MethodApt      Method = "apt"
	MethodDnf      Method = "dnf"
	MethodZypper   Method = "zypper"
	MethodPacman   Method = "pacman"
	MethodApk      Method = "apk"
	MethodDownload Method = "download"
)

// Elevation names who obtains the rights a step needs.
type Elevation int

const (
	// ElevationNone runs the step as the current user.
	ElevationNone Elevation = iota
	// ElevationRoot runs the step as root: directly when Lucy already runs as
	// root, otherwise through sudo.
	ElevationRoot
	// ElevationSelf runs the step as the current user. The tool asks for rights
	// or agreements itself, so the step needs an interactive terminal.
	ElevationSelf
)

// Step is one command of a plan.
type Step struct {
	Args      []string
	Elevation Elevation
	// Input is fed to the standard input when set. An empty Input connects the
	// terminal, so the tool can prompt.
	Input string
}

// PlanSummary describes what a plan installs.
type PlanSummary struct {
	Method       Method
	Package      string
	Distribution java.Distribution
	Major        int
}

// Plan is one way to install the requested Java.
//
//sumtype:decl
type Plan interface {
	isPlan()
	Summary() PlanSummary
	Commands() []string
}

// installPlan is the payload of a plan that a package manager runs.
type installPlan struct {
	Method       Method
	Package      string
	Distribution java.Distribution
	Major        int
	Steps        []Step
	// KeepDefault restores the system default Java captured before the steps,
	// because package execution can move it before a later failure or
	// cancellation.
	KeepDefault bool
	// root is the elevation fact captured while planning, so Commands renders
	// the same sudo prefixes that execution uses.
	root bool
}

// System installs the request through a package manager.
type System struct{ installPlan }

// VendorRepo adds a vendor package repository before it runs its steps.
type VendorRepo struct {
	installPlan
	Repository Repository
}

// Managed downloads the request into the host's managed runtime directory.
type Managed struct {
	// Package is the archive filename.
	Package      string
	Distribution java.Distribution
	Major        int
	// root is the managed runtime directory captured while planning, so
	// Commands and execution name the same destination.
	root     string
	download *download
}

func (System) isPlan()     {}
func (VendorRepo) isPlan() {}
func (Managed) isPlan()    {}

func (p System) Summary() PlanSummary     { return summaryOf(p.installPlan) }
func (p VendorRepo) Summary() PlanSummary { return summaryOf(p.installPlan) }
func (p Managed) Summary() PlanSummary {
	return PlanSummary{
		Method:       MethodDownload,
		Package:      p.Package,
		Distribution: p.Distribution,
		Major:        p.Major,
	}
}

func summaryOf(p installPlan) PlanSummary {
	return PlanSummary{
		Method:       p.Method,
		Package:      p.Package,
		Distribution: p.Distribution,
		Major:        p.Major,
	}
}

// SkipReason tells why a plan that could install the request is not usable.
type SkipReason uint8

const (
	// SkipNone means the plan is usable.
	SkipNone SkipReason = iota
	// SkipNeedsRoot means the plan needs root and Lucy can neither run as root
	// nor use sudo.
	SkipNeedsRoot
	// SkipNeedsTerminal means the tool prompts for rights or agreements and no
	// interactive terminal is available.
	SkipNeedsTerminal
	// SkipNeedsRepositoryConsent means the plan adds a vendor repository and
	// the user did not consent.
	SkipNeedsRepositoryConsent
	// SkipNeedsInteractive means the plan uses a package manager, which only
	// an interactive invocation offers.
	SkipNeedsInteractive
)

// Skipped is a plan that could install the request but is not usable on this
// invocation.
type Skipped struct {
	Plan Plan
	// Repository is the vendor repository the plan would add, when it adds one.
	Repository *Repository
	Reason     SkipReason
}

// stepsOf returns the repository steps followed by the install steps.
func stepsOf(plan Plan) []Step {
	switch p := plan.(type) {
	case Managed:
		return nil
	case System:
		return p.Steps
	case VendorRepo:
		return append(append([]Step{}, p.Repository.Steps...), p.Steps...)
	}
	return nil
}

// skipReason reports whether plan can run for req on this host.
func skipReason(plan Plan, req Request, host *Host) (SkipReason, *Repository) {
	switch p := plan.(type) {
	case Managed:
		return SkipNone, nil
	case System:
		return stepReason(p.Steps, req, host), nil
	case VendorRepo:
		if !req.AllowRepository {
			return SkipNeedsRepositoryConsent, &p.Repository
		}
		if p.Repository.Key != nil || len(p.Repository.Files) > 0 {
			if !host.rootAvailable(req.Interactive) {
				return SkipNeedsRoot, &p.Repository
			}
		}
		return stepReason(stepsOf(p), req, host), &p.Repository
	}
	return SkipNone, nil
}

func stepReason(steps []Step, req Request, host *Host) SkipReason {
	for _, step := range steps {
		switch step.Elevation {
		case ElevationNone:
		case ElevationRoot:
			if !host.rootAvailable(req.Interactive) {
				return SkipNeedsRoot
			}
		case ElevationSelf:
			if !req.Interactive {
				return SkipNeedsTerminal
			}
		}
	}
	return SkipNone
}
