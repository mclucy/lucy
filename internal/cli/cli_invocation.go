package cli

import (
	"github.com/mclucy/lucy/log"
	"github.com/mclucy/lucy/script"
	"github.com/mclucy/lucy/terminal/style"
)

// Invocation is the state of one `lucy` run that every command shares:
// where the run operates, which diagnostics it may write, and how it may
// present results. It carries no services and no ambient lookups; commands
// receive the services they use as explicit constructor parameters.
//
// Directory is resolved before actions run. Theme, Stdout, Stderr, and
// Interactive depend on parsed persistent flags, so the root wiring fills
// them before the action executes.
type Invocation struct {
	// Directory is the absolute directory the command operates on. Server
	// selection resolves it; handlers never read or change the process
	// working directory.
	Directory string
	// Logger receives diagnostics for this run. A nil Logger deliberately
	// records nothing.
	Logger *log.Logger
	Theme  style.Theme
	Stdout style.Terminal
	Stderr style.Terminal
	// Interactive reports whether prompts and animated output are allowed.
	Interactive bool
	// ASCII selects plain-glyph output when styling is disabled.
	ASCII bool
	// TelemetryEnabled reports whether this invocation may record and upload
	// telemetry.
	TelemetryEnabled bool
	// ScriptPlan is the foreground launch to perform after cleanup. It stays
	// nil for dry runs.
	ScriptPlan *script.Plan
}

// NewInvocation prepares the per-run state for directory. Presentation
// fields stay at their no-color, pipe defaults until the root wiring
// configures them.
func NewInvocation(directory string, logger *log.Logger) *Invocation {
	return &Invocation{
		Directory:   directory,
		Logger:      logger,
		Theme:       style.New(false),
		Stdout:      style.Terminal{Width: 80, Height: 24},
		Stderr:      style.Terminal{Width: 80, Height: 24},
		Interactive: false,
	}
}
