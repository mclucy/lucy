package filetrack

import (
	"bufio"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/mclucy/lucy/cas"
	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/input"
	"github.com/mclucy/lucy/internal/fsutil"
	"github.com/mclucy/lucy/internal/workspacewrite"
)

const historyName = ".lucy/history/files.jsonl"

// History is read-only and includes events for paths that are no longer tracked.
func History(root, path string) ([]Event, error) {
	if err := noPending(root); err != nil {
		return nil, err
	}
	if path != "" {
		var err error
		if path, err = input.TrackedPath(path); err != nil {
			return nil, err
		}
	}
	events, err := readHistory(root, false)
	if err != nil {
		return nil, err
	}
	if path == "" {
		return events, nil
	}
	selected := make([]Event, 0)
	for _, event := range events {
		changes := changesFor(event, path)
		if len(changes) != 0 {
			event.Changes = changes
			selected = append(selected, event)
		}
	}
	return selected, nil
}

func changesFor(event Event, path string) []Change {
	var changes []Change
	for _, change := range event.Changes {
		if change.Path == path {
			changes = append(changes, change)
		}
	}
	return changes
}

func noPending(root string) error {
	if err := workspacewrite.SafePath(root, workspacewrite.JournalName); err != nil {
		return err
	}
	_, err := os.Stat(filepath.Join(root, workspacewrite.JournalName))
	switch {
	case err == nil:
		return fmt.Errorf("unfinished workspace transaction; run a mutating Lucy command to recover it")
	case errors.Is(err, os.ErrNotExist):
		return nil
	}
	return err
}

func readHistory(root string, repair bool) (events []Event, resultErr error) {
	if err := workspacewrite.SafePath(root, historyName); err != nil {
		return nil, err
	}
	historyPath := filepath.Join(root, historyName)
	// A non-regular entry, such as a FIFO, cannot be opened without risking a
	// blocking read. Report it as unusable so reclamation never treats it as
	// an empty reference set; completion translates the error into no
	// suggestions.
	info, err := os.Lstat(historyPath)
	if errors.Is(err, os.ErrNotExist) {
		return []Event{}, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", historyName)
	}
	flag := os.O_RDONLY
	if repair {
		flag = os.O_RDWR
	}
	file, err := os.OpenFile(historyPath, flag, 0)
	if errors.Is(err, os.ErrNotExist) {
		return []Event{}, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { resultErr = errors.Join(resultErr, file.Close()) }()
	if repair {
		if err := repairHistoryTail(file); err != nil {
			return nil, err
		}
	}
	return decodeHistory(file)
}

// repairHistory truncates an incomplete trailing line, so the history a
// capture takes next parses as whole events.
func repairHistory(root string) error {
	if err := workspacewrite.SafePath(root, historyName); err != nil {
		return err
	}
	file, err := os.OpenFile(filepath.Join(root, historyName), os.O_RDWR, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return errors.Join(repairHistoryTail(file), file.Close())
}

func repairHistoryTail(file *os.File) error {
	reader := bufio.NewReader(file)
	offset := int64(0)
	for {
		line, err := reader.ReadBytes('\n')
		if errors.Is(err, io.EOF) {
			if len(line) == 0 {
				return nil
			}
			if err := file.Truncate(offset); err != nil {
				return err
			}
			return fsutil.Barrier(file)
		}
		if err != nil {
			return err
		}
		offset += int64(len(line))
	}
}

// decodeHistory parses whole event lines. A trailing partial line is an
// error: the caller either repaired it or captured an image that holds it.
func decodeHistory(source io.Reader) (events []Event, err error) {
	reader := bufio.NewReader(source)
	events = make([]Event, 0)
	identities := map[string]bool{}
	offset := int64(0)
	for {
		line, err := reader.ReadBytes('\n')
		if errors.Is(err, io.EOF) {
			if len(line) != 0 {
				return nil, fmt.Errorf("incomplete file history tail; run a mutating file command to recover it")
			}
			return events, nil
		}
		if err != nil {
			return nil, err
		}
		var event Event
		if err := json.Unmarshal(line, &event); err != nil {
			return nil, fmt.Errorf("corrupt file history at byte %d: %w", offset, err)
		}
		if identities[event.ID] {
			return nil, fmt.Errorf("duplicate file history identity at byte %d", offset)
		}
		identities[event.ID] = true
		if err := validateEvent(events, event); err != nil {
			return nil, fmt.Errorf("invalid file history at byte %d: %w", offset, err)
		}
		events = append(events, event)
		offset += int64(len(line))
	}
}

// decodeHistoryImage decodes the events a captured history image holds, so the
// new sequence and the append precondition describe the same history.
func decodeHistoryImage(
	store *cas.Store,
	image workspacewrite.Image,
) (events []Event, resultErr error) {
	if _, present := image.(workspacewrite.Present); !present {
		return []Event{}, nil
	}
	reader, err := imageReader(store, image)
	if err != nil {
		return nil, err
	}
	defer func() { resultErr = errors.Join(resultErr, reader.Close()) }()
	return decodeHistory(reader)
}

func validateEvent(previous []Event, event Event) error {
	if _, zone := event.Time.Zone(); event.Sequence != uint64(len(previous)+1) ||
		event.ID == "" || event.Time.IsZero() || zone != 0 || len(event.Changes) == 0 {
		return fmt.Errorf("invalid event identity")
	}
	switch event.Operation {
	case Track, Untrack, Update, Recover, Revert, Lock, Unlock:
	default:
		return fmt.Errorf("unknown operation")
	}
	paths := make(map[string]bool, len(event.Changes))
	for _, change := range event.Changes {
		if err := validateChange(previous, event, change, paths); err != nil {
			return err
		}
	}
	return nil
}

func validateChange(previous []Event, event Event, change Change, paths map[string]bool) error {
	path, err := input.TrackedPath(change.Path)
	if err != nil || path != change.Path || paths[path] ||
		change.Parent >= event.Sequence || change.Revision > event.Sequence ||
		(change.Mode|change.BackupMode)&^uint32(0o777) != 0 {
		return fmt.Errorf("invalid change for %s", change.Path)
	}
	paths[path] = true
	for _, declaration := range []*document.TrackedFile{change.Before, change.After} {
		if declaration == nil {
			continue
		}
		normalized := []document.TrackedFile{*declaration}
		if err := document.NormalizeTrackedFiles(normalized); err != nil ||
			normalized[0] != *declaration || declaration.Path != path {
			return fmt.Errorf("invalid declaration for %s", path)
		}
	}
	if change.BackupHash != "" {
		if _, err := cas.ParseDigest(change.BackupHash); err != nil {
			return fmt.Errorf("invalid working backup for %s", path)
		}
	}
	if change.Accepted {
		if !acceptedOperation(event.Operation) || change.After == nil ||
			change.After.Hash() == "" || change.Revision != event.Sequence {
			return fmt.Errorf("invalid accepted revision for %s", path)
		}
		if change.Parent != 0 {
			if _, ok := revisionAt(previous, path, change.Parent); !ok {
				return fmt.Errorf("missing parent revision for %s", path)
			}
		}
		return nil
	}
	if change.Revision != 0 {
		revision, ok := revisionAt(previous, path, change.Revision)
		if !ok || (change.After != nil && change.After.Hash() != revision.hash) {
			return fmt.Errorf("missing active revision for %s", path)
		}
	}
	return nil
}

func acceptedOperation(operation Operation) bool {
	switch operation {
	case Track, Update, Lock:
		return true
	case Untrack, Recover, Revert, Unlock:
		return false
	}
	return false
}

type acceptedRevision struct {
	sequence uint64
	parent   uint64
	hash     string
	mode     os.FileMode
}

func revisionAt(events []Event, path string, sequence uint64) (acceptedRevision, bool) {
	if sequence == 0 || sequence > uint64(len(events)) {
		return acceptedRevision{}, false
	}
	for _, change := range events[sequence-1].Changes {
		if change.Path == path && change.Accepted && change.After != nil {
			return acceptedRevision{
				sequence: sequence,
				parent:   change.Parent,
				hash:     change.After.Hash(),
				mode:     os.FileMode(change.Mode),
			}, true
		}
	}
	return acceptedRevision{}, false
}

func currentRevision(events []Event, path, hash string) acceptedRevision {
	for i := len(events) - 1; i >= 0; i-- {
		for _, change := range events[i].Changes {
			if change.Path != path || change.Revision == 0 {
				continue
			}
			revision, ok := revisionAt(events, path, change.Revision)
			if ok && revision.hash == hash {
				return revision
			}
			return acceptedRevision{}
		}
	}
	return acceptedRevision{}
}

func revertRevision(events []Event, path, acceptedHash string, target RevertTarget) (acceptedRevision, error) {
	switch value := target.(type) {
	case Revision:
		if revision, ok := revisionAt(events, path, value.Sequence); ok {
			return revision, nil
		}
		return acceptedRevision{}, fmt.Errorf("accepted revision %d is not available for %s", value.Sequence, path)
	case RevertHash:
		hash := value.Digest.String()
		for i := len(events) - 1; i >= 0; i-- {
			if revision, ok := revisionAt(events, path, uint64(i+1)); ok && revision.hash == hash {
				return revision, nil
			}
		}
		return acceptedRevision{}, fmt.Errorf("accepted revision %s is not available for %s", hash, path)
	case Previous:
	default:
		return acceptedRevision{}, fmt.Errorf("unsupported revert target %T", target)
	}
	current := currentRevision(events, path, acceptedHash)
	if previous, ok := revisionAt(events, path, current.parent); ok {
		return previous, nil
	}
	return acceptedRevision{}, fmt.Errorf("no previous accepted revision for %s", path)
}
