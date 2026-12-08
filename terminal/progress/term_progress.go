// Package progress presents command progress on stderr.
//
// A renderer is safe for concurrent use. Long phases announce themselves with
// PhaseStarted and PhaseDone, transient work with Status and Download, and
// permanent findings with Println, which keeps them above the progress lines.
package progress

import (
	"io"
	"time"

	"github.com/mclucy/lucy/terminal/style"
)

// Options carries the presentation state a renderer needs. The caller owns
// every value: a renderer never reads process streams or global styles.
type Options struct {
	// Writer receives every permanent line.
	Writer io.Writer
	Theme  style.Theme
}

// Renderer presents one command's progress.
type Renderer interface {
	// PhaseStarted announces a long-running stage.
	PhaseStarted(text string)
	// PhaseDone ends the stage and prints text permanently. An empty text
	// ends the stage silently, so a phase whose outcome has no prose does
	// not leave a stale live area behind.
	PhaseDone(text string, elapsed time.Duration)
	// Status replaces the live status line. Non-interactive renderers print it
	// at most once per heartbeat interval.
	Status(text string)
	// Download reports byte progress for the artifact being transferred.
	Download(name string, read, total int64)
	// DownloadDone clears the artifact progress.
	DownloadDone()
	// Println writes permanent lines.
	Println(lines ...string)
	// LogWriter returns a writer whose complete lines appear in the progress
	// stream. A subprocess uses it to stream its output without owning the
	// terminal.
	LogWriter() io.Writer
	// Close stops the renderer. It is safe to call more than once. A renderer
	// emits a subprocess line still waiting for its newline before it stops.
	Close()
}

// New returns the renderer that suits options: append-only lines, or Discard
// when the command must keep stderr free of progress.
func New(options Options) Renderer {
	if options.Writer == nil {
		return Discard()
	}
	return newPlain(options.Writer, options.Theme)
}

// Discard drops every update. It suits machine-readable commands, which must
// keep stderr free of progress.
func Discard() Renderer { return discardRenderer{} }

type discardRenderer struct{}

func (discardRenderer) PhaseStarted(string)             {}
func (discardRenderer) PhaseDone(string, time.Duration) {}
func (discardRenderer) Status(string)                   {}
func (discardRenderer) Download(string, int64, int64)   {}
func (discardRenderer) DownloadDone()                   {}
func (discardRenderer) Println(...string)               {}
func (discardRenderer) LogWriter() io.Writer            { return io.Discard }
func (discardRenderer) Close()                          {}
