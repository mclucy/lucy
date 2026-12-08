// Package javainstall installs a Java runtime through the most native method
// the host offers. The order is a Java version manager the user already runs,
// then the system package manager, then a vendor repository the user consented
// to, and last a per-user download. Lucy never changes the default Java of the
// user or the system.
package javainstall

import (
	"fmt"
	"path/filepath"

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
	// ElevationSelf runs the step as the current user. The tool asks for
	// rights or agreements itself, so the step needs an interactive terminal.
	ElevationSelf
)

// Step is one command of a plan.
type Step struct {
	Args      []string
	Elevation Elevation
	// Input is fed to the standard input when set. An empty Input connects
	// the terminal, so the tool can prompt.
	Input string
}

// PlanSummary describes what a plan installs.
type PlanSummary struct {
	Method       Method
	Package      string
	Distribution java.Distribution
	Major        int
}

// Plan is one way to install the requested Java: package-manager steps, an
// optional vendor repository in front of them, or a managed download.
type Plan struct {
	summary PlanSummary
	// steps run after the repository, when the plan has one.
	steps []Step
	// keepDefault restores the system default Java captured before the steps,
	// because package execution can move it before a later failure.
	keepDefault bool
	// root records whether planning ran as root, so Commands renders the same
	// sudo prefixes that execution uses.
	root bool
	// repository is added before the steps.
	repository *Repository
	// download replaces the steps with a managed download.
	download     *download
	downloadRoot string
}

// Summary describes what the plan installs.
func (p Plan) Summary() PlanSummary { return p.summary }

// Commands describes what Execute runs, one shell-like line per action, in
// the order Execute runs them.
func (p Plan) Commands() []string {
	if p.download != nil {
		directory := p.download.destination
		if p.downloadRoot != "" {
			directory = filepath.Join(p.downloadRoot, directory)
		}
		return []string{
			"download " + p.download.url,
			"verify sha256 " + p.download.checksum,
			"extract into " + directory,
		}
	}
	lines := make([]string, 0, len(p.steps)+4)
	if r := p.repository; r != nil {
		if r.Key != nil {
			lines = append(lines,
				fmt.Sprintf("download %s and verify fingerprint %s", r.Key.URL, r.Key.Fingerprint),
				rootPrefix(p.root)+"write "+r.Key.Path,
			)
		}
		for _, file := range r.Files {
			lines = append(lines, rootPrefix(p.root)+"write "+file.Path)
		}
		for _, step := range r.Steps {
			lines = append(lines, step.command(p.root))
		}
	}
	for _, step := range p.steps {
		lines = append(lines, step.command(p.root))
	}
	return lines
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

// skipReason reports whether the plan can run for req on this host.
func (p Plan) skipReason(req Request, host *Host) (SkipReason, *Repository) {
	if p.download != nil {
		return SkipNone, nil
	}
	if p.repository != nil {
		if !req.AllowRepository {
			return SkipNeedsRepositoryConsent, p.repository
		}
		if (p.repository.Key != nil || len(p.repository.Files) > 0) &&
			!host.rootAvailable(req.Interactive) {
			return SkipNeedsRoot, p.repository
		}
	}
	steps := p.steps
	if r := p.repository; r != nil {
		steps = append(append([]Step{}, r.Steps...), p.steps...)
	}
	return stepReason(steps, req, host), p.repository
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
