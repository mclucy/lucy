// Package importpack reads external server modpack sources into a staging tree.
package importpack

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"

	"github.com/mclucy/lucy/cache"
	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/internal/fsutil"
	"github.com/mclucy/lucy/server"
)

// Source describes the layout an import archive holds.
//
//sumtype:decl
type Source interface{ isSource() }

// Mrpack is a Modrinth modpack archive. The index supplies the downloads and
// the declared loader.
type Mrpack struct{ index *mrpackIndex }

// ServerTree is a server installation archived as-is.
type ServerTree struct{}

func (Mrpack) isSource()     {}
func (ServerTree) isSource() {}

// Result reports what Materialize wrote and what it intentionally skipped.
// ServerFiles counts the files written, Overrides those taken from override
// folders, and Bytes their total size. Skipped lists the source paths of
// client-only entries that were not written.
type Result struct {
	Source        Source
	Name          string
	VersionID     string
	Minecraft     string
	Product       server.Product
	CoreVersion   string
	ServerFiles   int
	SkippedClient int
	Overrides     int
	Bytes         int64
	Skipped       []string
	overridePaths map[string]struct{}
}

// RecordClientOnlyRemoval updates the counts after the caller removes files
// that had been materialized but cannot run on a dedicated server.
func (r *Result) RecordClientOnlyRemoval(paths []string) {
	r.SkippedClient += len(paths)
	r.ServerFiles -= len(paths)
	r.Skipped = append(r.Skipped, paths...)
	for _, path := range paths {
		if _, ok := r.overridePaths[path]; ok {
			r.Overrides--
			delete(r.overridePaths, path)
		}
	}
}

// Event reports one download fact.
//
//sumtype:decl
type Event interface{ isEvent() }

// FileStarted reports a file that begins transferring.
type FileStarted struct {
	Name string
	Size int64
}

// FileProgress reports bytes read for a file.
type FileProgress struct {
	Name  string
	Read  int64
	Total int64
}

// FileDone reports a verified, written file. FromCache is true when no bytes
// crossed the network.
type FileDone struct {
	Name      string
	FromCache bool
}

func (FileStarted) isEvent()  {}
func (FileProgress) isEvent() {}
func (FileDone) isEvent()     {}

// Progress receives download events; nil reports nothing. Materialize may
// transfer independent files at once, so events of different files interleave.
type Progress func(Event)

// Report sends event when a callback is set.
func (p Progress) Report(event Event) {
	if p != nil {
		p(event)
	}
}

// FormatError reports an archive whose contents are not a supported server
// source. Reason is user-facing and names the observed format.
type FormatError struct {
	Kind   Rejection
	Reason string
}

func (e *FormatError) Error() string {
	if kind := e.Kind.String(); kind != "" {
		return fmt.Sprintf("%s: %s", kind, e.Reason)
	}
	return e.Reason
}

// Materialize writes the server-side contents of path into dest. Unix file
// modes are sanitized; symlinks, devices, and paths escaping dest are
// rejected. network may be nil only when the source needs no downloads.
func Materialize(
	ctx context.Context,
	path, dest string,
	network *cache.Client,
	progress Progress,
) (*Result, error) {
	return materialize(ctx, path, dest, network, progress)
}

// Rejection names why an archive is not an importable server source.
type Rejection uint8

const (
	RejectionUnsupportedArchive Rejection = iota + 1
	RejectionClientPack
	RejectionLauncherInstance
	RejectionWorldOnly
	RejectionUnrecognizedSource
	RejectionInvalidModpack
)

var rejectionLabels = [...]string{
	"unsupported archive",
	"client pack",
	"launcher instance",
	"world-only archive",
	"unrecognized source",
	"invalid modpack",
}

// String returns the user-facing name of the rejection.
func (r Rejection) String() string {
	if r == 0 || int(r) > len(rejectionLabels) {
		return ""
	}
	return rejectionLabels[r-1]
}

// Fixed import limits. A source beyond one of them is rejected before any
// file past the limit is written.
const (
	// MaxSourceBytes is the largest archive an import accepts.
	MaxSourceBytes    int64 = 4 << 30
	maxExtractedBytes int64 = 8 << 30
	maxFileBytes      int64 = 2 << 30
	maxEntries              = 50000
	maxPathBytes            = 1024
	maxPathDepth            = 32
	maxMetadataBytes  int64 = 16 << 20
)

var (
	// ErrUnsafeEntry reports an archive path or entry type that could escape
	// the destination or create a link.
	ErrUnsafeEntry = errors.New("unsafe archive entry")
	// ErrLimitExceeded reports a source beyond a fixed import limit.
	ErrLimitExceeded = errors.New("import limit exceeded")
)

// Layers rank sources of the same destination path. A higher layer replaces a
// lower layer's file; within one layer a path may appear only once.
const (
	layerBase = iota
	layerOverrides
	layerServerOverrides
)

// item is one directory or file planned for the destination.
type item struct {
	rel      string
	dir      bool
	implicit bool
	mode     fs.FileMode
	size     int64
	layer    int
	ordinal  int
	download *mrpackFile
}

// layout is a validated, ordered plan ready for materialization.
type layout struct {
	result    Result
	items     []*item
	downloads int
}

func newLayout(items []*item, skipped []string) (*layout, error) {
	lay := &layout{items: items}
	lay.result.Skipped = skipped
	for _, it := range items {
		if it.dir {
			continue
		}
		if it.size > maxFileBytes {
			return nil, limitError(
				"%s is %d bytes, above the %d byte file limit",
				it.rel, it.size, maxFileBytes,
			)
		}
		lay.result.ServerFiles++
		lay.result.Bytes += it.size
		if it.layer != layerBase {
			lay.result.Overrides++
		}
		if it.download != nil {
			lay.downloads++
		}
	}
	if lay.result.Bytes > maxExtractedBytes {
		return nil, limitError(
			"server files total %d bytes, above the %d byte limit",
			lay.result.Bytes, maxExtractedBytes,
		)
	}
	lay.result.SkippedClient = len(skipped)
	return lay, nil
}

// pathTable holds every planned destination path, keyed by its case-folded
// form, so case-only collisions and file/directory conflicts are caught.
type pathTable struct {
	byKey map[string]*item
}

func newPathTable() *pathTable {
	return &pathTable{byKey: map[string]*item{}}
}

// add places it in the table, reporting superseded when a higher layer already
// holds a file at the same path.
func (t *pathTable) add(it *item) (bool, error) {
	if err := checkDestPath(it.rel); err != nil {
		return false, err
	}
	parts := strings.Split(it.rel, "/")
	for i := 1; i < len(parts); i++ {
		if err := t.addAncestor(strings.Join(parts[:i], "/"), it.layer); err != nil {
			return false, err
		}
	}
	key := strings.ToLower(it.rel)
	existing, ok := t.byKey[key]
	if !ok {
		t.byKey[key] = it
		return false, nil
	}
	if existing.rel != it.rel {
		return false, collision(it.rel, existing.rel)
	}
	switch {
	case existing.dir && it.dir:
		if existing.implicit {
			t.byKey[key] = it
		}
		return false, nil
	case !existing.dir && !it.dir && existing.layer > it.layer:
		return true, nil
	case !existing.dir && !it.dir:
		return false, fmt.Errorf("%w: %q appears more than once", ErrUnsafeEntry, it.rel)
	}
	return false, fmt.Errorf("%w: %q is both a file and a directory", ErrUnsafeEntry, it.rel)
}

func (t *pathTable) addAncestor(rel string, layer int) error {
	key := strings.ToLower(rel)
	existing, ok := t.byKey[key]
	if !ok {
		t.byKey[key] = &item{
			rel: rel, dir: true, implicit: true,
			mode: dirMode, layer: layer, ordinal: -1,
		}
		return nil
	}
	if existing.rel != rel {
		return collision(rel, existing.rel)
	}
	if !existing.dir {
		return fmt.Errorf("%w: %q is both a file and a directory", ErrUnsafeEntry, rel)
	}
	return nil
}

// items returns the explicit directories and files in path order. Parent
// directories that no entry names explicitly are created on demand.
func (t *pathTable) items() []*item {
	out := make([]*item, 0, len(t.byKey))
	for _, it := range t.byKey {
		if !it.implicit {
			out = append(out, it)
		}
	}
	slices.SortFunc(out, func(a, b *item) int { return strings.Compare(a.rel, b.rel) })
	return out
}

func collision(rel, other string) error {
	return fmt.Errorf("%w: %q collides with %q", ErrUnsafeEntry, rel, other)
}

// checkDestPath validates the reserved and confined form of a normalized,
// slash-separated destination path.
func checkDestPath(rel string) error {
	first, _, _ := strings.Cut(rel, "/")
	if strings.EqualFold(first, fsutil.WorkspaceMarker) {
		return fmt.Errorf("%w: %q targets reserved workspace metadata", ErrUnsafeEntry, rel)
	}
	if strings.EqualFold(first, document.ManifestFilename) ||
		strings.EqualFold(first, document.LockFilename) {
		return fmt.Errorf(
			"%w: %q is a Lucy workspace document; import the tree without it",
			ErrUnsafeEntry,
			rel,
		)
	}
	if err := document.SafeRelativePath(filepath.FromSlash(rel)); err != nil {
		return fmt.Errorf("%w: %v", ErrUnsafeEntry, err)
	}
	return nil
}

func parentRel(rel string) string {
	if i := strings.LastIndex(rel, "/"); i >= 0 {
		return rel[:i]
	}
	return ""
}

func newFormatError(kind Rejection, reason string, args ...any) *FormatError {
	return &FormatError{Kind: kind, Reason: fmt.Sprintf(reason, args...)}
}

func limitError(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrLimitExceeded, fmt.Sprintf(format, args...))
}
