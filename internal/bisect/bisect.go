// Package bisect persists and advances a binary-search session over the
// enabled requirements of a manifest. It owns the session lock, state
// serialization, manifest transitions, installation sync, and recovery.
// Command wiring and rendering stay at the command boundary.
package bisect

import (
	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/internal/union"
	"github.com/mclucy/lucy/server"
)

// Mod is one manifest requirement the session toggles. Reference is the
// manifest's own "provider:project" key and Ecosystem is the ecosystem it is
// declared under; together they identify the entry unambiguously.
type Mod struct {
	Environment server.Environment `json:"environment"`
	Ecosystem   catalog.Ecosystem  `json:"ecosystem"`
	Reference   string             `json:"reference"`
	Version     string             `json:"version,omitempty"`
}

// Label renders the requirement reference with its recorded version.
func (m Mod) Label() string {
	if m.Version == "" {
		return m.Reference
	}
	return m.Reference + "@" + m.Version
}

// View is the search position a command reports.
type View struct {
	Total     int  `json:"total"`
	Left      int  `json:"left"`
	Right     int  `json:"right"`
	Midpoint  int  `json:"midpoint,omitempty"`
	Candidate *Mod `json:"candidate,omitempty"`
	Remaining int  `json:"remaining"`
}

// Target is the manifest state a pending transition intends to publish.
type Target struct {
	Digest     string `json:"digest"`
	Resolution string `json:"resolution"`
}

// Pending is the durable intent of a transition whose manifest write and
// installation sync have not both completed. Its variant names the command
// that must be rerun.
//
//sumtype:decl
type Pending interface {
	isPending()
	// Command names the bisect leaf that resumes the transition.
	Command() string
	target() Target
	setTarget(Target)
}

type (
	PendingStart struct{ Target }
	PendingGood  struct{ Target }
	PendingBad   struct{ Target }
	PendingReset struct{ Target }
)

func (*PendingStart) isPending() {}
func (*PendingGood) isPending()  {}
func (*PendingBad) isPending()   {}
func (*PendingReset) isPending() {}

func (*PendingStart) Command() string { return "start" }
func (*PendingGood) Command() string  { return "good" }
func (*PendingBad) Command() string   { return "bad" }
func (*PendingReset) Command() string { return "reset" }

func (p *PendingStart) target() Target          { return p.Target }
func (p *PendingStart) setTarget(target Target) { p.Target = target }
func (p *PendingGood) target() Target           { return p.Target }
func (p *PendingGood) setTarget(target Target)  { p.Target = target }
func (p *PendingBad) target() Target            { return p.Target }
func (p *PendingBad) setTarget(target Target)   { p.Target = target }
func (p *PendingReset) target() Target          { return p.Target }
func (p *PendingReset) setTarget(target Target) { p.Target = target }

var pendingVariants = union.New(
	union.Variant[Pending]{Kind: "start", Zero: (*PendingStart)(nil)},
	union.Variant[Pending]{Kind: "good", Zero: (*PendingGood)(nil)},
	union.Variant[Pending]{Kind: "bad", Zero: (*PendingBad)(nil)},
	union.Variant[Pending]{Kind: "reset", Zero: (*PendingReset)(nil)},
)

// Common is the persisted data every session variant shares. Original is the
// manifest as it stood before the first toggle and is retained until reset has
// restored and synced it, so an interrupted session never loses the manifest it
// must return to. Applied is the digest of the manifest the last successful
// transition left in the workspace.
type Common struct {
	Mods     []Mod              `json:"mods"`
	Original *document.Manifest `json:"original"`
	Applied  string             `json:"applied,omitempty"`
	Pending  Pending            `json:"pending"`
}

// Session is the persisted session. A session starts active and ends in
// exactly one terminal variant; reset removes the session.
//
//sumtype:decl
type Session interface {
	isSession()
	// View reports the search position this session exposes.
	View() View
}

// Active is a session still searching between Left and Right.
type Active struct {
	Common
	Left  int `json:"left"`
	Right int `json:"right"`
}

// Found is a session that identified Mod as the requirement to blame.
type Found struct {
	Common
	Left  int `json:"left"`
	Right int `json:"right"`
	Mod   Mod `json:"mod"`
}

// Exhausted is a session where every remaining requirement is good.
type Exhausted struct {
	Common
	Left  int `json:"left"`
	Right int `json:"right"`
}

func (*Active) isSession()    {}
func (*Found) isSession()     {}
func (*Exhausted) isSession() {}

// View reports the current search position.
func (s *Active) View() View {
	view := View{
		Total:     len(s.Mods),
		Left:      s.Left,
		Right:     s.Right,
		Remaining: s.Right - s.Left + 1,
		Midpoint:  s.midpoint(),
	}
	view.Candidate = &s.Mods[view.Midpoint]
	return view
}

// View reports the terminal position; no candidate remains.
func (s *Found) View() View {
	return View{Total: len(s.Mods), Left: s.Left, Right: s.Right}
}

// View reports the terminal position; no candidate remains.
func (s *Exhausted) View() View {
	return View{Total: len(s.Mods), Left: s.Left, Right: s.Right}
}

func (s *Active) midpoint() int { return (s.Left + s.Right) / 2 }

func sessionCommon(session Session) *Common {
	switch session := session.(type) {
	case *Active:
		return &session.Common
	case *Found:
		return &session.Common
	case *Exhausted:
		return &session.Common
	}
	return nil
}

var sessionVariants = union.New(
	union.Variant[Session]{Kind: "active", Zero: (*Active)(nil)},
	union.Variant[Session]{Kind: "found", Zero: (*Found)(nil)},
	union.Variant[Session]{Kind: "exhausted", Zero: (*Exhausted)(nil)},
)

// Outcome is the observable result of one session command. Message text and
// document rendering belong to the caller.
//
//sumtype:decl
type Outcome interface{ isOutcome() }

// StatusResult reports a stored session without changing it.
type StatusResult struct{ Session Session }

// TransitionResult reports a completed step that leaves the session active.
type TransitionResult struct {
	Session  *Active
	Marked   *Mod
	Enabled  int
	Disabled int
	Warnings []string
}

// ResolvedResult reports a completed step that ended the session.
type ResolvedResult struct {
	Session  Session
	Restored int
	Warnings []string
}

// ResetResult reports the restored manifest and the removed session.
type ResetResult struct {
	Restored int
	Warnings []string
}

// NoCandidates reports a start that found no enabled requirement.
type NoCandidates struct{}

func (StatusResult) isOutcome()     {}
func (TransitionResult) isOutcome() {}
func (ResolvedResult) isOutcome()   {}
func (ResetResult) isOutcome()      {}
func (NoCandidates) isOutcome()     {}
