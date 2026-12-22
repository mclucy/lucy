package install

import (
	"bytes"
	"context"
	"fmt"
	"path/filepath"
	"slices"

	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/filetrack"
	"github.com/mclucy/lucy/internal/workspacewrite"
	"github.com/mclucy/lucy/log"
	"github.com/mclucy/lucy/workspace"
)

// checkBase verifies the workspace still holds the documents the decision was
// built from, and that the decision's documents agree with that capture. The
// decoded manifest and lock are the preflight observation of that same
// capture, so no extra fingerprint data is stored on the decision.
func (p Preview) checkBase(
	manifest *document.Manifest,
	lock *document.Lock,
	documents WorkspaceDocuments,
) error {
	if len(p.Base.documents) == 0 {
		return fmt.Errorf("plan has no captured workspace state; replan from current documents")
	}
	if err := p.Base.matches(documents); err != nil {
		return err
	}
	if !p.PublishManifest {
		planned, err := p.Manifest.Fingerprint()
		if err != nil {
			return err
		}
		captured := ""
		if manifest != nil {
			if captured, err = manifest.Fingerprint(); err != nil {
				return err
			}
		}
		if planned != captured {
			return fmt.Errorf("plan manifest does not answer the captured workspace; replan from current intent")
		}
	}
	planned, captured := "", ""
	var err error
	if p.Previous != nil {
		if planned, err = p.Previous.Fingerprint(); err != nil {
			return err
		}
	}
	if lock != nil {
		if captured, err = lock.Fingerprint(); err != nil {
			return err
		}
	}
	if planned != captured {
		return fmt.Errorf("plan previous lock does not answer the captured workspace; replan from current state")
	}
	return nil
}

// Decode reads the manifest and lock pinned by a capture. An absent document
// is nil, not an error.
func (d WorkspaceDocuments) Decode() (*document.Manifest, *document.Lock, error) {
	var manifest *document.Manifest
	if pin := d.documents[document.ManifestFilename]; pin.image != nil {
		var err error
		if manifest, err = document.DecodeManifest(bytes.NewReader(pin.raw)); err != nil {
			return nil, nil, err
		}
	}
	lock, err := d.DecodeLock()
	if err != nil {
		return nil, nil, err
	}
	return manifest, lock, nil
}

// DecodeLock reads the captured lock without decoding the manifest. A capture
// without a lock returns nil.
func (d WorkspaceDocuments) DecodeLock() (*document.Lock, error) {
	pin := d.documents[document.LockFilename]
	if pin.image == nil {
		return nil, nil
	}
	return document.DecodeLock(bytes.NewReader(pin.raw))
}

// matches reports whether current holds the same document images d pinned.
func (d WorkspaceDocuments) matches(current WorkspaceDocuments) error {
	for _, name := range workspaceDocumentNames {
		if !workspacewrite.InstallImagesEqual(current.documents[name].image, d.documents[name].image) {
			return fmt.Errorf("workspace document %s differs from the plan base; replan from current state", name)
		}
	}
	return nil
}

// preflightLocked replays interrupted journals before anything reads the
// documents they describe, then validates the state both planning and applying
// depend on. It returns the recovered documents and the exact bytes observed
// after recovery, which are the only safe base for resolution and staging.
// Because every caller mutates the runtime tree, it also refuses to continue
// while a server still runs there.
func preflightLocked(
	root string,
	d *document.Manifest,
	old *document.Lock,
	publishManifest bool,
	expectedManifest string,
	expectedLock string,
	logger *log.Logger,
) (*document.Manifest, *document.Lock, WorkspaceDocuments, error) {
	if d == nil && old == nil {
		return nil, nil, WorkspaceDocuments{}, fmt.Errorf("lucy.yaml or lucy-lock.yaml is required")
	}
	// A pending file transaction is rolled back unless its event reached the
	// history. Reading, resolving, or publishing the manifest, lock, or tracked
	// files before that replay can invalidate the pre-images recovery needs.
	if err := filetrack.RecoverLocked(root, logger); err != nil {
		return nil, nil, WorkspaceDocuments{}, err
	}
	documents, err := CaptureWorkspaceDocuments(root)
	if err != nil {
		return nil, nil, WorkspaceDocuments{}, err
	}
	baseManifest, baseLock, err := documents.Decode()
	if err != nil {
		return nil, nil, WorkspaceDocuments{}, err
	}
	// Recovery may restore a different runtime location than the caller
	// requested. Both the recovered locations and a manifest being published
	// must be stopped before staging rewrites their files.
	directories := make([]string, 1, 4)
	directories[0] = root
	add := func(directory string) {
		directory = filepath.Join(root, directory)
		if !slices.Contains(directories, directory) {
			directories = append(directories, directory)
		}
	}
	if baseManifest != nil {
		add(baseManifest.Server.Directory)
	}
	if baseLock != nil {
		add(baseLock.Server.Directory)
	}
	if publishManifest && d != nil {
		add(d.Server.Directory)
	}
	if baseManifest == nil && baseLock == nil {
		switch {
		case d != nil:
			add(d.Server.Directory)
		case old != nil:
			add(old.Server.Directory)
		}
	}
	for _, directory := range directories {
		held, err := workspace.CheckRunningAt(directory)
		if err != nil {
			return nil, nil, WorkspaceDocuments{}, fmt.Errorf("cannot confirm server inactivity before installation: %w", err)
		}
		if held != "" {
			return nil, nil, WorkspaceDocuments{}, fmt.Errorf("stop the running Minecraft server before installation: world %q is in use", held)
		}
	}
	// Callers that read the documents before the writer lock pin what they
	// read, so recovery or a concurrent edit fails instead of being overwritten.
	if expectedManifest != "" {
		fingerprint := ""
		if baseManifest != nil {
			fingerprint, err = baseManifest.Fingerprint()
			if err != nil {
				return nil, nil, WorkspaceDocuments{}, err
			}
		}
		if fingerprint != expectedManifest {
			return nil, nil, WorkspaceDocuments{}, fmt.Errorf("manifest changed during package selection; retry from current intent")
		}
	}
	if expectedLock != "" {
		fingerprint := ""
		if baseLock != nil {
			fingerprint, err = baseLock.Fingerprint()
			if err != nil {
				return nil, nil, WorkspaceDocuments{}, err
			}
		}
		if fingerprint != expectedLock {
			return nil, nil, WorkspaceDocuments{}, fmt.Errorf("lock changed during package selection; retry from current state")
		}
	}
	return baseManifest, baseLock, documents, nil
}

// resolveLock performs the installation mode decision and resolution. The
// caller must hold the workspace writer lock. It reports whether the commit
// must publish the lock.
func (s *Service) resolveLock(
	ctx context.Context,
	root string,
	d *document.Manifest,
	old *document.Lock,
	m Converge,
	store *downloadStore,
	result *Result,
) (*document.Lock, bool, error) {
	resolved := old
	fingerprint := ""
	if d != nil {
		var err error
		fingerprint, err = d.Fingerprint()
		if err != nil {
			return nil, false, err
		}
	}
	resolveNeeded := false
	switch {
	case old == nil:
		result.Outcome = Resolved{Reason: "no lock file to replay"}
		resolveNeeded = true
	case m.Dependencies == OptionalDependencies:
		result.Outcome = Resolved{Reason: "optional packages requested"}
		resolveNeeded = true
	case d != nil && old.ManifestFingerprint != fingerprint:
		result.Outcome = Resolved{Reason: "manifest changed since lock"}
		resolveNeeded = true
	default:
		result.Outcome = Replayed{Reason: "manifest unchanged; lock replays exactly"}
	}
	s.logger.Debug(
		"installation decision",
		"outcome", fmt.Sprintf("%T", result.Outcome),
	)
	if resolveNeeded {
		if m.Locking == LockedRefused {
			if !m.RequirementChange || old == nil || d == nil {
				return nil, false, fmt.Errorf("locked installation requires a current lucy-lock.yaml")
			}
			reusable, err := s.coreReusable(ctx, d, old, m.Offline)
			if err != nil {
				return nil, false, err
			}
			if !reusable {
				return nil, false, fmt.Errorf("manifest core no longer matches lucy-lock.yaml; install without --locked")
			}
			s.logger.Debug(
				"locked installation reuses core",
				"reason", "manifest core still matches lock; requirements rebind in place",
			)
			resolved, err = mutateLock(d, old, fingerprint)
			if err != nil {
				return nil, false, err
			}
			if err := resolved.Validate(); err != nil {
				return nil, false, err
			}
			result.Outcome = Rebound{Reason: "manifest core matches; requirements rebind in place"}
			result.applyChanges(old, resolved, d)
			return resolved, true, nil
		}
		var err error
		resolved, err = s.resolveInstall(
			ctx,
			root,
			d,
			old,
			fingerprint,
			m.Basis,
			m.Dependencies.ResolveMode(),
			m.Adopted,
			store,
			result,
		)
		if err != nil {
			return nil, false, err
		}
	}
	if err := resolved.Validate(); err != nil {
		return nil, false, err
	}
	result.applyChanges(old, resolved, d)
	return resolved, resolved != old, nil
}

// newDownloadStore opens the artifact access of one operation.
func (s *Service) newDownloadStore(
	acquisition Acquisition,
	root string,
	local []AdoptedRuntimeFile,
	result *Result,
) *downloadStore {
	return &downloadStore{
		offline:     acquisition.Offline,
		trace:       acquisition.Trace,
		fetch:       &result.Fetch,
		network:     s.network,
		logger:      s.logger,
		githubProxy: s.githubProxy,
		injected:    acquisition.Materialize,
		artifacts:   s.artifacts,
		local:       newLocalRuntimeFiles(root, local),
	}
}
