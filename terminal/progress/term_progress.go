// Package progress presents command progress on stderr.
//
// A renderer is safe for concurrent use. Long phases announce themselves with
// PhaseStarted and PhaseDone, transient work with Status and Download, and
// permanent findings with Println, which keeps them above the progress lines.
package progress

import (
	"io"
	"strings"
	"sync"
	"time"

	"github.com/mclucy/lucy/terminal/style"
)

const (
	heartbeat = 10 * time.Second
	// statusRepeat bounds how often an unchanged status line repeats. A long
	// phase without counter updates still shows elapsed progress, but a silent
	// minute does not flood an append-only log.
	statusRepeat = 30 * time.Second
)

// Mode selects whether a renderer prints.
type Mode uint8

const (
	// Plain writes append-only lines for people and pipes alike.
	Plain Mode = iota
	// Off drops every update for machine-readable commands.
	Off
)

// Options carries the presentation state a renderer needs. The caller owns
// every value: a renderer never reads process streams or global styles.
type Options struct {
	// Writer receives every permanent line. Off ignores it.
	Writer io.Writer
	Theme  style.Theme
	Mode   Mode
}

// Renderer presents one command's progress.
type Renderer struct {
	out   io.Writer
	theme style.Theme
	off   bool

	mu         sync.Mutex
	phase      string
	phaseStart time.Time
	status     string
	lastStatus string
	lastPrint  time.Time
	logPending string
	closed     bool
	stop       chan struct{}
	done       chan struct{}
}

// New starts a renderer in the requested mode.
func New(options Options) *Renderer {
	renderer := &Renderer{out: options.Writer, theme: options.Theme}
	if options.Mode == Off || renderer.out == nil {
		renderer.off = true
		renderer.out = io.Discard
		return renderer
	}
	renderer.stop = make(chan struct{})
	renderer.done = make(chan struct{})
	go renderer.heartbeat()
	return renderer
}

func (r *Renderer) heartbeat() {
	defer close(r.done)
	ticker := time.NewTicker(heartbeat)
	defer ticker.Stop()
	for {
		select {
		case <-r.stop:
			return
		case <-ticker.C:
			r.mu.Lock()
			if r.closed || r.phase == "" {
				r.mu.Unlock()
				continue
			}
			now := time.Now()
			// A status that changed prints at the next heartbeat. An unchanged
			// one repeats only after statusRepeat, which still advances elapsed
			// time for a silent phase.
			if r.status == r.lastStatus && now.Sub(r.lastPrint) < statusRepeat {
				r.mu.Unlock()
				continue
			}
			r.lastStatus = r.status
			r.lastPrint = now
			// The line is written while the state lock is held: PhaseDone
			// clears the phase under the same lock and prints the completion
			// under it, so a heartbeat can never land after its phase ended.
			line := "  " + r.phase + r.elapsedSuffix(now)
			if r.status != "" {
				line = "  " + r.phase + ": " + r.status + r.elapsedSuffix(now)
			}
			r.writeLineLocked(line)
			r.mu.Unlock()
		}
	}
}

func (r *Renderer) elapsedSuffix(now time.Time) string {
	if r.phaseStart.IsZero() {
		return ""
	}
	return r.theme.Muted(" (" + formatElapsed(now.Sub(r.phaseStart)) + ")")
}

// PhaseStarted announces a long-running stage.
func (r *Renderer) PhaseStarted(text string) {
	if r.off {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return
	}
	r.phase = text
	r.phaseStart = time.Now()
	r.status = ""
	r.lastStatus = ""
	r.lastPrint = r.phaseStart
	if text != "" {
		r.writeLineLocked(phaseStartLine(text, r.theme))
	}
}

// PhaseDone ends the stage and prints text permanently. An empty text ends the
// stage silently, so a phase whose outcome has no prose does not leave a stale
// line behind.
func (r *Renderer) PhaseDone(text string, elapsed time.Duration) {
	if r.off {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return
	}
	r.phase = ""
	r.phaseStart = time.Time{}
	r.status = ""
	r.lastStatus = ""
	if text != "" {
		r.writeLineLocked(phaseLine(text, elapsed, r.theme))
	}
}

// Status replaces the live status line. Plain output prints it at most once
// per heartbeat interval.
func (r *Renderer) Status(text string) {
	if r.off {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return
	}
	r.status = text
}

// Download reports byte progress for the artifact being transferred.
func (r *Renderer) Download(string, int64, int64) {}

// DownloadDone clears the artifact progress.
func (r *Renderer) DownloadDone() {}

// Println writes permanent lines.
func (r *Renderer) Println(lines ...string) {
	if r.off {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return
	}
	for _, line := range lines {
		r.writeLineLocked(line)
	}
}

// LogWriter returns a writer whose complete lines appear in the progress
// stream. A subprocess uses it to stream its output without owning the
// terminal.
func (r *Renderer) LogWriter() io.Writer {
	if r.off {
		return io.Discard
	}
	return rendererLogWriter{r}
}

// Close stops the renderer. It is safe to call more than once.
func (r *Renderer) Close() {
	if r.off {
		return
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return
	}
	r.closed = true
	if r.logPending != "" {
		r.writeLogLineLocked(r.logPending)
		r.logPending = ""
	}
	r.mu.Unlock()
	close(r.stop)
	<-r.done
}

func (r *Renderer) writeLineLocked(line string) {
	if line == "" {
		_, _ = io.WriteString(r.out, "\n")
		return
	}
	_, _ = io.WriteString(r.out, line+"\n")
}

type rendererLogWriter struct{ renderer *Renderer }

// maxLogPending bounds the fragment of a line a writer retains before emitting
// it. A child that writes a long line, or progress without newlines, is split
// instead of growing the buffer without limit.
const maxLogPending = 64 << 10

func (w rendererLogWriter) Write(data []byte) (int, error) {
	w.renderer.mu.Lock()
	defer w.renderer.mu.Unlock()
	if w.renderer.closed {
		return io.Discard.Write(data)
	}
	w.renderer.logPending += string(data)
	for {
		line, rest, complete := strings.Cut(w.renderer.logPending, "\n")
		if !complete {
			break
		}
		w.renderer.writeLogLineLocked(line)
		w.renderer.logPending = rest
	}
	for len(w.renderer.logPending) > maxLogPending {
		w.renderer.writeLogLineLocked(w.renderer.logPending[:maxLogPending] + " …")
		w.renderer.logPending = w.renderer.logPending[maxLogPending:]
	}
	return len(data), nil
}

func (r *Renderer) writeLogLineLocked(line string) {
	r.writeLineLocked(r.theme.Muted("  │ " + line))
}
