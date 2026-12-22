package resolve

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/upstream"

	serverpkg "github.com/mclucy/lucy/server"

	versionpkg "github.com/mclucy/lucy/version"
)

// Limit failed speculative selections while leaving successful visits and
// merges unbounded.
const backtrackLimit = 10000

// selectionState owns the branch-local graph of the package search: the
// chosen packages, the incompatibilities their metadata declares, and the
// packages an exact release demand pins. An artifact and its declarations
// form one selection, so the maps change together. Canonical identities,
// candidate lists, and artifact analysis are session-scoped caches and
// deliberately live outside this state.
type selectionState struct {
	chosen    map[projectKey]document.Package
	conflicts map[projectKey][]upstream.ProjectDependency
	pinned    map[projectKey]bool
}

// searchOutcome reports how exploring one branch of the search ended. A
// failure only this branch reaches leaves the enclosing requests free to try
// another candidate; a failure that holds in every branch stops the search.
type searchOutcome uint8

const (
	// branchFailed means the explored branch cannot settle. The enclosing
	// request may still try its next candidate.
	branchFailed searchOutcome = iota
	// graphSettled means the explored branch produced a complete selection.
	graphSettled
	// searchStopped means the search ended before it settled. Backtracking
	// would only repeat work no candidate choice changes.
	searchStopped
)

// selectionBranch records the entry one change replaced, so restore can put
// it back.
type selectionBranch struct {
	key          projectKey
	previous     document.Package
	hadPrevious  bool
	conflicts    []upstream.ProjectDependency
	hadConflicts bool
	pinned       bool
}

func newSelectionState() selectionState {
	return selectionState{
		chosen:    map[projectKey]document.Package{},
		conflicts: map[projectKey][]upstream.ProjectDependency{},
		pinned:    map[projectKey]bool{},
	}
}

func (s *selectionState) selection(key projectKey) (document.Package, bool) {
	p, ok := s.chosen[key]
	return p, ok
}

func (s *selectionState) install(
	key projectKey,
	p document.Package,
	declared []upstream.ProjectDependency,
	pinned bool,
) selectionBranch {
	branch := s.snapshot(key)
	s.chosen[key] = p
	if len(declared) > 0 {
		s.conflicts[key] = declared
	} else {
		delete(s.conflicts, key)
	}
	if pinned {
		s.pinned[key] = true
	} else {
		delete(s.pinned, key)
	}
	return branch
}

func (s *selectionState) remove(key projectKey) selectionBranch {
	branch := s.snapshot(key)
	delete(s.chosen, key)
	delete(s.conflicts, key)
	delete(s.pinned, key)
	return branch
}

func (s *selectionState) snapshot(key projectKey) selectionBranch {
	previous, hadPrevious := s.chosen[key]
	conflicts, hadConflicts := s.conflicts[key]
	return selectionBranch{
		key:          key,
		previous:     previous,
		hadPrevious:  hadPrevious,
		conflicts:    conflicts,
		hadConflicts: hadConflicts,
		pinned:       s.pinned[key],
	}
}

func (s *selectionState) restore(branch selectionBranch) {
	if branch.hadPrevious {
		s.chosen[branch.key] = branch.previous
	} else {
		delete(s.chosen, branch.key)
	}
	if branch.hadConflicts {
		s.conflicts[branch.key] = branch.conflicts
	} else {
		delete(s.conflicts, branch.key)
	}
	if branch.pinned {
		s.pinned[branch.key] = true
	} else {
		delete(s.pinned, branch.key)
	}
}

// restoreAll undoes branches in reverse order of their changes.
func (s *selectionState) restoreAll(branches []selectionBranch) {
	for i := len(branches) - 1; i >= 0; i-- {
		s.restore(branches[i])
	}
}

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

func (l lockIndex) pin(r projectRequest) *document.Package {
	if r.origin == originManifest {
		return r.previous
	}
	return l.byProject[r.key]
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
	return append(list, locked)
}

// repeatsTriedPin reports whether candidate repeats the locked artifact the pin
// branch already tried and carries no catalogue detail that could change the
// decision. Dependency expansion and provenance differences keep their branch.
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
		candidate.Knowledge == pin.Knowledge &&
		slices.Equal(candidate.Dependencies, pin.Dependencies)
}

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
	withOptional := request.Dependencies == DependenciesOptional
	expandDependencies := request.Dependencies != DependenciesDeclaredOnly
	pinPolicy := request.PinPolicy
	if withOptional && pinPolicy == PinPrefer {
		pinPolicy = PinPreserve
	}
	acceptBroken := request.Strictness == StrictnessAcceptBroken
	acceptPackageConflicts := request.Strictness == StrictnessAcceptPackageConflicts
	trace := request.Trace
	logRejected := func(r projectRequest, candidate upstream.Candidate, reason any) {
		logger.Debug(
			"resolve: candidate rejected",
			"provider", r.key.provider,
			"project", r.key.project,
			"origin", r.origin.String(),
			"candidate", candidate.Version,
			"file", candidate.Filename,
			"reason", reason,
		)
	}
	var requests []projectRequest
	appendRequest := func(environment serverpkg.Environment, ecosystem catalog.Ecosystem, ref string, r document.Requirement) error {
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
		var lookup catalog.Name
		if pin == nil && r.State == document.RequirementEnabled {
			lookup = catalog.Name(project)
			key.project = ""
		}
		requests = append(requests, projectRequest{
			key:      key,
			lookup:   lookup,
			display:  project,
			origin:   originManifest,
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
		for _, ref := range slices.Sorted(maps.Keys(packages)) {
			if err := appendRequest(serverpkg.EnvironmentServer, ecosystem, ref, packages[ref]); err != nil {
				return nil, nil, err
			}
		}
	}
	if d.MCDR != nil {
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
	candidates := map[projectKey][]upstream.Candidate{}
	state := newSelectionState()
	cache := request.Cache
	if cache == nil {
		cache = NewAnalysisCache()
	}
	cache.SeedPrevious(request.Previous, request.PreviousTarget, target)
	prefetch := newPrefetcher(ctx, request, cache, request.Listings)
	defer prefetch.close()
	attempts := 0
	backtracks := 0
	var pinnedEdges map[projectKey][]projectRequest
	if pinPolicy == PinPrefer && expandDependencies {
		pinnedEdges = previous.lockedEdges(requests, request.Previous)
	}
	prefetch.prefetchRequests(requests, previous, pinPolicy)
	native := make(map[moduleKey]nativeOwner)
	nonPrimary := make(map[projectKey]bool)
	// Bound selections cannot be superseded. Their order lets a backjump
	// skip later selections when an earlier one has a fixed runtime conflict.
	boundChoices := make(map[projectKey]int, len(requests))
	// Non-nil when the named decisions suffice to explain a failure.
	var blockers map[projectKey]bool
	var settled []document.Package
	var warnings []error
	var lastErr error
	ledger := newRejectionLedger()
	logger.Info(
		"resolve: resolving package requirements",
		"requests", len(requests),
	)
	// operational marks a failure that no candidate rejection explains, such as
	// a network or checksum error. It outranks the rejection summary.
	operational := false
	fail := func(err error, outcome searchOutcome) searchOutcome {
		lastErr = err
		operational = true
		return outcome
	}
	// hardFail records a failure scoped to the branch being explored. Another
	// candidate of an enclosing request may still settle a graph.
	hardFail := func(err error) searchOutcome { return fail(err, branchFailed) }
	// stop ends the search because no remaining candidate reaches a different
	// answer. Only a failure that holds in every branch qualifies: a cancelled
	// context, an exhausted search budget, or a manifest requirement that no
	// catalogue answer can satisfy. A dependency requirement exists only
	// because one parent candidate selected it, and another candidate of that
	// parent may not need the project at all, so its failures stay local.
	stop := func(err error) searchOutcome { return fail(err, searchStopped) }
	cacheListing := func(r projectRequest, list []upstream.Candidate, prior *document.Package) []upstream.Candidate {
		if pinPolicy != PinIgnore {
			list = appendLockedCandidate(list, prior)
		}
		list = orderCandidates(list, prior)
		candidates[r.key] = list
		ledger.setCandidates(r.key, r.display, len(list))
		return list
	}
	// Resolve the active references before any branch can merge a spelling
	// into a dependency or use a pin belonging to another project.
	for i := range requests {
		r := &requests[i]
		if r.lookup == "" {
			continue
		}
		if request.Candidates == nil {
			return nil, nil, errors.New("resolution requires a candidate source")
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
			ledger.record(r.key, r.display, "", RejectedEmpty{})
			ledger.markFailed(r.key)
			return nil, nil, ledger.summary(target.Minecraft, nil)
		}
		r.key.project, r.lookup = id, ""
		r.previous = previous.byProject[r.key]
		if _, cached := candidates[r.key]; !cached {
			cacheListing(*r, list, r.previous)
		}
	}
	listCandidates := func(r projectRequest, prior *document.Package) ([]upstream.Candidate, error) {
		if list, ok := candidates[r.key]; ok {
			return list, nil
		}
		list, err := prefetch.list(ctx, r.key)
		if err != nil {
			if pinPolicy == PinIgnore {
				return nil, err
			}
			locked, ok := LockedCandidate(prior)
			if !ok {
				return nil, err
			}
			logger.Debug(
				"resolve: catalogue failed; keeping locked file",
				"provider", r.key.provider,
				"project", r.key.project,
				"reason", err,
			)
			locked.Knowledge |= upstream.KnowledgeCompatibilityUnknown
			list = []upstream.Candidate{locked}
			candidates[r.key] = list
			ledger.setCandidates(r.key, r.display, len(list))
			return list, nil
		} else {
			id, err := upstream.CandidateProjectID(r.key.provider, list)
			if err != nil {
				return nil, err
			}
			if id != "" && id != r.key.project {
				return nil, fmt.Errorf("%s: expected project ID %q, got %q", r.key.provider, r.key.project, id)
			}
		}
		return cacheListing(r, list, prior), nil
	}
	var backtrack func([]projectRequest) searchOutcome
	backtrack = func(pending []projectRequest) searchOutcome {
		if err := ctx.Err(); err != nil {
			return stop(err)
		}
		attempts++
		trace.state(len(state.chosen), len(pending))
		if len(pending) == 0 {
			all := make([]document.Package, 0, len(state.chosen))
			for _, p := range state.chosen {
				if p.Filename != "" {
					all = append(all, p)
				}
			}
			sortPackages(all)
			problems, err := finalizeModules(all, target)
			if err != nil {
				logger.Debug(
					"resolve: settled graph invalid",
					"attempt", attempts,
					"reason", err,
				)
				return hardFail(err)
			}
			rejected := problems
			if acceptPackageConflicts {
				rejected = serverModuleProblems(problems)
			}
			if len(rejected) == 0 {
				settled = all
				warnings = nil
				if acceptPackageConflicts {
					warnings = packageConflictWarnings(all, state.conflicts)
				}
				if len(problems) != 0 {
					warnings = append(warnings, problemErrors(problems)...)
				}
				warnings = append(warnings, provenanceWarnings(all, target, expandDependencies)...)
				return graphSettled
			}
			reasons := problemErrors(rejected)
			// Keep the first broken graph, but continue looking for a graph
			// with no module problems in the same traversal.
			if acceptBroken && settled == nil {
				// Later branches may overwrite the backing arrays of these bindings.
				for i := range all {
					p := &all[i]
					p.CloneBinding()
					p.Modules = cloneModules(p.Modules)
				}
				settled = all
				warnings = append(reasons, provenanceWarnings(all, target, expandDependencies)...)
			}
			logger.Debug(
				"resolve: settled graph has module problems",
				"attempt", attempts,
				"reason", rejected[0],
			)
			lastErr = errors.Join(reasons...)
			var fixedOwner projectKey
			var firstChoice int
			for _, problem := range rejected {
				key := projectKey{
					problem.Environment,
					problem.Ecosystem,
					problem.Provider,
					problem.ProjectID,
				}
				display := cmp.Or(ledger.displayFor(key), problem.ProjectID)
				version := ""
				if owner, ok := state.selection(key); ok {
					version = string(owner.Version)
				}
				ledger.recordModule(key, display, version, problem)
				ledger.markFailed(key)
				if choice := boundChoices[key]; problem.fixedRuntime && choice > 0 &&
					(firstChoice == 0 || choice < firstChoice) {
					fixedOwner, firstChoice = key, choice
				}
			}
			if firstChoice != 0 {
				blockers = map[projectKey]bool{fixedOwner: true}
			}
			return branchFailed
		}
		r := pending[0]
		rest := pending[1:]
		// giveUp records the request-level failure that explains why this
		// branch cannot settle.
		giveUp := func() {
			if lastErr == nil {
				lastErr = fmt.Errorf("no candidate satisfies %s:%s", r.key.provider, r.key.project)
			}
			ledger.markFailed(r.key)
		}
		ledger.noteDisplay(r.key, r.display)
		dependencyDemand := r.dependencyOf.Name != ""
		active := len(r.requirements) == 0
		for _, req := range r.requirements {
			active = active || (req.State == document.RequirementEnabled)
		}
		// An artifact-less entry records only a disabled direct binding. When
		// something else in the graph needs the package, that demand outranks
		// the binding, so the artifact resolves instead of merging into a
		// package that no file can satisfy.
		if previous, ok := state.selection(r.key); ok &&
			(!active || previous.Artifact.Filename != "") {
			if active && len(r.requirements) != 0 {
				role := upstream.FilePrimary
				if nonPrimary[r.key] {
					role = upstream.FileAdditional
				}
				selected := upstream.Candidate{
					Artifact: previous.Artifact,
					Channel:  previous.Channel,
					FileRole: role,
				}
				decision, err := decideCandidate(selected, r)
				if err != nil {
					return hardFail(err)
				}
				if !decision.eligible {
					ledger.record(r.key, r.display, string(previous.Version), decision.rejection)
					trace.rejected(r.display, string(previous.Version), decision.reason())
					giveUp()
					return branchFailed
				}
			}
			requirements := append(previous.Requirements(), r.requirements...)
			sources, demand := previous.Dependents(), previous.Demand()
			if dependencyDemand {
				demand = document.DependencyRequired
				if !slices.Contains(sources, r.dependencyOf) {
					sources = append(sources, r.dependencyOf)
				}
			}
			previous.Binding = document.BindPackage(requirements, sources, demand)
			branch := state.install(
				r.key,
				previous,
				state.conflicts[r.key],
				state.pinned[r.key] || len(r.releaseHints) > 0,
			)
			if outcome := backtrack(rest); outcome != branchFailed {
				return outcome
			}
			state.restore(branch)
			logger.Debug(
				"resolve: backtracking requirement merge",
				"provider", r.key.provider,
				"project", r.key.project,
				"reason", "remaining requests failed after merge",
			)
			return branchFailed
		}
		if !active {
			p := document.Package{
				Environment: r.key.environment,
				Ecosystem:   r.key.ecosystem,
				Provider:    r.key.provider,
				ProjectID:   r.key.project,
				Binding:     document.BindPackage(r.requirements, nil, document.DependencyDormant),
			}
			branch := state.install(r.key, p, nil, false)
			if outcome := backtrack(rest); outcome != branchFailed {
				return outcome
			}
			state.restore(branch)
			return branchFailed
		}
		// A disabled direct binding may already hold an artifact-less entry
		// here, because a real demand outranks it. Selecting a file replaces
		// the entry, so the binding's requirements have to travel into the
		// selection and back out again when the selection does not resolve.
		var artifactless document.Package
		replacingArtifactless := false
		if prior, ok := state.selection(r.key); ok && prior.Artifact.Filename == "" {
			artifactless, replacingArtifactless = prior, true
		}
		prior := previous.pin(r)
		var pin upstream.Candidate
		var tryPin bool
		if pinPolicy == PinPrefer {
			var err error
			pin, tryPin, err = pinAccepts(prior, r)
			if err != nil {
				return hardFail(err)
			}
			if tryPin {
				ledger.setCandidates(r.key, r.display, 1)
			}
		}
		// eligible records that a candidate passed every check that depends
		// on the candidate alone (its filters, download, and descriptor), or
		// was rejected for a conflict with another selection. Without one, a
		// manifest request cannot settle under any other selection, so the
		// search stops instead of backtracking.
		eligible := false
		explained := r.origin == originManifest
		var causes map[projectKey]bool
		triedBranch := false
		descend := func(next []projectRequest) searchOutcome {
			if triedBranch {
				backtracks++
				if backtracks > backtrackLimit {
					return stop(&SearchLimitError{Attempts: backtrackLimit})
				}
			}
			triedBranch = true
			return backtrack(next)
		}
		var list []upstream.Candidate
		var triedPin upstream.Candidate
		pinTried := false
		for listed := false; tryPin || !listed || len(list) != 0; {
			if err := ctx.Err(); err != nil {
				return stop(err)
			}
			var candidate upstream.Candidate
			isPin := tryPin
			if isPin {
				candidate = pin
				tryPin = false
				triedPin, pinTried = pin, true
			} else {
				if !listed {
					if request.Candidates == nil {
						return stop(errors.New("resolution requires a candidate source"))
					}
					var err error
					list, err = listCandidates(r, prior)
					if err != nil {
						if r.origin == originManifest {
							return stop(fmt.Errorf("%s:%s: %w", r.key.provider, r.display, err))
						}
						return hardFail(err)
					}
					if len(list) == 0 {
						ledger.record(r.key, r.display, "", RejectedEmpty{})
						break
					}
					list = preferCandidates(list, r.requirements, r.releaseHints)
					listed = true
				}
				candidate, list = list[0], list[1:]
				// The pin branch replayed the lock's edges, so a catalogue
				// repeat only expands the same way when the lock records none.
				if pinTried && len(pinnedEdges[r.key]) == 0 &&
					repeatsTriedPin(candidate, triedPin) {
					continue
				}
			}
			decision, err := decideCandidate(candidate, r)
			if err != nil {
				return hardFail(err)
			}
			if !decision.eligible {
				ledger.record(r.key, r.display, string(candidate.Version), decision.rejection)
				trace.rejected(r.display, string(candidate.Version), decision.reason())
				logRejected(r, candidate, decision.reason())
				continue
			}
			if detail, conflicting := metadataConflict(candidate, r, state.chosen, state.conflicts); conflicting {
				if !acceptPackageConflicts {
					eligible = true
					explained = false
					rejection := RejectedMetadataConflict{Conflict: detail}
					reason := rejection.Reason()
					ledger.record(r.key, r.display, string(candidate.Version), rejection)
					trace.rejected(r.display, string(candidate.Version), reason)
					logRejected(r, candidate, reason)
					continue
				}
				logger.Debug(
					"resolve: metadata conflict accepted",
					"provider", r.key.provider,
					"project", r.key.project,
					"origin", r.origin.String(),
					"candidate", candidate.Version,
					"file", candidate.Filename,
					"conflict", detail,
				)
			}
			a := candidate.Artifact
			var modules []catalog.DescriptorModule
			descriptorLoader := target.DescriptorLoader(r.key.ecosystem)
			analysis := prefetch.analyze(ctx, candidate, r.key.ecosystem)
			if analysis.fatal != nil {
				if err := ctx.Err(); err != nil {
					return stop(err)
				}
				// The failure stays local: an untried candidate of this
				// request may still settle a graph.
				lastErr, operational = analysis.fatal, true
				explained = false
				continue
			}
			a.Hashes = analysis.hashes
			modules = analysis.modules
			if analysis.descriptor != nil || len(modules) == 0 {
				var message string
				if analysis.descriptor != nil {
					explained = false
					// A descriptor the reader cannot interpret is content
					// evidence, not an operational failure of the search.
					message = fmt.Sprintf(
						"artifact %s has an unreadable %s descriptor: %v",
						a.Filename,
						descriptorLoader,
						analysis.descriptor,
					)
					lastErr = analysis.descriptor
				} else {
					message = fmt.Sprintf(
						"artifact %s has no server-visible %s modules",
						a.Filename,
						descriptorLoader,
					)
					lastErr = errors.New(message)
				}
				ledger.record(
					r.key,
					r.display,
					string(candidate.Version),
					RejectedModules{Problem: ModuleProblem{Message: message}},
				)
				trace.rejected(r.display, string(candidate.Version), message)
				logRejected(r, candidate, message)
				continue
			}
			eligible = true
			a.Modules = modules
			requirements := r.requirements
			if replacingArtifactless {
				requirements = append(slices.Clone(artifactless.Requirements()), r.requirements...)
			}
			var dependencyOf []catalog.Ref
			if dependencyDemand {
				dependencyOf = []catalog.Ref{r.dependencyOf}
			}
			pkg := document.Package{
				Environment:  r.key.environment,
				Ecosystem:    r.key.ecosystem,
				Artifact:     a,
				Binding:      document.BindPackage(requirements, dependencyOf, document.DependencyRequired),
				Dependencies: candidate.Dependencies,
				Knowledge:    candidate.Knowledge,
				Channel:      candidate.Channel,
			}
			// Direct selections cannot be superseded. A duplicate between
			// two of them cannot be repaired by any remaining request.
			var claims []moduleKey
			if r.origin == originManifest {
				var duplicate error
				var other projectKey
				claims, other, duplicate = claimNativeModules(native, r.key, pkg, target)
				if duplicate != nil {
					if causes == nil {
						causes = make(map[projectKey]bool)
					}
					causes[other] = true
					lastErr = duplicate
					ledger.record(
						r.key,
						r.display,
						string(candidate.Version),
						RejectedModules{Problem: ModuleProblem{Message: duplicate.Error()}},
					)
					trace.rejected(r.display, string(candidate.Version), duplicate.Error())
					logger.Debug("resolve: duplicate native module", "reason", duplicate)
					continue
				}
			}
			// A pure dependency demand binds to a selected package that
			// answers every module identity of the candidate. The candidate
			// installs only when that substitution leaves no settled graph.
			if dependencyDemand && len(requirements) == 0 {
				var providerKey projectKey
				var ok bool
				if r.key.environment == serverpkg.EnvironmentServer {
					other := state.selectedRuntimeProject(target, r.key)
					if other != r.key && coversModules(target, state.chosen[other], pkg, maps.Values(state.chosen)) {
						providerKey, ok = other, true
					}
				}
				if !ok && len(r.releaseHints) == 0 {
					providerKey, ok = state.substitute(target, pkg)
				}
				if ok {
					provider, _ := state.selection(providerKey)
					branch := state.install(
						providerKey,
						withDependents(provider, dependencyOf),
						state.conflicts[providerKey],
						state.pinned[providerKey] || len(r.releaseHints) != 0,
					)
					logger.Debug(
						"resolve: dependency answered by provider",
						"provider", r.key.provider,
						"project", r.key.project,
						"answered-by", providerKey.project,
					)
					if outcome := descend(rest); outcome != branchFailed {
						return outcome
					}
					state.restore(branch)
					if blockers != nil && !blockers[r.key] {
						return branchFailed
					}
					blockers = nil
					explained = false
				}
			}
			branches := []selectionBranch{
				state.install(
					r.key,
					pkg,
					conflictDependencies(candidate),
					len(r.releaseHints) > 0,
				),
			}
			branches = append(branches, state.supersede(target, r.key)...)
			logger.Debug(
				"resolve: candidate selected",
				"provider", r.key.provider,
				"project", r.key.project,
				"candidate", candidate.Version,
				"file", candidate.Filename,
				"modules", len(modules),
			)
			trace.selected(r.display, string(candidate.Version))
			next := rest
			var learned []projectRequest
			wasNonPrimary := nonPrimary[r.key]
			if candidate.FileRole != upstream.FilePrimary || wasNonPrimary {
				nonPrimary[r.key] = candidate.FileRole != upstream.FilePrimary
			}
			if isPin && pinnedEdges != nil {
				next = append(next, pinnedEdges[r.key]...)
				learned = pinnedEdges[r.key]
			} else if expandDependencies {
				for _, dep := range candidate.Dependencies {
					if dep.Role == catalog.DependencyRequired || (withOptional && dep.Role == catalog.DependencyOptional) {
						var hints []releaseHint
						if dep.ReleaseID != "" {
							hints = append(hints, releaseHint{releaseID: dep.ReleaseID})
						}
						dependency := projectRequest{
							key: projectKey{
								r.key.environment,
								r.key.ecosystem,
								dep.Provider,
								dep.ProjectID,
							},
							origin:       originDependency,
							releaseHints: hints,
						}
						if dep.Role == catalog.DependencyRequired {
							dependency.dependencyOf = catalog.Ref{
								Provider: r.key.provider,
								Name:     catalog.Name(r.key.project),
							}
						}
						if dep.Role == catalog.DependencyOptional {
							dependency.requirements = []document.RequirementBinding{
								{
									Reference:   dep.Provider.String() + ":" + dep.ProjectID,
									Requirement: document.Requirement{Selector: versionpkg.Stable},
								},
							}
						}
						next = append(next, dependency)
						learned = append(learned, dependency)
					}
				}
			}
			prefetch.prefetchRequests(learned, previous, pinPolicy)
			if len(requirements) != 0 {
				boundChoices[r.key] = attempts
			}
			if outcome := descend(next); outcome != branchFailed {
				return outcome
			}
			if len(requirements) != 0 {
				delete(boundChoices, r.key)
			}
			if wasNonPrimary {
				nonPrimary[r.key] = true
			} else {
				delete(nonPrimary, r.key)
			}
			state.restoreAll(branches)
			for _, key := range claims {
				delete(native, key)
			}
			if blockers == nil {
				explained = false
			} else {
				if !blockers[r.key] {
					return branchFailed
				}
				delete(blockers, r.key)
				if causes == nil {
					causes = blockers
				} else {
					maps.Copy(causes, blockers)
				}
				blockers = nil
			}
			logger.Debug(
				"resolve: backtracking candidate",
				"provider", r.key.provider,
				"project", r.key.project,
				"candidate", candidate.Version,
				"reason", "nested resolution failed",
			)
			ledger.record(
				r.key,
				r.display,
				string(candidate.Version),
				RejectedNested{},
			)
		}
		giveUp()
		if !eligible && r.origin == originManifest {
			return searchStopped
		}
		if explained && causes != nil {
			blockers = causes
		}
		return branchFailed
	}
	finalFailure := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if operational {
			if limit, ok := errors.AsType[*SearchLimitError](lastErr); ok {
				// The search stopped early, so keep the rejection ledger the
				// command layer renders instead of the bare stop message.
				summary := ledger.summary(target.Minecraft, limit)
				if summary == nil {
					summary = &Failure{Minecraft: target.Minecraft}
				}
				summary.Cause = limit
				summary.Aborted = true
				return summary
			}
			return lastErr
		}
		return resolutionFailure(ledger.summary(target.Minecraft, lastErr), lastErr)
	}
	outcome := backtrack(requests)
	if outcome != graphSettled && (outcome == searchStopped || settled == nil || ctx.Err() != nil) {
		return nil, nil, finalFailure()
	}
	out := settled
	for i := range out {
		slices.SortFunc(out[i].Dependents(), func(a, b catalog.Ref) int {
			return cmp.Or(cmp.Compare(a.Provider, b.Provider), cmp.Compare(a.Name, b.Name))
		})
	}
	logger.Info(
		"resolve: selected packages",
		"packages", len(out),
	)
	return out, warnings, nil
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
