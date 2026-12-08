// Package filetrack manages accepted workspace file revisions over independent CAS storage.
package filetrack

import (
	"time"

	"github.com/mclucy/lucy/cas"
	"github.com/mclucy/lucy/document"
)

// Operation names one accepted-state transition. It is the persisted event
// verb and the presentation key.
type Operation string

const (
	Track   Operation = "track"
	Untrack Operation = "untrack"
	Update  Operation = "update"
	Recover Operation = "recover"
	Revert  Operation = "revert"
	Lock    Operation = "lock"
	Unlock  Operation = "unlock"
)

// Request asks for one accepted-state transition.
//
//sumtype:decl
type Request interface {
	isRequest()
	operation() Operation
}

// TrackRequest starts tracking existing files under Policy.
type TrackRequest struct {
	Paths  []string
	Policy TrackPolicy
}

// UntrackRequest stops tracking files.
type UntrackRequest struct{ Paths []string }

// UpdateRequest accepts current or freshly fetched contents.
type UpdateRequest struct {
	Selection  Selection
	FromSource bool
}

// RecoverRequest restores the accepted contents of declared files.
type RecoverRequest struct{ Selection Selection }

// RevertRequest restores and accepts a historical revision.
type RevertRequest struct {
	Path   string
	Target RevertTarget
}

// LockRequest accepts current contents and marks the files immutable.
type LockRequest struct{ Paths []string }

// UnlockRequest stops warning about changes to the files.
type UnlockRequest struct{ Paths []string }

func (TrackRequest) isRequest()   {}
func (UntrackRequest) isRequest() {}
func (UpdateRequest) isRequest()  {}
func (RecoverRequest) isRequest() {}
func (RevertRequest) isRequest()  {}
func (LockRequest) isRequest()    {}
func (UnlockRequest) isRequest()  {}

func (TrackRequest) operation() Operation   { return Track }
func (UntrackRequest) operation() Operation { return Untrack }
func (UpdateRequest) operation() Operation  { return Update }
func (RecoverRequest) operation() Operation { return Recover }
func (RevertRequest) operation() Operation  { return Revert }
func (LockRequest) operation() Operation    { return Lock }
func (UnlockRequest) operation() Operation  { return Unlock }

// Selection chooses declared files by path or wholesale.
//
//sumtype:decl
type Selection interface{ isSelection() }

// Paths selects files by literal path or pattern.
type Paths []string

// All selects every applicable declared file.
type All struct{}

func (Paths) isSelection() {}
func (All) isSelection()   {}

// TrackPolicy decides what a newly tracked file accepts.
//
//sumtype:decl
type TrackPolicy interface{ isTrackPolicy() }

// TrackObserved accepts current contents and warns on later drift.
type TrackObserved struct{}

// TrackPresence records no digest: the file is tracked by path alone.
type TrackPresence struct{}

// TrackImmutable requires the accepted contents to keep matching.
type TrackImmutable struct{}

// TrackRecoverable names a source for restoring accepted contents.
type TrackRecoverable struct {
	URL   string
	Drift document.DriftPolicy
}

func (TrackObserved) isTrackPolicy()    {}
func (TrackPresence) isTrackPolicy()    {}
func (TrackImmutable) isTrackPolicy()   {}
func (TrackRecoverable) isTrackPolicy() {}

// RevertTarget names the historical revision a revert restores.
//
//sumtype:decl
type RevertTarget interface{ isRevertTarget() }

// Previous restores the parent of the current accepted revision.
type Previous struct{}

// Revision restores an event sequence.
type Revision struct{ Sequence uint64 }

// RevertHash restores the newest revision with one digest.
type RevertHash struct{ Digest cas.Digest }

func (Previous) isRevertTarget()   {}
func (Revision) isRevertTarget()   {}
func (RevertHash) isRevertTarget() {}

// Change separates displaced bytes from accepted revision navigation.
type Change struct {
	Path       string                `json:"path"`
	Before     *document.TrackedFile `json:"before,omitempty"`
	After      *document.TrackedFile `json:"after,omitempty"`
	BackupHash string                `json:"backup_hash,omitempty"`
	BackupMode uint32                `json:"backup_mode,omitzero"`
	Revision   uint64                `json:"revision,omitzero"`
	Parent     uint64                `json:"parent,omitzero"`
	Accepted   bool                  `json:"accepted,omitzero"`
	Mode       uint32                `json:"mode,omitzero"`
}

// Event is the commit receipt for a transaction. Sequence order is independent of wall clocks.
type Event struct {
	Sequence  uint64    `json:"sequence"`
	Time      time.Time `json:"time"`
	ID        string    `json:"id"`
	Operation Operation `json:"operation"`
	Changes   []Change  `json:"changes"`
}

type Result struct {
	Event     Event     `json:"event"`
	Skipped   []string  `json:"skipped,omitempty"`
	Reclaimed Reclaimed `json:"reclaimed,omitzero"`
}

// Status contains live observations. It is never persisted in a manifest or lockfile.
type Status struct {
	Path       string `json:"path"`
	Immutable  bool   `json:"immutable,omitzero"`
	Hash       string `json:"hash,omitempty"`
	ActualHash string `json:"actual_hash,omitempty"`
	State      string `json:"state"`
	RecoverURL string `json:"recover_url,omitempty"`
	Error      string `json:"error,omitempty"`
}

// Diagnostic is an actionable best-effort installation finding.
type Diagnostic struct {
	Path    string `json:"path"`
	Message string `json:"message"`
}
