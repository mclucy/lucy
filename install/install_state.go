package install

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/internal/fileidentity"
	"github.com/mclucy/lucy/internal/workspacewrite"
	"github.com/mclucy/lucy/log"
	"github.com/mclucy/lucy/receipt"
)

// CurrentReceipt returns the verified installation receipt, or nil if the
// workspace needs installation or wrapper reconciliation.
func CurrentReceipt(
	ctx context.Context,
	root string,
	lock *document.Lock,
	logger *log.Logger,
) (*receipt.Receipt, error) {
	_, current, err := installationCurrent(ctx, root, lock, fileidentity.NewMemo(), logger)
	if err != nil || current == nil || !mcdrWrapperCurrent(root, lock) {
		return nil, err
	}
	return current, nil
}

// installationCurrent reports bootstrap convergence separately so install
// can reuse the bootstrap even when it must update packages.
func installationCurrent(
	ctx context.Context,
	root string,
	l *document.Lock,
	memo *fileidentity.Memo,
	logger *log.Logger,
) (bool, *receipt.Receipt, error) {
	current, err := receipt.Read(root)
	if errors.Is(err, os.ErrNotExist) {
		logger.Debug("installation not current", "reason", "no install receipt")
		return false, nil, nil
	}
	if err != nil {
		return false, nil, err
	}
	if ok, err := bootstrapCurrent(ctx, root, l, current, memo, logger); err != nil || !ok {
		return false, nil, err
	}
	if ok, err := packagesCurrent(ctx, root, l, current, memo, logger); err != nil || !ok {
		return true, nil, err
	}
	logger.Debug(
		"installation current",
		"reason", "receipt satisfies bootstrap contract and package set",
		"receipt", filepath.Join(root, receipt.Filename),
	)
	return true, current, nil
}

// bootstrapCurrent reports whether the receipt answers the resolved bootstrap
// plan: its bootstrap fingerprint matches the lock and every recorded bootstrap
// output still matches its accepted baseline.
func bootstrapCurrent(
	ctx context.Context,
	root string,
	l *document.Lock,
	current *receipt.Receipt,
	memo *fileidentity.Memo,
	logger *log.Logger,
) (bool, error) {
	if current == nil {
		return false, nil
	}
	if current.BootstrapFingerprint == "" {
		logger.Debug("bootstrap not current", "reason", "bootstrap fingerprint unproven or missing")
		return false, nil
	}
	expected, err := receipt.BootstrapFingerprint(l)
	if err != nil {
		return false, err
	}
	if current.BootstrapFingerprint != expected {
		logger.Debug(
			"bootstrap not current",
			"reason", "bootstrap fingerprint changed",
			"receipt", current.BootstrapFingerprint,
			"expected", expected,
		)
		return false, nil
	}
	for _, seed := range current.SeedPaths {
		if err := workspacewrite.SafePath(root, seed); err != nil {
			return false, err
		}
		info, err := os.Lstat(filepath.Join(root, filepath.FromSlash(seed)))
		switch {
		case os.IsNotExist(err):
			logger.Debug("bootstrap not current", "reason", "recorded seed missing", "path", seed)
			return false, nil
		case err != nil:
			return false, err
		case !info.Mode().IsRegular():
			logger.Debug("bootstrap not current", "reason", "recorded seed is symlink or non-regular", "path", seed)
			return false, nil
		}
	}
	tracked := trackedPaths(l)
	targets := make([]receipt.Entry, 0, len(current.Entries))
	hasBootstrapEntry := false
	for _, entry := range current.Entries {
		if _, bootstrap := entry.Origin.(receipt.Bootstrap); !bootstrap {
			continue
		}
		hasBootstrapEntry = true
		if !tracked[strings.ToLower(entry.Path)] {
			targets = append(targets, entry)
		}
	}
	if l.Server.Product != "" && !hasBootstrapEntry {
		logger.Debug("bootstrap not current", "reason", "no bootstrap entries recorded in receipt")
		return false, nil
	}
	return checkFilesInOrder(ctx, len(targets), func(i int) (bool, error) {
		return receiptEntryCurrent(root, targets[i], "bootstrap", memo, logger)
	})
}

// packagesCurrent reports whether recorded package entries match the lock's
// package pins and every package file exists with its expected digest.
func packagesCurrent(
	ctx context.Context,
	root string,
	l *document.Lock,
	current *receipt.Receipt,
	memo *fileidentity.Memo,
	logger *log.Logger,
) (bool, error) {
	if current == nil {
		return false, nil
	}
	expected, err := receipt.PackageFingerprint(l)
	if err != nil {
		return false, err
	}
	if current.PackageFingerprint != expected {
		logger.Debug(
			"packages not current",
			"reason", "package fingerprint changed",
			"receipt", current.PackageFingerprint,
			"expected", expected,
		)
		return false, nil
	}
	recorded := make(map[string]receipt.Entry, len(current.Entries))
	for _, entry := range current.Entries {
		if _, isPackage := entry.Origin.(receipt.Package); isPackage {
			recorded[cleanWorkspacePath(entry.Path)] = entry
		}
	}
	return checkFilesInOrder(ctx, len(l.Packages), func(i int) (bool, error) {
		p := &l.Packages[i]
		if !p.Enabled() {
			return true, nil
		}
		dest, err := l.PackageDestination(p)
		if err != nil {
			return false, err
		}
		cleanDest := cleanWorkspacePath(dest)
		entry, exists := recorded[cleanDest]
		origin, isPackage := entry.Origin.(receipt.Package)
		switch {
		case !exists || !isPackage:
			logger.Debug("packages not current", "reason", "locked package not recorded in receipt", "path", cleanDest)
			return false, nil
		case origin.ID != p.Artifact.Provider.String()+":"+p.Artifact.ProjectID:
			logger.Debug("packages not current", "reason", "package identity mismatch", "path", cleanDest)
			return false, nil
		}
		return receiptEntryCurrent(root, entry, "packages", memo, logger)
	})
}

// checkFilesInOrder verifies files on a bounded pool. Stop assigning work on
// a stale file but finish earlier checks: the first result in receipt order
// decides.
func checkFilesInOrder(ctx context.Context, count int, check func(int) (bool, error)) (bool, error) {
	return runPool(ctx, count, installFileWorkers, func(index int) (bool, error) {
		ok, err := check(index)
		return !ok, err
	})
}

// receiptEntryCurrent reports whether the file a receipt entry protects still
// exists as a regular file with its accepted digest and mode.
func receiptEntryCurrent(
	root string,
	entry receipt.Entry,
	kind string,
	memo *fileidentity.Memo,
	logger *log.Logger,
) (bool, error) {
	if err := workspacewrite.SafePath(root, entry.Path); err != nil {
		return false, err
	}
	observation, err := memo.ObservePath(filepath.Join(root, filepath.FromSlash(entry.Path)), nil)
	stale := func(reason string, args ...any) bool {
		logger.Debug(kind+" not current", append([]any{"reason", reason}, args...)...)
		return false
	}
	switch {
	case err == nil && !observation.Exists:
		return stale("managed output missing", "path", entry.Path), nil
	case err != nil:
		return false, err
	case !observation.Regular:
		return stale("managed output is symlink or non-regular", "path", entry.Path), nil
	case !strings.EqualFold(observation.Hashes["sha256"], entry.SHA256):
		return stale("managed output modified", "path", entry.Path,
			"baseline", entry.SHA256, "actual", observation.Hashes["sha256"]), nil
	case entry.Mode != 0 && workspacewrite.EffectiveInstallMode(observation.Mode.Perm()) !=
		workspacewrite.EffectiveInstallMode(os.FileMode(entry.Mode)):
		return stale("managed output mode modified", "path", entry.Path,
			"expected", workspacewrite.EffectiveInstallMode(os.FileMode(entry.Mode)),
			"actual", workspacewrite.EffectiveInstallMode(observation.Mode.Perm())), nil
	}
	return true, nil
}

// trackedPaths lowercases the lock's tracked-file paths, because the
// filesystems that host a workspace may compare them case-insensitively.
func trackedPaths(l *document.Lock) map[string]bool {
	paths := make(map[string]bool, len(l.Files))
	for _, file := range l.Files {
		paths[strings.ToLower(file.Path)] = true
	}
	return paths
}
