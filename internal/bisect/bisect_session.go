package bisect

import (
	"context"
	"errors"
	"fmt"

	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/install"
	"github.com/mclucy/lucy/log"
	"github.com/mclucy/lucy/operation"
)

// Start begins a session, or completes an interrupted start. It captures the
// manifest, selects the requirements to search, and syncs the first range.
func Start(
	ctx context.Context,
	workDir string,
	logger *log.Logger,
	ops *operation.Service,
) (result Outcome, resultErr error) {
	lock, err := lockSession(ctx, workDir, requireStartWorkspace)
	if err != nil {
		return nil, err
	}
	defer func() { resultErr = errors.Join(resultErr, lock.Close()) }()
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	existing, err := readState(workDir)
	if err != nil {
		return nil, err
	}
	if existing != nil {
		if _, interrupted := sessionCommon(existing).Pending.(*PendingStart); interrupted {
			return completeTransition(ctx, ops, workDir, logger, existing)
		}
		return nil, startRefusal(existing)
	}

	var (
		original       *document.Manifest
		originalDigest string
	)
	if err := withWorkspace(ctx, workDir, logger, func() error {
		doc, err := document.ManifestFile(workDir).Read()
		if err != nil {
			return fmt.Errorf("read manifest: %w", err)
		}
		original = doc
		originalDigest, err = manifestDigest(doc)
		return err
	}); err != nil {
		return nil, err
	}

	mods, err := selectCandidates(workDir, original)
	if err != nil {
		return nil, err
	}
	if len(mods) == 0 {
		return NoCandidates{}, nil
	}

	session := &Active{
		Common: Common{
			Mods:     mods,
			Original: original,
			Pending:  &PendingStart{},
		},
		Right: len(mods) - 1,
	}
	var (
		enabled  int
		disabled int
		target   Target
	)
	if err := withWorkspace(ctx, workDir, logger, func() error {
		current, err := document.ManifestFile(workDir).Read()
		if err != nil {
			return fmt.Errorf("read manifest: %w", err)
		}
		currentDigest, err := manifestDigest(current)
		if err != nil {
			return err
		}
		if currentDigest != originalDigest {
			return fmt.Errorf(
				"manifest changed during package selection; retry `lucy bisect start`",
			)
		}
		var matched int
		enabled, disabled, matched, target.Digest, target.Resolution, err = toggleRange(current, session.Mods, session.midpoint())
		if err != nil {
			return err
		}
		session.Pending.setTarget(target)
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := createState(workDir, session); err != nil {
			return err
		}
		if matched > 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := document.ManifestFile(workDir).Write(current); err != nil {
				return fmt.Errorf("write manifest: %w", err)
			}
		}
		return nil
	}); err != nil {
		return nil, err
	}

	return commitTransition(
		ctx,
		ops,
		workDir,
		logger,
		session,
		session.Pending,
		target,
		enabled,
		disabled,
		0,
	)
}

// Good advances past the midpoint because the tested requirement works.
func Good(
	ctx context.Context,
	workDir string,
	logger *log.Logger,
	ops *operation.Service,
) (result Outcome, resultErr error) {
	lock, err := lockSession(ctx, workDir, requireSession)
	if err != nil {
		return nil, err
	}
	defer func() { resultErr = errors.Join(resultErr, lock.Close()) }()
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	session, err := loadSession(workDir)
	if err != nil {
		return nil, err
	}
	if pending := sessionCommon(session).Pending; pending != nil {
		if _, retry := pending.(*PendingGood); !retry {
			return nil, interruptedError(pending)
		}
		return completeTransition(ctx, ops, workDir, logger, session)
	}

	active, err := activeSession(session)
	if err != nil {
		return nil, err
	}
	active.Left = active.midpoint() + 1
	active.Pending = &PendingGood{}
	if active.Left > active.Right {
		return completeTransition(
			ctx,
			ops,
			workDir,
			logger,
			&Exhausted{
				Common: active.Common,
				Left:   active.Left,
				Right:  active.Right,
			},
		)
	}
	return completeTransition(ctx, ops, workDir, logger, active)
}

// Bad moves the range end onto the midpoint because the tested requirement
// fails.
func Bad(
	ctx context.Context,
	workDir string,
	logger *log.Logger,
	ops *operation.Service,
) (result Outcome, resultErr error) {
	lock, err := lockSession(ctx, workDir, requireSession)
	if err != nil {
		return nil, err
	}
	defer func() { resultErr = errors.Join(resultErr, lock.Close()) }()
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	session, err := loadSession(workDir)
	if err != nil {
		return nil, err
	}
	if pending := sessionCommon(session).Pending; pending != nil {
		if _, retry := pending.(*PendingBad); !retry {
			return nil, interruptedError(pending)
		}
		return completeTransition(ctx, ops, workDir, logger, session)
	}

	active, err := activeSession(session)
	if err != nil {
		return nil, err
	}
	active.Right = active.midpoint()
	active.Pending = &PendingBad{}
	if active.Left == active.Right {
		return completeTransition(
			ctx,
			ops,
			workDir,
			logger,
			&Found{
				Common: active.Common,
				Left:   active.Left,
				Right:  active.Right,
				Mod:    active.Mods[active.Right],
			},
		)
	}
	return completeTransition(ctx, ops, workDir, logger, active)
}

// Status reads the session without changing it. A pending transition is
// reported by the session it belongs to.
func Status(ctx context.Context, workDir string) (result Outcome, resultErr error) {
	lock, err := lockSession(ctx, workDir, requireSession)
	if err != nil {
		return nil, err
	}
	defer func() { resultErr = errors.Join(resultErr, lock.Close()) }()
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	session, err := loadSession(workDir)
	if err != nil {
		return nil, err
	}
	return StatusResult{Session: session}, nil
}

// Reset restores the captured manifest, syncs the installation, and removes
// the session. The session survives a failed restore or sync so the command
// can be retried.
func Reset(
	ctx context.Context,
	workDir string,
	logger *log.Logger,
	ops *operation.Service,
) (result Outcome, resultErr error) {
	lock, err := lockSession(ctx, workDir, requireSession)
	if err != nil {
		return nil, err
	}
	defer func() { resultErr = errors.Join(resultErr, lock.Close()) }()
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	session, err := loadSession(workDir)
	if err != nil {
		return nil, err
	}
	// Reset supersedes any pending transition: restoring the captured
	// manifest and syncing it is the final state, whatever the interrupted
	// leaf had intended. The session file is kept until this succeeds, so a
	// failed restore remains retryable.
	common := sessionCommon(session)
	if _, reset := common.Pending.(*PendingReset); !reset {
		superseded := &PendingReset{}
		if common.Pending != nil {
			superseded.Target = common.Pending.target()
		}
		common.Pending = superseded
	}
	target, err := writeOriginal(ctx, workDir, logger, session)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	syncResult, err := ops.Sync(
		ctx,
		workDir,
		install.Converge{
			Basis: install.Basis{ExpectedManifest: target.Resolution},
		},
	)
	if err != nil {
		return nil, fmt.Errorf("sync installation: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := deleteState(workDir); err != nil {
		return nil, err
	}

	return ResetResult{
		Restored: countRequirements(common.Original),
		Warnings: syncWarnings(syncResult),
	}, nil
}

// activeSession returns the mutable active session, or explains why the
// session cannot take another verdict.
func activeSession(session Session) (*Active, error) {
	if active, ok := session.(*Active); ok {
		return active, nil
	}
	if err := terminalError(session); err != nil {
		return nil, err
	}
	return nil, fmt.Errorf("bisect session is not active")
}

// syncWarnings collects the facts one sync produced so a bisect result can
// carry them. Diagnostics and warnings stay separate from stderr output, so a
// JSON run never emits a second document beside the result.
func syncWarnings(result *install.Result) []string {
	if result == nil {
		return nil
	}
	warnings := make([]string, 0, len(result.Diagnostics)+len(result.Warnings))
	for _, diagnostic := range result.Diagnostics {
		warnings = append(
			warnings,
			fmt.Sprintf("%s: %s", diagnostic.Path, diagnostic.Message),
		)
	}
	for _, warning := range result.Warnings {
		if warning != "" {
			warnings = append(warnings, warning)
		}
	}
	return warnings
}

// countRequirements counts every declared requirement entry across the
// server and MCDR manifests, so the reported restore covers every runtime
// rather than one loader map.
func countRequirements(doc *document.Manifest) int {
	total := 0
	for _, packages := range doc.Server.Packages {
		total += len(packages)
	}
	if doc.MCDR != nil {
		total += len(doc.MCDR.Packages)
	}
	return total
}

// completeTransition writes the manifest target recorded by a pending
// transition, syncs the installation, and only then clears the pending record.
// The record is durable before the first manifest write, so a failure at any
// point leaves a state that the same leaf can resume.
func completeTransition(
	ctx context.Context,
	ops *operation.Service,
	workDir string,
	logger *log.Logger,
	session Session,
) (Outcome, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	pending := sessionCommon(session).Pending
	if pending == nil {
		return nil, fmt.Errorf("invalid bisect state: no pending transition")
	}
	var (
		enabled  int
		disabled int
		restored int
		target   Target
		err      error
	)
	switch session := session.(type) {
	case *Active:
		enabled, disabled, target, err = prepareRange(ctx, workDir, logger, session)
	case *Found, *Exhausted:
		target, err = writeOriginal(ctx, workDir, logger, session)
		restored = countRequirements(sessionCommon(session).Original)
	}
	if err != nil {
		return nil, err
	}
	return commitTransition(
		ctx,
		ops,
		workDir,
		logger,
		session,
		pending,
		target,
		enabled,
		disabled,
		restored,
	)
}

// commitTransition syncs the staged manifest, then records the committed
// digest and clears the pending transition. A failure before the final write
// leaves both the staged manifest and the pending record for a retry.
func commitTransition(
	ctx context.Context,
	ops *operation.Service,
	workDir string,
	logger *log.Logger,
	session Session,
	pending Pending,
	target Target,
	enabled, disabled, restored int,
) (Outcome, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Sync even when the manifest already shows the target: the manifest
	// states what should be installed, not what is installed. ExpectedManifest
	// also makes a concurrent edit fail instead of being overwritten by
	// whichever document the sync happened to read.
	syncResult, err := ops.Sync(
		ctx,
		workDir,
		install.Converge{
			Basis: install.Basis{ExpectedManifest: target.Resolution},
		},
	)
	if err != nil {
		return nil, fmt.Errorf("sync installation: %w", err)
	}
	// The resolution fingerprint intentionally ignores name metadata, so sync
	// can succeed after a concurrent rename. Validate the full digest before
	// clearing pending; otherwise the session would record a stale Applied
	// digest and reject every later command.
	applied := target.Digest
	err = withWorkspace(ctx, workDir, logger, func() error {
		current, err := document.ManifestFile(workDir).Read()
		if err != nil {
			return fmt.Errorf("read manifest after sync: %w", err)
		}
		currentDigest, err := manifestDigest(current)
		if err != nil {
			return err
		}
		if currentDigest != target.Digest {
			currentResolution, err := manifestResolutionFingerprint(current)
			if err != nil {
				return err
			}
			if currentResolution != target.Resolution {
				return errManifestChangedDuringSync
			}
			// Only fields resolution ignores changed, currently the server
			// name. Adopt the rename into the original so reset preserves it
			// instead of reverting a change the session already observed.
			adoptRename(session, current)
			applied = currentDigest
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		common := sessionCommon(session)
		common.Pending = nil
		common.Applied = applied
		return writeState(workDir, session)
	})
	if err != nil {
		return nil, err
	}
	warnings := syncWarnings(syncResult)
	switch session := session.(type) {
	case *Active:
		return TransitionResult{
			Session:  session,
			Marked:   markedMod(session, pending),
			Enabled:  enabled,
			Disabled: disabled,
			Warnings: warnings,
		}, nil
	case *Found, *Exhausted:
		return ResolvedResult{
			Session:  session,
			Restored: restored,
			Warnings: warnings,
		}, nil
	}
	return nil, fmt.Errorf("invalid bisect state: unknown session")
}

// markedMod reports the requirement a completed good or bad step marked.
func markedMod(active *Active, pending Pending) *Mod {
	switch pending.(type) {
	case *PendingGood:
		if active.Left > 0 && active.Left <= len(active.Mods) {
			return &active.Mods[active.Left-1]
		}
	case *PendingBad:
		if active.Right >= 0 && active.Right < len(active.Mods) {
			return &active.Mods[active.Right]
		}
	case *PendingStart, *PendingReset:
	}
	return nil
}

// interruptedError refuses a different leaf while a transition is pending.
// The target range already contains the recorded verdict, so letting another
// verdict advance it again would corrupt the search.
func interruptedError(pending Pending) error {
	command := pending.Command()
	if command == "reset" {
		return fmt.Errorf(
			"bisect reset was interrupted; rerun `lucy bisect reset` to complete it",
		)
	}
	return fmt.Errorf(
		"bisect %s was interrupted; rerun `lucy bisect %s` to complete it or `lucy bisect reset` to abandon the session",
		command,
		command,
	)
}

// terminalError refuses a new verdict after a session reached its terminal
// variant. Only reset may end the session, so the recorded verdict cannot
// silently change.
func terminalError(session Session) error {
	switch session := session.(type) {
	case *Found:
		return fmt.Errorf(
			"bisect session already found %s; run `lucy bisect reset` before another verdict",
			session.Mod.Label(),
		)
	case *Exhausted:
		return fmt.Errorf("bisect session already finished with no bad package; run `lucy bisect reset` before another verdict")
	case *Active:
		return nil
	}
	return nil
}

// startRefusal explains why start cannot replace an existing session. The
// captured manifest lives only in the session file, so replacing that file
// would make the original unrecoverable.
func startRefusal(session Session) error {
	common := sessionCommon(session)
	if common.Pending != nil {
		if _, reset := common.Pending.(*PendingReset); reset {
			return fmt.Errorf(
				"bisect reset was interrupted; rerun `lucy bisect reset` before starting another session",
			)
		}
		command := common.Pending.Command()
		return fmt.Errorf(
			"bisect session is interrupted during %s; run `lucy bisect %s` to complete it or `lucy bisect reset` to abandon the session",
			command,
			command,
		)
	}
	switch session := session.(type) {
	case *Found:
		return fmt.Errorf(
			"bisect session already found %s; run `lucy bisect reset` before starting another session",
			session.Mod.Label(),
		)
	case *Exhausted:
		return fmt.Errorf("bisect session already finished with no bad package; run `lucy bisect reset` before starting another session")
	case *Active:
		return fmt.Errorf("bisect session already active; run `lucy bisect reset` before starting another session")
	}
	return fmt.Errorf("bisect session already active; run `lucy bisect reset` before starting another session")
}
