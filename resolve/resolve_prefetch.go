package resolve

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"sync"

	"github.com/mclucy/lucy/artifact"
	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/upstream"
)

// prefetchLimit bounds the listings and analyses that run beside the search.
// The search itself stays sequential, so this only decides how much upstream
// work may overlap.
const prefetchLimit = 8

// analysisResult is the outcome of one candidate analysis. A fatal error ends
// the enclosing branch; a descriptor error rejects only the candidate.
type analysisResult struct {
	modules    []catalog.DescriptorModule
	hashes     map[string]string
	fatal      error
	descriptor error
}

type analysisFuture struct {
	done chan struct{}
	// started marks the owner that actually performs the read, so the search
	// can take over a queued speculative read instead of waiting behind it.
	started bool
	result  analysisResult
}

type listingFuture struct {
	done chan struct{}
	list []upstream.Candidate
	err  error
}

// prefetcher warms the candidate listings and artifact analyses the search has
// learned about, so their upstream cost overlaps the sequential search. The
// work is best effort: results land in the shared caches, the search reads a
// warm result when it is ready, and a result nobody needs is dropped.
type prefetcher struct {
	ctx         context.Context
	cancel      context.CancelFunc
	source      CandidateSource
	materialize artifact.Materializer
	cache       *AnalysisCache
	target      Target
	slots       chan struct{}

	mu       sync.Mutex
	listings map[projectKey]*listingFuture
	analyses map[analysisKey]*analysisFuture

	wg sync.WaitGroup
}

func newPrefetcher(
	ctx context.Context,
	request PackagesRequest,
	cache *AnalysisCache,
) *prefetcher {
	ctx, cancel := context.WithCancel(ctx)
	return &prefetcher{
		ctx:         ctx,
		cancel:      cancel,
		source:      request.Candidates,
		materialize: request.Materialize,
		cache:       cache,
		target:      request.Target,
		slots:       make(chan struct{}, prefetchLimit),
		listings:    make(map[projectKey]*listingFuture),
		analyses:    make(map[analysisKey]*analysisFuture),
	}
}

func (p *prefetcher) close() {
	p.cancel()
	p.wg.Wait()
}

// run starts one speculative job. A job canceled before it gets a slot still
// receives the error so it can complete its registered future.
func (p *prefetcher) run(job func(error)) {
	p.wg.Go(func() {
		select {
		case p.slots <- struct{}{}:
			defer func() { <-p.slots }()
			job(nil)
		case <-p.ctx.Done():
			job(p.ctx.Err())
		}
	})
}

// prefetchRequests starts listings for new requests unless the search can try
// an eligible pin first.
func (p *prefetcher) prefetchRequests(
	requests []projectRequest,
	policy PinPolicy,
) {
	for _, r := range requests {
		if len(r.requirements) == 1 && r.requirements[0].State == document.RequirementDisabled {
			continue
		}
		if policy == PinPrefer && r.previous != nil {
			if pin, found := pinAccepts(r); found {
				p.startAnalysis(pin, r.key.ecosystem)
				continue
			}
		}
		p.startListing(r.listingKey())
	}
}

// startListing registers one listing before it starts, so the search can
// consume it whether it asks first or last.
func (p *prefetcher) startListing(key projectKey) *listingFuture {
	if p.source == nil {
		return nil
	}
	p.mu.Lock()
	if prior := p.listings[key]; prior != nil {
		p.mu.Unlock()
		return prior
	}
	future := &listingFuture{done: make(chan struct{})}
	p.listings[key] = future
	p.mu.Unlock()
	p.run(func(slotErr error) {
		defer close(future.done)
		if slotErr != nil {
			future.err = slotErr
			return
		}
		list, err := p.source(
			p.ctx,
			key.provider,
			key.project,
			string(p.target.Minecraft),
			key.ecosystem,
		)
		if errors.Is(err, upstream.ErrNoCompatibleBuilds) {
			list, err = nil, nil
		}
		future.list, future.err = list, err
		if err == nil && len(list) > 0 {
			p.startAnalysis(list[0], key.ecosystem)
		}
	})
	return future
}

// list returns the candidate listing for key, joining the speculative one
// already running.
func (p *prefetcher) list(
	ctx context.Context,
	key projectKey,
) ([]upstream.Candidate, error) {
	future := p.startListing(key)
	if future == nil {
		return nil, errors.New("resolution requires a candidate source")
	}
	select {
	case <-future.done:
		return future.list, future.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// startAnalysis registers one artifact analysis and runs it in the background.
// A cached entry needs no work, so a pinned candidate whose lock records its
// modules stays untouched.
func (p *prefetcher) startAnalysis(
	candidate upstream.Candidate,
	ecosystem catalog.Ecosystem,
) {
	if p.materialize == nil || p.cache == nil {
		return
	}
	loader := p.target.DescriptorLoader(ecosystem)
	key := analysisKeyFor(candidate, loader, p.target.Minecraft)
	if p.cache.has(key, candidate.Artifact.Hashes) {
		return
	}
	p.mu.Lock()
	if _, ok := p.analyses[key]; ok {
		p.mu.Unlock()
		return
	}
	future := &analysisFuture{done: make(chan struct{})}
	p.analyses[key] = future
	p.mu.Unlock()
	p.run(func(slotErr error) {
		if slotErr != nil {
			p.mu.Lock()
			if !future.started {
				future.started = true
				future.result = analysisResult{fatal: slotErr}
				close(future.done)
			}
			p.mu.Unlock()
			return
		}
		p.mu.Lock()
		if future.started {
			// The search took the read over; it publishes the result.
			p.mu.Unlock()
			return
		}
		future.started = true
		p.mu.Unlock()
		result := p.analyzeSerial(p.ctx, candidate, loader, key)
		p.mu.Lock()
		future.result = result
		close(future.done)
		p.mu.Unlock()
	})
}

// analyze returns the analysis of one candidate. It joins a speculative read
// when one is running, and reads synchronously otherwise.
func (p *prefetcher) analyze(
	ctx context.Context,
	candidate upstream.Candidate,
	ecosystem catalog.Ecosystem,
) analysisResult {
	loader := p.target.DescriptorLoader(ecosystem)
	key := analysisKeyFor(candidate, loader, p.target.Minecraft)
	if entry, ok := p.cache.get(key, candidate.Artifact.Hashes); ok {
		return analysisResult{modules: entry.modules, hashes: entry.hashes}
	}
	p.mu.Lock()
	future := p.analyses[key]
	if future != nil && !future.started {
		// A queued speculative read has not started, so the search performs
		// it now instead of waiting behind unrelated artifacts.
		future.started = true
		p.mu.Unlock()
		result := p.analyzeSerial(ctx, candidate, loader, key)
		p.mu.Lock()
		future.result = result
		close(future.done)
		p.mu.Unlock()
		return result
	}
	p.mu.Unlock()
	if future == nil {
		return p.analyzeSerial(ctx, candidate, loader, key)
	}
	select {
	case <-future.done:
	case <-ctx.Done():
		return analysisResult{fatal: ctx.Err()}
	}
	result := future.result
	if result.fatal == nil && result.descriptor == nil &&
		!matchesAnalysisHashes(result.hashes, candidate.Artifact.Hashes) {
		// The speculative read addressed bytes the caller did not ask for.
		return p.analyzeSerial(ctx, candidate, loader, key)
	}
	return result
}

// analyzeSerial performs one candidate analysis: reuse verified bytes when the
// cache already holds them, otherwise materialize and read the descriptor.
func (p *prefetcher) analyzeSerial(
	ctx context.Context,
	candidate upstream.Candidate,
	loader catalog.Ecosystem,
	key analysisKey,
) analysisResult {
	a := candidate.Artifact
	if entry, ok := p.cache.get(key, a.Hashes); ok {
		return analysisResult{modules: entry.modules, hashes: entry.hashes}
	}
	if err := ctx.Err(); err != nil {
		return analysisResult{fatal: err}
	}
	if p.materialize == nil {
		return analysisResult{fatal: fmt.Errorf(
			"cannot inspect %s:%s (%s): supply a materializer or verified descriptor analysis",
			a.Provider,
			a.ProjectID,
			a.Filename,
		)}
	}
	materialized, err := p.materialize(ctx, &a)
	if err != nil {
		return analysisResult{fatal: err}
	}
	a.Hashes = materialized.Hashes
	if entry, ok := p.cache.get(key, a.Hashes); ok {
		return analysisResult{modules: entry.modules, hashes: entry.hashes}
	}
	modules, err := artifact.ReadModulesFor(
		ctx,
		materialized.Path,
		loader,
		string(p.target.Minecraft),
	)
	if err != nil {
		if _, unavailable := errors.AsType[*fs.PathError](err); unavailable {
			return analysisResult{fatal: fmt.Errorf("read %s: %w", a.Filename, err)}
		}
		return analysisResult{descriptor: err, hashes: a.Hashes}
	}
	p.cache.put(key, analysisEntry{modules: modules, hashes: a.Hashes})
	return analysisResult{modules: modules, hashes: a.Hashes}
}

// pinAccepts reports whether the search can try the locked file before listing.
func pinAccepts(request projectRequest) (upstream.Candidate, bool) {
	pin, found := LockedCandidate(request.previous)
	if !found || decideCandidate(pin, request) != nil {
		return upstream.Candidate{}, false
	}
	if len(request.releaseHints) != 0 &&
		request.releaseHints[0] != pin.ReleaseID {
		return upstream.Candidate{}, false
	}
	return pin, true
}
