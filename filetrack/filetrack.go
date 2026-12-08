package filetrack

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/mclucy/lucy/bootstrap"
	"github.com/mclucy/lucy/cas"
	documentpkg "github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/input"
	"github.com/mclucy/lucy/internal/workspaceguard"
	"github.com/mclucy/lucy/internal/workspacewrite"
	"github.com/mclucy/lucy/log"
	"github.com/mclucy/lucy/receipt"
)

// Service executes file tracking with an explicit HTTP client and diagnostic
// logger. The client is used only for declared recovery sources; tracking,
// storage, and transaction safety stay local.
type Service struct {
	client *http.Client
	logger *log.Logger
}

// NewService constructs a file tracking service. client performs recovery
// downloads; logger records reclamation and recovery diagnostics.
func NewService(client *http.Client, logger *log.Logger) *Service {
	return &Service{client: client, logger: logger}
}

// Run prepares every selected file before making any accepted-state change.
func (s *Service) Run(ctx context.Context, root string, request Request) (result Result, resultErr error) {
	request = requestValue(request)
	if err := validateRequest(request); err != nil {
		return result, err
	}
	operation := request.operation()
	result.Event.Operation = operation
	root, err := filepath.Abs(root)
	if err != nil {
		return result, err
	}
	lock, err := workspacewrite.Lock(root, s.logger)
	if err != nil {
		return result, err
	}
	defer func() { resultErr = errors.Join(resultErr, lock.Close()) }()
	if err := RecoverLocked(root, s.logger); err != nil {
		return result, err
	}
	files, err := os.OpenRoot(root)
	if err != nil {
		return result, err
	}
	defer func() { resultErr = errors.Join(resultErr, files.Close()) }()
	store, err := cas.New(filepath.Join(root, ".lucy"))
	if err != nil {
		return result, err
	}
	defer func() { resultErr = errors.Join(resultErr, store.Close()) }()
	if err := store.Cleanup(); err != nil {
		return result, err
	}
	if err := repairHistory(root); err != nil {
		return result, err
	}
	beforeManifest, err := capture(root, files, store, documentpkg.ManifestFilename)
	if err != nil {
		return result, err
	}
	if _, present := beforeManifest.(workspacewrite.Present); !present {
		return result, fmt.Errorf(
			"no %s in this workspace; run lucy init first",
			documentpkg.ManifestFilename,
		)
	}
	beforeLock, err := capture(root, files, store, documentpkg.LockFilename)
	if err != nil {
		return result, err
	}
	reader, err := imageReader(store, beforeManifest)
	if err != nil {
		return result, err
	}
	existingManifest, readErr := io.ReadAll(reader)
	closeErr := reader.Close()
	if err := errors.Join(readErr, closeErr); err != nil {
		return result, err
	}
	document, err := documentpkg.DecodeManifest(bytes.NewReader(existingManifest))
	if err != nil {
		return result, err
	}
	own := make(map[cas.Digest]struct{})
	record := func(state workspacewrite.Image) {
		if digest, present := workspacewrite.ImageDigest(state); present {
			own[digest] = struct{}{}
		}
	}
	record(beforeManifest)
	record(beforeLock)
	defer func() {
		reclaimed, sweepErr := reclaimObjects(root, files, store, own)
		if sweepErr != nil {
			s.logger.Warn(sweepErr)
		}
		result.Reclaimed = reclaimed
		if reclaimed.Objects > 0 {
			s.logger.Info(
				"reclaimed unreferenced objects",
				"objects", reclaimed.Objects,
				"bytes", reclaimed.Bytes,
			)
		}
	}()
	if err := workspaceguard.CheckInactive(root, "changing tracked files"); err != nil {
		return result, err
	}
	var locked *documentpkg.Lock
	currentLock := false
	var existingLock []byte
	if _, present := beforeLock.(workspacewrite.Present); present {
		reader, err := imageReader(store, beforeLock)
		if err != nil {
			return result, err
		}
		existingLock, readErr = io.ReadAll(reader)
		closeErr := reader.Close()
		if err := errors.Join(readErr, closeErr); err != nil {
			return result, err
		}
		locked, err = documentpkg.DecodeLock(bytes.NewReader(existingLock))
		if err != nil {
			return result, err
		}
		fingerprint, err := document.Fingerprint()
		if err != nil {
			return result, err
		}
		currentLock = locked.ManifestFingerprint == fingerprint
	}
	paths, err := expandRequest(files, document, request, &result)
	if err != nil {
		return result, err
	}
	selected, skipped, err := selectFiles(document.Files, request, paths)
	if err != nil {
		return result, err
	}
	result.Skipped = append(result.Skipped, skipped...)
	if len(selected) == 0 {
		return result, nil
	}
	beforeHistory, err := capture(root, files, store, historyName)
	if err != nil {
		return result, err
	}
	record(beforeHistory)
	events, err := decodeHistoryImage(store, beforeHistory)
	if err != nil {
		return result, err
	}
	event := Event{
		Sequence:  uint64(len(events) + 1),
		Time:      time.Now().UTC(),
		ID:        rand.Text(),
		Operation: operation,
		Changes:   make([]Change, 0, len(selected)),
	}
	journal := workspacewrite.Journal{Storage: workspacewrite.Objects{Root: ".lucy"}}
	nextFiles := slices.Clone(document.Files)
	for _, path := range selected {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		before, err := capture(root, files, store, path)
		if err != nil {
			return result, err
		}
		index := slices.IndexFunc(nextFiles, func(file documentpkg.TrackedFile) bool {
			return file.Path == path
		})
		var previous *documentpkg.TrackedFile
		if index >= 0 {
			previousCopy := nextFiles[index]
			previous = &previousCopy
		}
		change, after, err := prepare(
			ctx,
			s.client,
			store,
			events,
			event.Sequence,
			request,
			path,
			previous,
			before,
		)
		if err != nil {
			return result, err
		}
		event.Changes = append(event.Changes, change)
		appendReplacement(&journal, path, before, after)
		if change.After == nil {
			nextFiles = slices.Delete(nextFiles, index, index+1)
		} else if index >= 0 {
			nextFiles[index] = *change.After
		} else {
			nextFiles = append(nextFiles, *change.After)
		}
	}
	document.Files = nextFiles
	if err := document.Normalize(); err != nil {
		return result, err
	}
	if err := ValidateOwnership(root, document.Files, locked); err != nil {
		return result, err
	}
	raw, err := document.MergeBytes(existingManifest)
	if err != nil {
		return result, err
	}
	afterManifest, err := storeBytes(store, raw, os.FileMode(imageMode(beforeManifest)))
	if err != nil {
		return result, err
	}
	record(afterManifest)
	appendReplacement(
		&journal,
		documentpkg.ManifestFilename,
		beforeManifest,
		afterManifest,
	)
	if locked != nil {
		locked.Files = slices.Clone(document.Files)
		if currentLock {
			locked.ManifestFingerprint, err = document.Fingerprint()
			if err != nil {
				return result, err
			}
		}
		if err := locked.Validate(); err != nil {
			return result, err
		}
		raw, err := locked.MergeBytes(existingLock)
		if err != nil {
			return result, err
		}
		afterLock, err := storeBytes(store, raw, os.FileMode(imageMode(beforeLock)))
		if err != nil {
			return result, err
		}
		record(afterLock)
		appendReplacement(
			&journal,
			documentpkg.LockFilename,
			beforeLock,
			afterLock,
		)
	}
	data, err := marshalEvent(event)
	if err != nil {
		return result, err
	}
	journal.Entries = append(journal.Entries, workspacewrite.JournalEntry{
		Path:   historyName,
		Before: beforeHistory,
		Effect: workspacewrite.Append{Data: data},
	})
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if err := commit(root, files, store, &journal, s.logger); err != nil {
		return result, err
	}
	result.Event = event
	return result, nil
}

// validateRequest rejects a request that names no target, so an empty
// selection cannot report a completed transition.
func validateRequest(request Request) error {
	switch value := request.(type) {
	case TrackRequest:
		return requirePaths(value.Paths)
	case UntrackRequest:
		return requirePaths(value.Paths)
	case LockRequest:
		return requirePaths(value.Paths)
	case UnlockRequest:
		return requirePaths(value.Paths)
	case RevertRequest:
		if value.Path == "" {
			return fmt.Errorf("file operation requires a path")
		}
		return nil
	case UpdateRequest:
		return requireSelection(value.Selection)
	case RecoverRequest:
		return requireSelection(value.Selection)
	}
	return fmt.Errorf("unknown file operation")
}

func requirePaths(paths []string) error {
	if len(paths) == 0 {
		return fmt.Errorf("file operation requires a path")
	}
	return nil
}

func requireSelection(selection Selection) error {
	if paths, ok := selection.(Paths); ok && len(paths) > 0 {
		return nil
	}
	if _, ok := selection.(All); ok {
		return nil
	}
	return fmt.Errorf("file operation requires a path or all")
}

// requestValue replaces a pointer request with its value and unwraps the
// request fields that hold a pointer form, so every dispatch sees the same
// concrete types.
func requestValue(request Request) Request {
	switch value := request.(type) {
	case *TrackRequest:
		if value != nil {
			return withValues(*value)
		}
	case *UntrackRequest:
		if value != nil {
			return *value
		}
	case *UpdateRequest:
		if value != nil {
			return withValues(*value)
		}
	case *RecoverRequest:
		if value != nil {
			return withValues(*value)
		}
	case *RevertRequest:
		if value != nil {
			return withValues(*value)
		}
	case *LockRequest:
		if value != nil {
			return *value
		}
	case *UnlockRequest:
		if value != nil {
			return *value
		}
	case TrackRequest, UntrackRequest, UpdateRequest, RecoverRequest,
		RevertRequest, LockRequest, UnlockRequest:
	default:
	}
	return withValues(request)
}

// withValues unwraps the optional fields that a caller may pass as pointers.
// A nil pointer names the absent field, which each dispatch already handles.
func withValues(request Request) Request {
	switch value := request.(type) {
	case TrackRequest:
		value.Policy = policyValue(value.Policy)
		return value
	case UpdateRequest:
		value.Selection = selectionValue(value.Selection)
		return value
	case RecoverRequest:
		value.Selection = selectionValue(value.Selection)
		return value
	case RevertRequest:
		value.Target = targetValue(value.Target)
		return value
	case UntrackRequest, LockRequest, UnlockRequest:
	}
	return request
}

func policyValue(policy TrackPolicy) TrackPolicy {
	switch value := policy.(type) {
	case *TrackObserved:
		if value == nil {
			return nil
		}
		return *value
	case *TrackPresence:
		if value == nil {
			return nil
		}
		return *value
	case *TrackImmutable:
		if value == nil {
			return nil
		}
		return *value
	case *TrackRecoverable:
		if value == nil {
			return nil
		}
		return *value
	}
	return policy
}

func selectionValue(selection Selection) Selection {
	switch value := selection.(type) {
	case *All:
		if value == nil {
			return nil
		}
		return *value
	case *Paths:
		if value == nil {
			return nil
		}
		return *value
	}
	return selection
}

func targetValue(target RevertTarget) RevertTarget {
	switch value := target.(type) {
	case *Previous:
		if value == nil {
			return nil
		}
		return *value
	case *Revision:
		if value == nil {
			return nil
		}
		return *value
	case *RevertHash:
		if value == nil {
			return nil
		}
		return *value
	}
	return target
}

// expandRequest resolves the request selection against the workspace and
// returns the paths selectFiles checks.
func expandRequest(
	files *os.Root,
	document *documentpkg.Manifest,
	request Request,
	result *Result,
) ([]string, error) {
	switch req := request.(type) {
	case TrackRequest:
		return expandFilePaths(files, req.Paths, nil)
	case UntrackRequest:
		exact := make(map[string]struct{}, len(document.Files))
		for _, file := range document.Files {
			exact[file.Path] = struct{}{}
		}
		return expandFilePaths(files, req.Paths, exact)
	case UpdateRequest:
		switch selection := req.Selection.(type) {
		case All:
			return nil, nil
		case Paths:
			selected, skipped, err := expandDeclaredPaths(
				files,
				document.Files,
				selection,
				request,
			)
			result.Skipped = append(result.Skipped, skipped...)
			return selected, err
		}
	case RecoverRequest:
		switch selection := req.Selection.(type) {
		case All:
			return nil, nil
		case Paths:
			selected, skipped, err := expandDeclaredPaths(
				files,
				document.Files,
				selection,
				request,
			)
			result.Skipped = append(result.Skipped, skipped...)
			return selected, err
		}
	case LockRequest:
		selected, skipped, err := expandDeclaredPaths(
			files,
			document.Files,
			req.Paths,
			request,
		)
		result.Skipped = append(result.Skipped, skipped...)
		return selected, err
	case UnlockRequest:
		selected, skipped, err := expandDeclaredPaths(
			files,
			document.Files,
			req.Paths,
			request,
		)
		result.Skipped = append(result.Skipped, skipped...)
		return selected, err
	case RevertRequest:
		return []string{req.Path}, nil
	}
	return nil, nil
}

func selectFiles(
	files []documentpkg.TrackedFile,
	request Request,
	paths []string,
) ([]string, []string, error) {
	operation := request.operation()
	all := false
	fromSource := false
	switch req := request.(type) {
	case UpdateRequest:
		fromSource = req.FromSource
		switch req.Selection.(type) {
		case All:
			all = true
		case Paths:
		}
	case RecoverRequest:
		switch req.Selection.(type) {
		case All:
			all = true
		case Paths:
		}
	case TrackRequest, UntrackRequest, RevertRequest, LockRequest, UnlockRequest:
	}
	if all {
		return selectAllFiles(files, operation, fromSource)
	}
	declared := make(map[string]struct{}, len(files))
	for _, file := range files {
		declared[file.Path] = struct{}{}
	}
	selected := make([]string, 0, len(paths))
	skipped := make([]string, 0)
	seen := make(map[string]struct{}, len(paths))
	for _, raw := range paths {
		path, err := input.TrackedPath(raw)
		if err != nil {
			return nil, nil, err
		}
		if _, exists := seen[path]; exists {
			continue
		}
		seen[path] = struct{}{}
		_, tracked := declared[path]
		switch operation {
		case Track:
			if tracked {
				return nil, nil, fmt.Errorf(
					"file %s is already tracked; use update",
					path,
				)
			}
		case Untrack:
			if !tracked {
				skipped = append(skipped, path)
				continue
			}
		case Update, Recover, Revert, Lock, Unlock:
			if !tracked {
				return nil, nil, fmt.Errorf("file %s is not tracked", path)
			}
		}
		selected = append(selected, path)
	}
	return selected, skipped, nil
}

func selectAllFiles(
	files []documentpkg.TrackedFile,
	operation Operation,
	fromSource bool,
) ([]string, []string, error) {
	selected := make([]string, 0, len(files))
	skipped := make([]string, 0)
	for _, file := range files {
		skip := false
		switch operation {
		case Update:
			skip = fromSource && file.RecoverURL() == ""
		case Recover:
			skip = file.Hash() == ""
		case Track, Untrack, Revert, Lock, Unlock:
		}
		if skip {
			skipped = append(skipped, file.Path)
			continue
		}
		selected = append(selected, file.Path)
	}
	return selected, skipped, nil
}

func prepare(
	ctx context.Context,
	client *http.Client,
	store *cas.Store,
	events []Event,
	sequence uint64,
	request Request,
	path string,
	previous *documentpkg.TrackedFile,
	before workspacewrite.Image,
) (Change, workspacewrite.Image, error) {
	change := Change{Path: path, Before: previous}
	after := before
	file := documentpkg.TrackedFile{Path: path}
	if previous != nil {
		file = *previous
		change.Revision = currentRevision(events, path, file.Hash()).sequence
	}
	if present, exists := before.(workspacewrite.Present); exists {
		change.BackupHash, change.BackupMode = present.Digest.String(), present.Mode
	}
	switch req := request.(type) {
	case TrackRequest:
		present, exists := before.(workspacewrite.Present)
		if !exists {
			return change, after, fmt.Errorf("cannot track missing file %s", path)
		}
		hash := present.Digest.String()
		switch policy := req.Policy.(type) {
		case nil, TrackObserved:
			file.Policy = documentpkg.Observed{Hash: hash}
		case TrackPresence:
			file.Policy = documentpkg.Observed{}
		case TrackImmutable:
			file.Policy = documentpkg.Immutable{Hash: hash}
		case TrackRecoverable:
			file.Policy = documentpkg.Recoverable{
				Hash:  hash,
				URL:   policy.URL,
				Drift: policy.Drift,
			}
		}
	case UntrackRequest:
		return change, after, nil
	case UpdateRequest:
		if req.FromSource {
			var err error
			after, err = sourceImage(ctx, client, store, file, true, false)
			if err != nil {
				return change, after, err
			}
			if present, exists := before.(workspacewrite.Present); exists {
				after = imageWithMode(after, present.Mode)
			}
		} else if _, exists := before.(workspacewrite.Present); !exists {
			return change, after, fmt.Errorf("cannot accept missing file %s", path)
		}
		file.AcceptHash(imageHash(after))
	case RecoverRequest:
		if file.Hash() == "" {
			return change, after, fmt.Errorf("file %s has no accepted hash to recover", path)
		}
		var err error
		after, err = sourceImage(ctx, client, store, file, false, false)
		if err != nil {
			return change, after, err
		}
		if revision := currentRevision(events, path, file.Hash()); revision.mode != 0 {
			after = imageWithMode(after, uint32(revision.mode.Perm()))
		} else if present, exists := before.(workspacewrite.Present); exists {
			after = imageWithMode(after, present.Mode)
		}
	case RevertRequest:
		if file.Hash() == "" {
			return change, after, fmt.Errorf("file %s has no accepted revision", path)
		}
		revision, err := revertRevision(
			events,
			path,
			file.Hash(),
			req.Target,
		)
		if err != nil {
			return change, after, err
		}
		if err := verifyObject(store, revision.hash); err != nil {
			return change, after, fmt.Errorf(
				"historical backup unavailable for %s: %w",
				path, err,
			)
		}
		file.AcceptHash(revision.hash)
		mode := uint32(revision.mode.Perm())
		if mode == 0 {
			mode = workspacewrite.EffectiveInstallMode(0o600)
		}
		restored, err := imageFromHash(revision.hash, mode)
		if err != nil {
			return change, after, err
		}
		after = restored
		change.Revision = revision.sequence
	case LockRequest:
		present, exists := before.(workspacewrite.Present)
		if !exists {
			return change, after, fmt.Errorf("cannot lock missing file %s", path)
		}
		file.LockDigest(present.Digest.String())
	case UnlockRequest:
		file.UnlockDigest()
	}
	change.After = &file
	switch request.operation() {
	case Track, Update, Lock:
		if file.Hash() != "" {
			change.Parent = change.Revision
			change.Revision = sequence
			change.Accepted = true
			change.Mode = imageMode(after)
		}
	case Untrack, Recover, Revert, Unlock:
	}
	return change, after, nil
}

func verifyObject(store *cas.Store, hash string) (resultErr error) {
	digest, err := cas.ParseDigest(hash)
	if err != nil {
		return err
	}
	reader, err := store.Open(digest)
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, reader.Close()) }()
	_, err = io.Copy(io.Discard, reader)
	return err
}

// recoveryTimeout bounds one recovery download end to end, so a source that
// accepts the connection and stops responding cannot hold up an installation.
const recoveryTimeout = 5 * time.Minute

// maxRecoveryBytes bounds one recovery download. Tracked files are working
// files, so a longer stream is a misconfigured or hostile source.
const maxRecoveryBytes = 64 << 20

// cappedReader fails a stream that exceeds its byte budget. Truncating instead
// would store short content, which commits as an object when no accepted digest
// pins the contents.
type cappedReader struct {
	reader io.Reader
	left   int64
}

func (c *cappedReader) Read(p []byte) (int, error) {
	n, err := c.reader.Read(p)
	c.left -= int64(n)
	if c.left < 0 {
		return n, fmt.Errorf("stream exceeds %d bytes", maxRecoveryBytes)
	}
	return n, err
}

func sourceImage(
	ctx context.Context,
	client *http.Client,
	store *cas.Store,
	file documentpkg.TrackedFile,
	update, offline bool,
) (result workspacewrite.Image, resultErr error) {
	result = workspacewrite.Absent{}
	if !update {
		if hash := file.Hash(); verifyObject(store, hash) == nil {
			image, err := imageFromHash(hash, workspacewrite.EffectiveInstallMode(0o600))
			if err != nil {
				return result, err
			}
			return image, nil
		}
	}
	url := file.RecoverURL()
	if offline || url == "" {
		return result, fmt.Errorf(
			"no verified local backup or recovery source for %s",
			file.Path,
		)
	}
	if client == nil {
		return result, fmt.Errorf(
			"recovery source for %s requires an HTTP client",
			file.Path,
		)
	}
	ctx, cancel := context.WithTimeout(ctx, recoveryTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return result, err
	}
	response, err := client.Do(request)
	if err != nil {
		return result, fmt.Errorf(
			"fetch recovery source for %s: %w",
			file.Path, err,
		)
	}
	defer func() { resultErr = errors.Join(resultErr, response.Body.Close()) }()
	if response.StatusCode != http.StatusOK {
		return result, fmt.Errorf(
			"recovery source for %s returned HTTP %d",
			file.Path, response.StatusCode,
		)
	}
	if response.ContentLength > maxRecoveryBytes {
		return result, fmt.Errorf(
			"recovery source for %s declares %d bytes, over the %d byte limit",
			file.Path,
			response.ContentLength,
			maxRecoveryBytes,
		)
	}
	var expected *cas.Digest
	if !update {
		digest, err := cas.ParseDigest(file.Hash())
		if err != nil {
			return result, err
		}
		expected = &digest
	}
	object, err := store.Put(
		&cappedReader{reader: response.Body, left: maxRecoveryBytes},
		expected,
	)
	if err != nil {
		return result, fmt.Errorf(
			"invalid recovery contents for %s: %w",
			file.Path, err,
		)
	}
	return workspacewrite.Present{Digest: object.Digest, Mode: workspacewrite.EffectiveInstallMode(0o600)}, nil
}

// ValidateOwnership includes generated outputs retained by the runtime receipt.
func ValidateOwnership(
	root string,
	files []documentpkg.TrackedFile,
	locked *documentpkg.Lock,
) error {
	if len(files) == 0 {
		return nil
	}
	outputs := []string{}
	add := func(directory, name string) {
		outputs = append(outputs, strings.ToLower(filepath.ToSlash(filepath.Join(directory, name))))
	}
	if err := workspacewrite.SafePath(root, receipt.Filename); err != nil {
		return err
	}
	recorded, err := receipt.Read(root)
	if err == nil {
		for _, entry := range recorded.Entries {
			add(".", entry.Path)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if locked != nil {
		server := locked.Server
		paths, err := bootstrap.Outputs(server)
		if err != nil {
			return err
		}
		for _, name := range paths {
			add(server.Directory, name)
		}
		if locked.MCDR != nil {
			add(locked.MCDR.Directory, "run-mcdr.sh")
		}
		for index := range locked.Packages {
			pkg := &locked.Packages[index]
			if !pkg.Enabled() {
				continue
			}
			destination, err := locked.PackageDestination(pkg)
			if err != nil {
				return err
			}
			add(".", destination)
		}
	}
	for _, file := range files {
		path := strings.ToLower(file.Path)
		for _, output := range outputs {
			if path == output || strings.HasPrefix(path, output+"/") ||
				strings.HasPrefix(output, path+"/") {
				return fmt.Errorf(
					"tracked file %s collides with managed runtime output %s",
					file.Path, output,
				)
			}
		}
	}
	return nil
}
