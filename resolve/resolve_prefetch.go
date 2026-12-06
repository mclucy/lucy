package resolve

import (
	"context"
	"slices"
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

// listingKey identifies one candidate listing. A listing answers the same
// builds whatever selectors a search applies, so it does not name them.
type listingKey struct {
	provider  catalog.Provider
	project   string
	minecraft string
	ecosystem catalog.Ecosystem
}

func listingKeyFor(key projectKey, minecraft string) listingKey {
	return listingKey{
		key.provider,
		key.project,
		minecraft,
		key.ecosystem,
	}
}

// CandidateCache shares candidate listings across related searches. It only
// keeps listings that succeeded, because a failed listing may answer
// differently after a transient upstream error.
type CandidateCache struct {
	mu      sync.Mutex
	entries map[listingKey][]upstream.Candidate
}

// NewCandidateCache constructs an empty listing cache.
func NewCandidateCache() *CandidateCache {
	return &CandidateCache{
		entries: make(map[listingKey][]upstream.Candidate),
	}
}

func (c *CandidateCache) contains(key listingKey) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, ok := c.entries[key]
	return ok
}

func (c *CandidateCache) lookup(key listingKey) ([]upstream.Candidate, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	list, ok := c.entries[key]
	return slices.Clone(list), ok
}

func (c *CandidateCache) store(key listingKey, list []upstream.Candidate) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries[key] = slices.Clone(list)
}

// analysisResult is the outcome of one candidate analysis. A fatal error ends
// the enclosing branch; a descriptor error rejects only the candidate.
type analysisResult struct {
	modules    []catalog.DescriptorModule
	hashes     map[string]string
	fatal      error
	descriptor error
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
	shared      *CandidateCache
	target      Target
	slots       chan struct{}
	wg          sync.WaitGroup
}

func newPrefetcher(
	ctx context.Context,
	request PackagesRequest,
	cache *AnalysisCache,
	shared *CandidateCache,
) *prefetcher {
	ctx, cancel := context.WithCancel(ctx)
	if shared == nil {
		shared = NewCandidateCache()
	}
	return &prefetcher{
		ctx:         ctx,
		cancel:      cancel,
		source:      request.Candidates,
		materialize: request.Materialize,
		cache:       cache,
		shared:      shared,
		target:      request.Target,
		slots:       make(chan struct{}, prefetchLimit),
	}
}

func (p *prefetcher) close() {
	p.cancel()
	p.wg.Wait()
}

func (p *prefetcher) acquire() bool {
	select {
	case p.slots <- struct{}{}:
		return true
	case <-p.ctx.Done():
		return false
	}
}

func (p *prefetcher) release() {
	<-p.slots
}

// prefetchRequests starts listings for new requests unless the search can try
// an eligible pin first.
func (p *prefetcher) prefetchRequests(
	requests []projectRequest,
	previous lockIndex,
	policy PinPolicy,
) {
	for _, r := range requests {
		if policy == PinPrefer {
			prior := previous.byProject[r.key]
			if pin, found, err := pinAccepts(prior, r); err == nil && found {
				p.startAnalysis(pin, r.key.ecosystem)
				continue
			}
		}
		p.startListing(listingKeyFor(r.key, string(p.target.Minecraft)))
	}
}

// startListing warms one listing in the background.
func (p *prefetcher) startListing(key listingKey) {
	if p.source == nil {
		return
	}
	if p.shared.contains(key) {
		return
	}
	p.wg.Add(1)
	go func() {
		defer p.wg.Done()
		if !p.acquire() {
			return
		}
		defer p.release()
		if p.shared.contains(key) {
			return
		}
		list, err := p.source(
			p.ctx,
			key.provider,
			key.project,
			key.minecraft,
			key.ecosystem,
		)
		if err != nil {
			return
		}
		p.shared.store(key, list)
		if len(list) > 0 {
			p.startAnalysis(list[0], key.ecosystem)
		}
	}()
}

// list returns the candidate listing for key, reading upstream when no warm
// listing answered.
func (p *prefetcher) list(
	ctx context.Context,
	key projectKey,
) ([]upstream.Candidate, error) {
	listing := listingKeyFor(key, string(p.target.Minecraft))
	if list, ok := p.shared.lookup(listing); ok {
		return list, nil
	}
	list, err := p.source(
		ctx,
		listing.provider,
		listing.project,
		listing.minecraft,
		listing.ecosystem,
	)
	if err != nil {
		return nil, err
	}
	p.shared.store(listing, list)
	return list, nil
}

// startAnalysis warms one artifact analysis in the background. A cached entry
// needs no work, so a pinned candidate whose lock records its modules stays
// untouched.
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
	p.wg.Add(1)
	go func() {
		defer p.wg.Done()
		if !p.acquire() {
			return
		}
		defer p.release()
		if p.cache.has(key, candidate.Artifact.Hashes) {
			return
		}
		p.analyzeSerial(p.ctx, candidate, loader, key)
	}()
}

// analyze returns the analysis of one candidate, reusing a warm result when
// the cache already holds it.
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
	return p.analyzeSerial(ctx, candidate, loader, key)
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
		return analysisResult{descriptor: err, hashes: a.Hashes}
	}
	p.cache.put(key, analysisEntry{modules: modules, hashes: a.Hashes})
	return analysisResult{modules: modules, hashes: a.Hashes}
}

// pinAccepts reports whether the search can try the locked file before listing.
func pinAccepts(
	prior *document.Package,
	request projectRequest,
) (upstream.Candidate, bool, error) {
	pin, found := LockedCandidate(prior)
	if !found {
		return upstream.Candidate{}, false, nil
	}
	decision, err := decideCandidate(pin, request)
	if err != nil {
		return upstream.Candidate{}, false, err
	}
	if !decision.eligible {
		return upstream.Candidate{}, false, nil
	}
	if len(request.releaseHints) != 0 &&
		request.releaseHints[0].releaseID != pin.ReleaseID {
		return upstream.Candidate{}, false, nil
	}
	return pin, true, nil
}
