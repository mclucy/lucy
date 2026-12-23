package resolve

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/upstream"

	serverpkg "github.com/mclucy/lucy/server"
)

// Limit failed speculative selections while leaving successful visits and
// merges unbounded.
const backtrackLimit = 10000

type referenceKey struct {
	environment serverpkg.Environment
	ecosystem   catalog.Ecosystem
	reference   string
}

type lockIndex struct {
	byProject   map[projectKey]*document.Package
	byReference map[referenceKey]*document.Package
}

func indexLock(previous []document.Package) (lockIndex, error) {
	index := lockIndex{
		byProject:   make(map[projectKey]*document.Package, len(previous)),
		byReference: make(map[referenceKey]*document.Package, len(previous)),
	}
	for i := range previous {
		p := &previous[i]
		if !p.Provider.IsPackageRegistry() || p.ProjectID == "" {
			continue
		}
		key := projectKey{p.Environment, p.Ecosystem, p.Provider, p.ProjectID}
		if _, exists := index.byProject[key]; exists {
			// A project with several files has no unique file pin by ID alone.
			index.byProject[key] = nil
		} else {
			index.byProject[key] = p
		}
		for _, binding := range p.Requirements() {
			provider, _, err := document.ParseReference(binding.Reference)
			if err != nil || provider != p.Provider {
				return lockIndex{}, fmt.Errorf("invalid locked reference %q for %s:%s", binding.Reference, p.Provider, p.ProjectID)
			}
			key := referenceKey{p.Environment, p.Ecosystem, binding.Reference}
			if other := index.byReference[key]; other != nil && !p.SameProject(other) {
				return lockIndex{}, fmt.Errorf("locked reference %q names both %s and %s", binding.Reference, other.ProjectID, p.ProjectID)
			}
			index.byReference[key] = p
		}
	}
	return index, nil
}

// LockedCandidate reconstructs a locked artifact and its recorded metadata
// for a resolution that keeps the same runtime target.
func LockedCandidate(p *document.Package) (upstream.Candidate, bool) {
	if p == nil || p.Filename == "" {
		return upstream.Candidate{}, false
	}
	return upstream.Candidate{
		Artifact:     p.Artifact,
		FileRole:     upstream.FilePrimary,
		Channel:      p.Channel,
		Dependencies: p.Dependencies,
		Knowledge:    p.Knowledge,
	}, true
}

func appendLockedCandidate(
	list []upstream.Candidate,
	pin *document.Package,
) []upstream.Candidate {
	locked, ok := LockedCandidate(pin)
	if !ok {
		return list
	}
	locked.Knowledge |= upstream.KnowledgeCompatibilityUnknown
	if slices.ContainsFunc(list, func(candidate upstream.Candidate) bool {
		return candidate.SamePublishedFile(&locked.Artifact)
	}) {
		return list
	}
	return append(slices.Clip(list), locked)
}

// repeatsTriedPin reports whether candidate repeats the locked artifact the pin
// branch already tried and carries no catalogue detail that could change the
// decision. The same file may have new acquisition hints.
func repeatsTriedPin(candidate, pin upstream.Candidate) bool {
	if !candidate.SamePublishedFile(&pin.Artifact) {
		return false
	}
	// A catalogue entry can repeat the same file identity at another URL, or
	// with other bytes, so materialization inputs must match too.
	if candidate.URL != pin.URL || candidate.Filename != pin.Filename ||
		!maps.Equal(candidate.Hashes, pin.Hashes) {
		return false
	}
	return candidate.Channel == pin.Channel &&
		candidate.FileRole == pin.FileRole &&
		slices.Equal(candidate.Dependencies, pin.Dependencies)
}

// Packages selects the first graph that satisfies the manifest and the target loader.
func Packages(request PackagesRequest) ([]document.Package, []error, error) {
	ctx := request.Context
	logger := request.Logger
	if ctx == nil {
		ctx = context.Background()
	}
	d := request.Manifest
	previous, err := indexLock(request.Previous)
	if err != nil {
		return nil, nil, err
	}
	target := request.Target
	if request.Dependencies == DependenciesOptional && request.PinPolicy == PinPrefer {
		request.PinPolicy = PinPreserve
	}
	var requests []projectRequest
	appendRequest := func(environment serverpkg.Environment, ecosystem catalog.Ecosystem, ref string, r document.Requirement) error {
		if r.State == document.RequirementEnabled && r.FilePattern != "" {
			if _, err := filepath.Match(r.FilePattern, ""); err != nil {
				return fmt.Errorf("%s: invalid file pattern %q: %w", ref, r.FilePattern, err)
			}
		}
		provider, project, err := document.ParseReference(ref)
		if err != nil {
			return err
		}
		key := projectKey{environment, ecosystem, provider, project}
		pin := previous.byReference[referenceKey{environment, ecosystem, ref}]
		if pin != nil {
			if _, exists := previous.byProject[key]; exists && project != pin.ProjectID {
				return fmt.Errorf("locked reference %q conflicts with project ID %q", ref, project)
			}
			key.project = pin.ProjectID
		} else {
			pin = previous.byProject[key]
		}
		if pin == nil && r.State == document.RequirementEnabled {
			key.project = ""
		}
		requests = append(requests, projectRequest{
			key:      key,
			display:  project,
			previous: pin,
			requirements: []document.RequirementBinding{
				{
					Reference:   ref,
					Requirement: r,
				},
			},
		})
		return nil
	}
	for _, ecosystem := range slices.Sorted(maps.Keys(d.Server.Packages)) {
		packages := d.Server.Packages[ecosystem]
		requests = slices.Grow(requests, len(packages))
		for _, ref := range slices.Sorted(maps.Keys(packages)) {
			if err := appendRequest(serverpkg.EnvironmentServer, ecosystem, ref, packages[ref]); err != nil {
				return nil, nil, err
			}
		}
	}
	if d.MCDR != nil {
		requests = slices.Grow(requests, len(d.MCDR.Packages))
		for _, ref := range slices.Sorted(maps.Keys(d.MCDR.Packages)) {
			if err := appendRequest(serverpkg.EnvironmentMCDR, catalog.EcosystemMCDR, ref, d.MCDR.Packages[ref]); err != nil {
				return nil, nil, err
			}
		}
	}
	for _, r := range requests {
		if r.key.environment == serverpkg.EnvironmentServer {
			if !SupportsPackages(target, r.key.ecosystem) {
				for _, req := range r.requirements {
					if req.State == document.RequirementEnabled {
						return nil, nil, fmt.Errorf("product %s cannot load %s packages", target.Product, r.key.ecosystem)
					}
				}
			}
		}
	}
	cache := request.Cache
	if cache == nil {
		cache = NewAnalysisCache()
	}
	cache.SeedPrevious(request.Previous, request.PreviousTarget, target)
	prefetch := newPrefetcher(ctx, request, cache)
	defer prefetch.close()
	s := packageSearch{
		request:    request,
		rules:      newModuleRules(target),
		previous:   previous,
		prefetch:   prefetch,
		candidates: make(map[projectKey][]upstream.Candidate),
		ledger:     newRejectionLedger(),
		chosen:     make(map[projectKey]*selection, len(requests)),
		native:     make(map[ModuleIdentity]projectKey, len(requests)),
		disabled:   make(map[projectKey][]document.RequirementBinding),
	}
	if request.Dependencies != DependenciesDeclaredOnly {
		s.locked = previous.lockedEdges(request.Previous, target)
	}
	logger.Info("resolve: resolving package requirements", "requests", len(requests))
	prefetch.prefetchRequests(requests, request.PinPolicy)
	// Resolve the active references before any branch can merge a spelling
	// into a dependency or use a pin belonging to another project.
	for i := range requests {
		r := &requests[i]
		if r.key.project != "" {
			s.ledger.noteDisplay(r.key, r.display)
			continue
		}
		key := r.listingKey()
		list, err := prefetch.list(ctx, key)
		if err != nil {
			return nil, nil, fmt.Errorf("%s:%s: %w", key.provider, r.display, err)
		}
		id, err := upstream.CandidateProjectID(key.provider, list)
		if err != nil {
			return nil, nil, fmt.Errorf("%s:%s: %w", key.provider, r.display, err)
		}
		if id == "" {
			s.ledger.noteDisplay(r.key, r.display)
			s.ledger.record(r.key, buildKey{}, RejectedEmpty{})
			s.ledger.markFailed(r.key)
			return nil, nil, s.ledger.summary(target.Minecraft, nil)
		}
		r.key.project = id
		s.ledger.noteDisplay(r.key, r.display)
		r.previous = previous.byProject[r.key]
		if _, cached := s.candidates[r.key]; !cached {
			s.cacheListing(*r, list, r.previous)
		}
	}
	// A disabled binding constrains no candidate. Carry it only if another
	// request actually selects its project, including a verified runtime edge.
	requests = slices.DeleteFunc(requests, func(r projectRequest) bool {
		if r.requirements[0].State != document.RequirementDisabled {
			return false
		}
		s.disabled[r.key] = append(s.disabled[r.key], r.requirements...)
		return true
	})
	failure := s.backtrack(ctx, requests)
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if failure != nil {
		_, limited := errors.AsType[*SearchLimitError](failure.cause)
		if s.settled == nil || (failure.aborted && !limited) {
			return nil, nil, s.failure(failure)
		}
		if limited || failure.unavailable != nil {
			s.warnings = append(s.warnings, fmt.Errorf(
				"search for a compatible selection was incomplete: %w", cmp.Or(failure.unavailable, failure.cause),
			))
		}
	}
	out := s.settled
	for i := range out {
		slices.SortFunc(out[i].Dependents(), func(a, b catalog.Ref) int {
			return cmp.Or(cmp.Compare(a.Provider, b.Provider), cmp.Compare(a.Name, b.Name))
		})
		s.reportChange(&out[i])
		p := &out[i]
		if p.Knowledge&upstream.KnowledgeCompatibilityUnknown != 0 &&
			(p.Provider == catalog.ProviderSpiget || p.Provider == catalog.ProviderHangar) {
			s.warnings = append(s.warnings, fmt.Errorf(
				"%s: no compatibility data for Minecraft %s", p.Filename, target.Minecraft,
			))
		}
	}
	logger.Info(
		"resolve: selected packages",
		"packages", len(out),
	)
	return out, s.warnings, nil
}

func (s *packageSearch) cacheListing(
	r projectRequest,
	list []upstream.Candidate,
	prior *document.Package,
) []upstream.Candidate {
	if s.request.PinPolicy != PinIgnore {
		list = appendLockedCandidate(list, prior)
	}
	list = orderCandidates(list, prior)
	s.candidates[r.key] = list
	s.ledger.setCandidates(r.key, len(list))
	return list
}

func (s *packageSearch) listCandidates(
	ctx context.Context,
	r projectRequest,
	prior *document.Package,
) ([]upstream.Candidate, error) {
	if list, ok := s.candidates[r.key]; ok {
		return list, nil
	}
	list, err := s.prefetch.list(ctx, r.key)
	if err != nil {
		// An eligible pin can still succeed. If it fails, the listing was
		// unavailable, not proof that the catalogue has no other build.
		locked, ok := LockedCandidate(prior)
		if !ok || s.request.PinPolicy == PinIgnore {
			return nil, err
		}
		locked.Knowledge |= upstream.KnowledgeCompatibilityUnknown
		s.ledger.setCandidates(r.key, 1)
		return []upstream.Candidate{locked}, err
	}
	id, err := upstream.CandidateProjectID(r.key.provider, list)
	if err != nil {
		return nil, err
	}
	if id != "" && id != r.key.project {
		return nil, fmt.Errorf("%s: expected project ID %q, got %q", r.key.provider, r.key.project, id)
	}
	return s.cacheListing(r, list, prior), nil
}

// serverModuleProblems keeps the module problems the server runtime itself
// answers. Only that runtime can satisfy such a requirement, so these stay
// fatal when package conflicts are accepted.
func serverModuleProblems(problems []ModuleProblem) []ModuleProblem {
	var fatal []ModuleProblem
	for _, problem := range problems {
		if problem.Server {
			fatal = append(fatal, problem)
		}
	}
	return fatal
}

// sortPackages orders packages by their persisted identity so validation
// reports findings in a stable order.
func sortPackages(packages []document.Package) {
	slices.SortFunc(packages, func(a, b document.Package) int {
		return cmp.Or(
			cmp.Compare(a.Environment, b.Environment),
			cmp.Compare(a.Ecosystem, b.Ecosystem),
			cmp.Compare(a.Provider, b.Provider),
			cmp.Compare(a.ProjectID, b.ProjectID),
		)
	})
}
