package bisect

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/filetrack"
	"github.com/mclucy/lucy/internal/fsutil"
	"github.com/mclucy/lucy/internal/workspacewrite"
	"github.com/mclucy/lucy/log"
	"github.com/mclucy/lucy/server"
)

const (
	stateFilename = "bisect.json"
	lockFilename  = "bisect.lock"
)

var (
	sessionMarshalers = json.WithMarshalers(json.JoinMarshalers(
		sessionVariants.Marshalers(),
		pendingVariants.Marshalers(),
	))
	sessionUnmarshalers = json.WithUnmarshalers(json.JoinUnmarshalers(
		sessionVariants.Unmarshalers(),
		pendingVariants.Unmarshalers(),
	))
)

func stateFilePath(workDir string) string {
	return filepath.Join(workDir, stateFilename)
}

func lockFilePath(workDir string) string {
	return filepath.Join(workDir, ".lucy", lockFilename)
}

// statePresent checks for a session without creating workspace state.
func statePresent(workDir string) (bool, error) {
	_, err := os.Stat(stateFilePath(workDir))
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, os.ErrNotExist):
		return false, nil
	}
	return false, fmt.Errorf("inspect bisect state: %w", err)
}

// requireWorkspace rejects a command before the lock creates .lucy in a
// directory that is not a bisect workspace. A start also needs a manifest to
// capture when no session exists yet, because Original would otherwise be
// missing.
func requireWorkspace(workDir string, start bool) error {
	present, err := statePresent(workDir)
	if err != nil {
		return err
	}
	if present {
		return nil
	}
	if !start {
		return fmt.Errorf("no bisect session found, run `lucy bisect start` first")
	}
	manifest := document.ManifestFile(workDir).Path()
	if _, err := os.Stat(manifest); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("read manifest: %w", err)
		}
		return fmt.Errorf("inspect manifest: %w", err)
	}
	return nil
}

// lockSession serializes every session transition across processes. It waits
// instead of failing so a concurrent command observes the previous command's
// committed state, and it stops waiting when the command context ends so a
// canceled command cannot later mutate the session. The workspace check runs
// before .lucy is created. The workspace writer lock stays separate because
// installation sync takes that lock itself.
func lockSession(
	ctx context.Context,
	workDir string,
	start bool,
) (*fsutil.FileLock, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := requireWorkspace(workDir, start); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	relative := filepath.Join(".lucy", lockFilename)
	if err := workspacewrite.SafePath(workDir, relative); err != nil {
		return nil, err
	}
	if err := fsutil.MkdirAllPrivate(filepath.Dir(lockFilePath(workDir))); err != nil {
		return nil, fmt.Errorf("create workspace state directory: %w", err)
	}
	if err := workspacewrite.SafePath(workDir, relative); err != nil {
		return nil, err
	}
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		lock, err := fsutil.TryLockFile(lockFilePath(workDir))
		if err == nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, errors.Join(ctxErr, lock.Close())
			}
			return lock, nil
		}
		if !errors.Is(err, fsutil.ErrLocked) {
			return nil, fmt.Errorf("lock bisect session: %w", err)
		}
		timer := time.NewTimer(50 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, fmt.Errorf("wait for bisect session lock: %w", ctx.Err())
		case <-timer.C:
		}
	}
}

// readState returns the session, or nil when this workspace has none. A
// corrupt state is an error rather than an empty session: replacing it would
// lose the manifest that reset must restore.
func readState(workDir string) (Session, error) {
	data, err := os.ReadFile(stateFilePath(workDir))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to read bisect state: %w", err)
	}
	var session Session
	if err := json.Unmarshal(data, &session, sessionUnmarshalers); err != nil {
		return nil, stateRecoveryError("failed to parse bisect state: %w", err)
	}
	if err := validateSession(session); err != nil {
		return nil, stateRecoveryError("%w", err)
	}
	return session, nil
}

// stateRecoveryError names the captured manifest as the manual recovery source.
func stateRecoveryError(format string, args ...any) error {
	return fmt.Errorf(
		format+"; the captured original, if present, remains in %s; extract its original value to restore lucy.yaml manually, then delete %s",
		append(args, stateFilename, stateFilename)...,
	)
}

// loadSession reads the session and reports an actionable error when the
// workspace has none.
func loadSession(workDir string) (Session, error) {
	session, err := readState(workDir)
	if err != nil {
		return nil, err
	}
	if session == nil {
		return nil, fmt.Errorf("no bisect session found, run `lucy bisect start` first")
	}
	return session, nil
}

func encodeState(session Session) ([]byte, error) {
	if err := validateSession(session); err != nil {
		return nil, err
	}
	data, err := json.Marshal(
		&session,
		jsontext.Multiline(true),
		jsontext.WithIndent("  "),
		sessionMarshalers,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to serialize bisect state: %w", err)
	}
	return data, nil
}

func writeState(workDir string, session Session) error {
	data, err := encodeState(session)
	if err != nil {
		return err
	}
	if err := fsutil.AtomicWrite(stateFilePath(workDir), data, 0o600); err != nil {
		return fmt.Errorf("failed to write bisect state: %w", err)
	}
	return nil
}

// createState publishes the first state of a session without replacing one
// that another process may have created since the caller checked.
func createState(workDir string, session Session) (resultErr error) {
	data, err := encodeState(session)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(workDir)
	if err != nil {
		return fmt.Errorf("open workspace: %w", err)
	}
	defer func() { resultErr = errors.Join(resultErr, root.Close()) }()
	if err := fsutil.WriteRoot(
		root,
		stateFilename,
		bytes.NewReader(data),
		fsutil.WriteOptions{Mode: 0o600},
	); err != nil {
		return fmt.Errorf("failed to create bisect state: %w", err)
	}
	return nil
}

func deleteState(workDir string) error {
	if err := os.Remove(stateFilePath(workDir)); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("failed to remove bisect state: %w", err)
	}
	return nil
}

func validateSession(session Session) error {
	if session == nil {
		return fmt.Errorf("invalid bisect state: empty state")
	}
	common := sessionCommon(session)
	if len(common.Mods) == 0 {
		return fmt.Errorf("invalid bisect state: no packages")
	}
	if common.Original == nil {
		return fmt.Errorf("invalid bisect state: no captured manifest")
	}
	if err := validatePending(session, common); err != nil {
		return err
	}
	switch session := session.(type) {
	case *Active:
		if session.Left < 0 || session.Right >= len(common.Mods) ||
			session.Left > session.Right {
			return fmt.Errorf(
				"invalid bisect state: active range [%d, %d] outside %d packages",
				session.Left,
				session.Right,
				len(common.Mods),
			)
		}
	case *Found:
		if modIndex(common.Mods, session.Mod) < 0 {
			return fmt.Errorf("invalid bisect state: found requirement is not a candidate")
		}
	case *Exhausted:
	}
	return nil
}

func validatePending(session Session, common *Common) error {
	pending := common.Pending
	if pending == nil {
		if common.Applied == "" {
			return fmt.Errorf("invalid bisect state: no committed manifest digest")
		}
		return nil
	}
	switch pending.(type) {
	case *PendingStart:
		if common.Applied != "" {
			return fmt.Errorf("invalid bisect state: interrupted start already has a committed manifest digest")
		}
		active, ok := session.(*Active)
		if !ok || active.Left != 0 || active.Right != len(common.Mods)-1 {
			return fmt.Errorf("invalid bisect state: interrupted start does not own the full range")
		}
	case *PendingGood:
		if common.Applied == "" {
			return fmt.Errorf("invalid bisect state: no committed manifest digest")
		}
		if _, found := session.(*Found); found {
			return fmt.Errorf("invalid bisect state: interrupted good does not match its phase")
		}
	case *PendingBad:
		if common.Applied == "" {
			return fmt.Errorf("invalid bisect state: no committed manifest digest")
		}
		if _, exhausted := session.(*Exhausted); exhausted {
			return fmt.Errorf("invalid bisect state: interrupted bad does not match its phase")
		}
	case *PendingReset:
	}
	if target := pending.target(); target.Digest == "" || target.Resolution == "" {
		return fmt.Errorf("invalid bisect state: pending transition records no manifest digest and resolution fingerprint")
	}
	return nil
}

func modIndex(mods []Mod, mod Mod) int {
	for index, candidate := range mods {
		if candidate == mod {
			return index
		}
	}
	return -1
}

// errManifestChanged refuses to proceed when the manifest no longer matches
// any state the session itself published. Restoring the original would
// otherwise discard an unrelated edit without leaving a trace.
var errManifestChanged = errors.New(
	"lucy.yaml changed outside the bisect session; refusing to overwrite it. " +
		"Undo that change and retry, or recover the captured original from " +
		"bisect.json (mode 0600) and delete bisect.json to abandon the session",
)

var errManifestChangedDuringSync = errors.New(
	"lucy.yaml changed while the installation synced; the bisect transition " +
		"remains pending. Restore lucy.yaml and rerun the command, or recover " +
		"the captured original from bisect.json (mode 0600)",
)

// manifestResolutionFingerprint is the fingerprint installation uses to
// decide whether a lock still answers the manifest.
func manifestResolutionFingerprint(doc *document.Manifest) (string, error) {
	fingerprint, err := doc.Fingerprint()
	if err != nil {
		return "", fmt.Errorf("fingerprint manifest: %w", err)
	}
	return fingerprint, nil
}

// manifestDigest covers every persisted manifest field, including name
// metadata that resolution intentionally ignores. reset and verdicts use it to
// distinguish a manifest the session published from one edited outside it.
func manifestDigest(doc *document.Manifest) (string, error) {
	if err := doc.Normalize(); err != nil {
		return "", fmt.Errorf("normalize manifest: %w", err)
	}
	data, err := json.Marshal(doc, json.Deterministic(true))
	if err != nil {
		return "", fmt.Errorf("digest manifest: %w", err)
	}
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

// withWorkspace replays interrupted workspace journals under the shared
// writer lock and runs action while that lock is held. The caller must hold
// the bisect session lock; action must not call installation sync, which takes
// the same writer lock itself.
func withWorkspace(
	ctx context.Context,
	workDir string,
	logger *log.Logger,
	action func() error,
) (resultErr error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	writer, err := workspacewrite.Lock(workDir, logger)
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, writer.Close()) }()
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := filetrack.RecoverLocked(workDir, logger); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return action()
}

type manifestRelation int

const (
	manifestForeign manifestRelation = iota
	manifestOwned
	// manifestRenamed means the manifest matches the pending target in every
	// field the resolution fingerprint covers, but differs in a field it
	// intentionally ignores, currently the server name.
	manifestRenamed
)

// classifyManifest reports how doc relates to the states this session
// published. Without a pending transition, a changed manifest is foreign even
// when only its name differs; that edit happened after a committed step and
// reset must not discard it silently.
func classifyManifest(session Session, doc *document.Manifest) (manifestRelation, error) {
	common := sessionCommon(session)
	digest, err := manifestDigest(doc)
	if err != nil {
		return manifestForeign, err
	}
	if digest == common.Applied {
		return manifestOwned, nil
	}
	if common.Pending != nil && digest == common.Pending.target().Digest {
		return manifestOwned, nil
	}
	original, err := manifestDigest(common.Original)
	if err != nil {
		return manifestForeign, err
	}
	if digest == original {
		return manifestOwned, nil
	}
	if common.Pending == nil || common.Pending.target().Resolution == "" {
		return manifestForeign, nil
	}
	resolution, err := manifestResolutionFingerprint(doc)
	if err != nil {
		return manifestForeign, err
	}
	if resolution == common.Pending.target().Resolution {
		return manifestRenamed, nil
	}
	return manifestForeign, nil
}

func adoptRename(session Session, doc *document.Manifest) {
	sessionCommon(session).Original.Name = doc.Name
}

// checkManifest classifies doc and refuses a foreign manifest. A rename that
// cannot affect installation is adopted instead.
func checkManifest(session Session, doc *document.Manifest) error {
	relation, err := classifyManifest(session, doc)
	if err != nil {
		return err
	}
	switch relation {
	case manifestForeign:
		return errManifestChanged
	case manifestRenamed:
		adoptRename(session, doc)
	case manifestOwned:
	}
	return nil
}

// toggleRange enables requirements through mid and disables the rest after
// them without writing anything. It returns both the ownership digest and the
// resolution fingerprint machinery pins during sync.
func toggleRange(
	doc *document.Manifest,
	mods []Mod,
	mid int,
) (enabled, disabled int, target Target, err error) {
	for i, mod := range mods {
		if setRequirementEnabled(doc, mod, i <= mid) {
			if i <= mid {
				enabled++
			} else {
				disabled++
			}
		}
	}
	if target.Digest, err = manifestDigest(doc); err != nil {
		return 0, 0, Target{}, err
	}
	target.Resolution, err = manifestResolutionFingerprint(doc)
	return enabled, disabled, target, err
}

// prepareRangeLocked writes the target digest to the pending transition
// before changing the manifest, then writes the range. The caller holds the
// workspace writer lock after journal recovery.
func prepareRangeLocked(
	ctx context.Context,
	workDir string,
	session *Active,
) (enabled, disabled int, target Target, err error) {
	if err := ctx.Err(); err != nil {
		return 0, 0, Target{}, err
	}
	pending := session.Pending
	if pending == nil {
		return 0, 0, Target{}, fmt.Errorf("invalid bisect state: no pending transition")
	}
	doc, err := document.ManifestFile(workDir).Read()
	if err != nil {
		return 0, 0, Target{}, fmt.Errorf("read manifest: %w", err)
	}
	if err := checkManifest(session, doc); err != nil {
		return 0, 0, Target{}, err
	}
	mid := session.midpoint()
	var matched int
	if enabled, disabled, target, err = toggleRange(doc, session.Mods, mid); err != nil {
		return 0, 0, Target{}, err
	}
	matched = enabled + disabled
	pending.setTarget(target)
	if err := ctx.Err(); err != nil {
		return 0, 0, Target{}, err
	}
	if err := writeState(workDir, session); err != nil {
		return 0, 0, Target{}, err
	}
	if matched > 0 {
		if err := ctx.Err(); err != nil {
			return 0, 0, Target{}, err
		}
		if err := document.ManifestFile(workDir).Write(doc); err != nil {
			return 0, 0, Target{}, fmt.Errorf("write manifest: %w", err)
		}
	}
	return enabled, disabled, target, nil
}

// prepareRange stages the pending range. The caller syncs afterwards, once
// the workspace writer lock is released, because installation takes that lock
// itself.
func prepareRange(
	ctx context.Context,
	workDir string,
	logger *log.Logger,
	session *Active,
) (enabled, disabled int, target Target, err error) {
	err = withWorkspace(ctx, workDir, logger, func() error {
		var actionErr error
		enabled, disabled, target, actionErr = prepareRangeLocked(ctx, workDir, session)
		return actionErr
	})
	return enabled, disabled, target, err
}

// requirementPackages returns the requirement map of one environment, or nil
// when the manifest carries none.
func requirementPackages(
	doc *document.Manifest,
	environment server.Environment,
	ecosystem catalog.Ecosystem,
) map[string]document.Requirement {
	switch environment {
	case server.EnvironmentServer:
		if doc.Server.Packages != nil {
			return doc.Server.Packages[ecosystem]
		}
	case server.EnvironmentMCDR:
		if doc.MCDR != nil {
			return doc.MCDR.Packages
		}
	case server.EnvironmentUnknown:
	}
	return nil
}

// setRequirementEnabled flips one manifest requirement and reports whether
// the entry was present.
func setRequirementEnabled(doc *document.Manifest, mod Mod, enabled bool) bool {
	packages := requirementPackages(doc, mod.Environment, mod.Ecosystem)
	requirement, ok := packages[mod.Reference]
	if !ok {
		return false
	}
	requirement.State = document.RequirementDisabled
	if enabled {
		requirement.State = document.RequirementEnabled
	}
	packages[mod.Reference] = requirement
	return true
}

// writeOriginal restores the manifest captured before the first toggle. It
// records the target digest on the pending transition before writing, then
// writes the original. The caller syncs afterwards; a retry after a failed
// sync must run that sync even when the manifest already matches.
func writeOriginal(
	ctx context.Context,
	workDir string,
	logger *log.Logger,
	session Session,
) (target Target, err error) {
	if err := ctx.Err(); err != nil {
		return Target{}, err
	}
	common := sessionCommon(session)
	pending := common.Pending
	if pending == nil {
		return Target{}, fmt.Errorf("invalid bisect state: no pending transition")
	}
	err = withWorkspace(ctx, workDir, logger, func() error {
		current, err := document.ManifestFile(workDir).Read()
		if err != nil {
			return fmt.Errorf("read manifest: %w", err)
		}
		if err := checkManifest(session, current); err != nil {
			return err
		}
		originalDigest, err := manifestDigest(common.Original)
		if err != nil {
			return err
		}
		originalResolution, err := manifestResolutionFingerprint(common.Original)
		if err != nil {
			return err
		}
		target = Target{Digest: originalDigest, Resolution: originalResolution}
		if _, reset := pending.(*PendingReset); reset {
			// Reset supersedes an interrupted leaf. Keep that leaf's target
			// until the original is written, so a retry can still recognize the
			// manifest the failed reset left in place.
			current := pending.target()
			if current.Digest == "" {
				current.Digest = target.Digest
			}
			if current.Resolution == "" {
				current.Resolution = target.Resolution
			}
			pending.setTarget(current)
		} else {
			pending.setTarget(target)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := writeState(workDir, session); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := document.ManifestFile(workDir).Write(common.Original); err != nil {
			return fmt.Errorf("restore manifest: %w", err)
		}
		return nil
	})
	return target, err
}
