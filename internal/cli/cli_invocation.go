package cli

import (
	"github.com/mclucy/lucy/internal/telemetry"
	"github.com/mclucy/lucy/log"
	"github.com/mclucy/lucy/terminal/pager"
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
	// Pager selects when long human documents go through the pager.
	Pager pager.Mode
	// Images selects or detects the graphics protocol for inline Markdown images.
	Images style.ImageProtocol
	// TelemetryEnabled permits projections of facts already observed by a command.
	TelemetryEnabled bool
	// TelemetryObservation accumulates bounded execution and observed workload
	// facts for this run when telemetry is enabled. A nil observation records
	// nothing.
	TelemetryObservation *TelemetryObservation
	// TelemetryContexts holds only explicitly projected, bounded observations.
	TelemetryContexts []telemetry.Context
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
		Pager:       pager.Auto,
	}
}
