package install

import (
	"context"
	"path/filepath"
	"strings"
	"time"

	"github.com/mclucy/lucy/bootstrap"
	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/internal/fsutil"
)

const installFileWorkers = 4

// stagePackages validates ownership and destinations before acquiring or
// copying independent package artifacts.
func (s *Service) stagePackages(
	ctx context.Context,
	root, stage string,
	resolved *document.Lock,
	store *downloadStore,
	stagedOutputs map[string]bootstrap.Output,
	overwrite bool,
) (map[string]bool, map[string]string, error) {
	if err := rejectSharedDestinations(root, resolved, stagedOutputs); err != nil {
		return nil, nil, err
	}
	type job struct {
		pkg         *document.Package
		destination string
	}
	jobs := make([]job, 0, len(resolved.Packages))
	overwritePaths := map[string]bool{}
	for i := range resolved.Packages {
		p := &resolved.Packages[i]
		if !p.Enabled() {
			continue
		}
		destination, err := resolved.PackageDestination(p)
		if err != nil {
			return nil, nil, err
		}
		if overwrite {
			overwritePaths[filepath.ToSlash(destination)] = true
		}
		jobs = append(jobs, job{pkg: p, destination: destination})
	}
	if len(jobs) == 0 {
		return overwritePaths, nil, nil
	}
	const phase = PhaseStagePackages
	started := time.Now()
	store.trace.phaseStarted(phase)
	completed := 0
	hashes := make([]string, len(jobs))
	err := runStagingJobs(ctx, len(jobs), store.injected != nil, func(i int) error {
		j := jobs[i]
		source, err := store.materializeFor(ctx, &j.pkg.Artifact, filepath.ToSlash(j.destination))
		if err != nil {
			return err
		}
		j.pkg.Artifact.Hashes = source.Hashes
		hashes[i] = strings.ToLower(source.Hashes["sha256"])
		if err := fsutil.Materialize(source.Path, filepath.Join(stage, j.destination), s.link.Perm(0o644), s.link); err != nil {
			return err
		}
		store.progressMu.Lock()
		completed++
		store.trace.ReportPhaseProgress(phase, completed, len(jobs))
		store.progressMu.Unlock()
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	store.trace.phaseDone(PhaseInfo{Name: phase, Elapsed: time.Since(started), Count: len(jobs), Total: len(jobs)})
	s.logger.Debug("packages staged", "active", len(jobs), "recorded", len(resolved.Packages))
	stagedHashes := make(map[string]string, len(jobs))
	for i, j := range jobs {
		if hashes[i] == "" {
			continue
		}
		key := filepath.ToSlash(filepath.Clean(filepath.FromSlash(j.destination)))
		stagedHashes[key] = hashes[i]
	}
	return overwritePaths, stagedHashes, nil
}

// runStagingJobs runs each job on a bounded pool, or one at a time for an
// injected source. A job starts as soon as a worker frees up, so one slow
// transfer does not hold up the jobs behind it. The first failure in input
// order is returned and no further job starts after it.
func runStagingJobs(ctx context.Context, count int, serial bool, run func(int) error) error {
	workers := installFileWorkers
	if serial {
		workers = 1
	}
	_, err := runPool(ctx, count, workers, func(index int) (bool, error) {
		return false, run(index)
	})
	return err
}
