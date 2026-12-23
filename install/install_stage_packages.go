package install

import (
	"context"
	"path/filepath"
	"strings"
	"time"

	"github.com/mclucy/lucy/bootstrap"
	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/internal/fsutil"
)

const installFileWorkers = 4

// stagePackages validates ownership and destinations before acquiring or
// copying independent package artifacts.
func (s *Service) stagePackages(
	ctx context.Context,
	root, stage string,
	plan commitPlan,
	stagedOutputs map[string]bootstrap.Output,
	result *Result,
) (map[string]bool, map[string]string, error) {
	resolved, store := plan.resolved, plan.store
	if err := rejectSharedDestinations(root, resolved, stagedOutputs); err != nil {
		return nil, nil, err
	}
	type job struct {
		pkg         *document.Package
		destination string
		sha256      string
		missing     error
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
		jobs = append(jobs, job{pkg: p, destination: destination})
	}
	if len(jobs) == 0 {
		return overwritePaths, nil, ctx.Err()
	}
	const phase = PhaseStagePackages
	started := time.Now()
	store.trace.phaseStarted(phase)
	completed := 0
	err := runStagingJobs(ctx, len(jobs), store.injected != nil, func(i int) error {
		j := &jobs[i]
		source, err := store.materializeFor(ctx, &j.pkg.Artifact, filepath.ToSlash(j.destination))
		if err != nil {
			if plan.publishLock || !isAcquisitionError(err) {
				return err
			}
			if !plan.allowPartial {
				return &PackageDownloadError{Reference: packageReference(j.pkg), Cause: err}
			}
			j.missing = err
			return nil
		}
		if !plan.allowPartial {
			j.pkg.Artifact.Hashes = source.Hashes
		}
		j.sha256 = strings.ToLower(source.Hashes["sha256"])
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
	store.trace.phaseDone(PhaseInfo{Name: phase, Elapsed: time.Since(started), Count: completed, Total: len(jobs)})
	s.logger.Debug("packages staged", "staged", completed, "active", len(jobs), "recorded", len(resolved.Packages))
	stagedHashes := make(map[string]string, completed)
	var names map[catalog.Ref]string
	for _, j := range jobs {
		if j.missing != nil {
			if names == nil && len(j.pkg.Dependents()) != 0 {
				names = missingDependentNames(resolved.Packages)
			}
			result.addMissing(j.pkg, j.missing, names)
			continue
		}
		key := filepath.ToSlash(filepath.Clean(filepath.FromSlash(j.destination)))
		if plan.overwrite {
			overwritePaths[key] = true
		}
		stagedHashes[key] = j.sha256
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
