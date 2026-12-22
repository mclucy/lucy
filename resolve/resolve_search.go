package resolve

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/upstream"
)

type packageSearch struct {
	request      PackagesRequest
	previous     lockIndex
	locked       map[projectKey][]projectKey
	prefetch     *prefetcher
	candidates   map[projectKey][]upstream.Candidate
	disabled     map[projectKey][]document.RequirementBinding
	ledger       *rejectionLedger
	backtracks   int
	acquisitions acquisitionMemo

	// Only these two indexes change on descent and roll back on return.
	chosen map[projectKey]*selection
	native map[ModuleIdentity]nativeOwner

	settled  []document.Package
	warnings []error
	reported map[graphRejection]bool
	first    map[projectKey]rejectedSelection
}

type selection struct {
	pkg     document.Package
	role    upstream.FileRole
	buildID uint64
	// The original requester supplies context for backtracking diagnostics.
	parent projectKey
}

// A nil failure means success. A non-nil blockers set proves that keeping
// those choices is sufficient for failure. An empty set is intrinsic to the
// request; a nil set leaves the whole selection open to reconsideration.
// Unavailable evidence is never a proof of incompatibility.
type searchFailure struct {
	blockers    map[projectKey]bool
	cause       error
	unavailable error
	aborted     bool
}

func abortSearch(err error) *searchFailure {
	return &searchFailure{aborted: true, cause: err}
}

// combine eliminates the exhausted choice from its candidates' explanations.
// A single unscoped rejection prevents a jump on behalf of the whole request.
func (f *searchFailure) combine(key projectKey, child *searchFailure) {
	f.unavailable = cmp.Or(f.unavailable, child.unavailable)
	if child.cause != nil {
		if _, ok := errors.AsType[ModuleProblem](f.cause); !ok {
			f.cause = child.cause
		}
	}
	if child.blockers == nil {
		f.blockers = nil
	} else if f.blockers != nil {
		delete(child.blockers, key)
		maps.Copy(f.blockers, child.blockers)
	}
}

func (s *packageSearch) failure(f *searchFailure) error {
	if f.unavailable != nil {
		if _, ok := errors.AsType[ModuleProblem](f.cause); ok {
			return errors.Join(f.unavailable, f.cause)
		}
		return f.unavailable
	}
	if f.aborted {
		if _, ok := errors.AsType[*SearchLimitError](f.cause); !ok {
			return f.cause
		}
		summary := s.ledger.summary(s.request.Target.Minecraft, f.cause)
		if summary == nil {
			summary = &Failure{Minecraft: s.request.Target.Minecraft, Cause: f.cause}
		}
		summary.Aborted = true
		return summary
	}
	return resolutionFailure(s.ledger.summary(s.request.Target.Minecraft, f.cause), f.cause)
}

func (s *packageSearch) backtrack(ctx context.Context, pending []projectRequest) *searchFailure {
	if err := ctx.Err(); err != nil {
		return abortSearch(err)
	}
	s.request.Trace.state(len(s.chosen), len(pending))
	if len(pending) == 0 {
		graph, err := s.project()
		if err != nil {
			return &searchFailure{cause: err}
		}
		return s.resolveGraph(ctx, graph)
	}
	r, rest := pending[0], pending[1:]
	s.ledger.noteDisplay(r.key, r.display)
	prior, found := s.chosen[r.key]
	if !found {
		return s.choose(ctx, r, &alternatives{pending: rest})
	}
	// Two references can resolve to the same project. Recheck the second
	// selector against the original file role, including locked variants.
	selected := upstream.Candidate{Artifact: prior.pkg.Artifact, FileRole: prior.role, Channel: prior.pkg.Channel}
	decision, err := decideCandidate(selected, r)
	if err != nil {
		return abortSearch(err)
	}
	if !decision.eligible {
		s.reject(r, selected, decision.rejection)
		s.ledger.markFailed(r.key)
		blockers := map[projectKey]bool{r.key: true}
		if r.origin == originDependency {
			blockers[r.parent] = true
		}
		return &searchFailure{blockers: blockers}
	}
	if slices.Contains(prior.pkg.Requirements(), r.requirements[0]) {
		return s.backtrack(ctx, rest)
	}
	binding := prior.pkg.Binding
	prior.pkg.Binding = document.BindPackage(
		slices.Concat(prior.pkg.Requirements(), r.requirements),
		prior.pkg.Dependents(),
		prior.pkg.Demand(),
	)
	failure := s.backtrack(ctx, rest)
	prior.pkg.Binding = binding
	return failure
}

// Alternate projects for one missing module share a branch counter. Filters
// and unrelated bytes never enter the graph or consume the search budget.
type alternatives struct {
	pending []projectRequest
	tried   bool
	// Once a hint has proven a binding, a further missing module is the
	// actionable failure. Do not replace it with the original absence.
	rejection  error
	mismatches []supplierMismatch
}

type supplierMismatch struct {
	key     projectKey
	version string
	problem ModuleProblem
}

func (s *packageSearch) choose(ctx context.Context, r projectRequest, choices *alternatives) *searchFailure {
	prior := s.previous.pin(r)
	var pin upstream.Candidate
	var tryPin bool
	if s.request.PinPolicy == PinPrefer {
		var err error
		pin, tryPin, err = pinAccepts(prior, r)
		if err != nil {
			return abortSearch(err)
		}
		if tryPin {
			s.ledger.setCandidates(r.key, r.display, 1)
		}
	}
	failed := &searchFailure{blockers: make(map[projectKey]bool)}
	var list []upstream.Candidate
	pinTried := tryPin
	for listed := false; !listed || len(list) != 0; {
		if err := ctx.Err(); err != nil {
			return abortSearch(err)
		}
		var candidate upstream.Candidate
		if tryPin {
			candidate, tryPin = pin, false
		} else {
			if !listed {
				var err error
				list, err = s.listCandidates(ctx, r, prior)
				if err != nil && r.origin == originManifest {
					err = fmt.Errorf("%s:%s: %w", r.key.provider, r.display, err)
				}
				failed.unavailable = cmp.Or(failed.unavailable, err)
				if len(list) == 0 {
					if err == nil {
						s.ledger.record(r.key, r.display, "", RejectedEmpty{})
					}
					break
				}
				list = preferCandidates(list, r.requirements, r.releaseHints)
				listed = true
			}
			candidate, list = list[0], list[1:]
			if pinTried && repeatsTriedPin(candidate, pin) {
				continue
			}
		}
		decision, err := decideCandidate(candidate, r)
		if err != nil {
			return abortSearch(err)
		}
		if !decision.eligible {
			s.reject(r, candidate, decision.rejection)
			continue
		}
		analysis := s.prefetch.analyze(ctx, candidate, r.key.ecosystem)
		if analysis.fatal != nil {
			failed.unavailable = cmp.Or(failed.unavailable, analysis.fatal)
			continue
		}
		if analysis.descriptor != nil || len(analysis.modules) == 0 {
			loader := s.request.Target.DescriptorLoader(r.key.ecosystem)
			var cause error
			if analysis.descriptor != nil {
				cause = fmt.Errorf(
					"artifact %s has an unreadable %s descriptor: %w",
					candidate.Filename,
					loader,
					analysis.descriptor,
				)
			} else {
				cause = fmt.Errorf("artifact %s has no server-visible %s modules", candidate.Filename, loader)
			}
			failed.cause = cmp.Or(failed.cause, cause)
			s.reject(r, candidate, RejectedModules{Problem: ModuleProblem{Message: cause.Error()}})
			continue
		}
		candidate.Hashes, candidate.Modules = analysis.hashes, analysis.modules
		child := s.visit(ctx, r, candidate, choices)
		if child == nil || child.aborted {
			return child
		}
		if child.blockers != nil && !child.blockers[r.key] {
			// The conflicting selections precede this request. No build of
			// the request can change a single one of them.
			return child
		}
		if problem, ok := errors.AsType[ModuleProblem](child.cause); ok && problemKey(problem) != r.key {
			s.ledger.record(r.key, r.display, string(candidate.Version), RejectedNested{})
		}
		failed.combine(r.key, child)
	}
	if len(r.missing) == 0 {
		s.ledger.markFailed(r.key)
	}
	if r.origin == originDependency && failed.blockers != nil {
		// Even a project with no eligible builds can disappear when its
		// parent changes. It is not an impossible manifest requirement.
		failed.blockers[r.parent] = true
	}
	return failed
}

func (s *packageSearch) reject(r projectRequest, c upstream.Candidate, reason Rejection) {
	s.ledger.record(r.key, r.display, string(c.Version), reason)
	s.request.Trace.rejected(cmp.Or(r.display, r.key.project), string(c.Version), reason.Reason())
	s.request.Logger.Debug(
		"resolve: candidate rejected",
		"provider", r.key.provider,
		"project", r.key.project,
		"origin", r.origin.String(),
		"file", c.Filename,
		"reason", reason.Reason(),
	)
}

func (s *packageSearch) visit(
	ctx context.Context,
	r projectRequest,
	candidate upstream.Candidate,
	choices *alternatives,
) *searchFailure {
	requirements := r.requirements
	if disabled := s.disabled[r.key]; len(disabled) != 0 {
		requirements = slices.Concat(disabled, requirements)
	}
	var provisional []catalog.Ref
	if len(r.missing) != 0 {
		provisional = []catalog.Ref{r.parent.ref()}
	}
	pkg := document.Package{
		Environment:  r.key.environment,
		Ecosystem:    r.key.ecosystem,
		Artifact:     candidate.Artifact,
		Binding:      document.BindPackage(requirements, provisional, document.DependencyRequired),
		Dependencies: candidate.Dependencies,
		Knowledge:    candidate.Knowledge,
		Channel:      candidate.Channel,
	}
	claims, other, duplicate := claimNativeModules(s.native, r.key, pkg, s.request.Target)
	if duplicate != nil {
		problem := ModuleProblem{
			Environment: pkg.Environment,
			Ecosystem:   pkg.Ecosystem,
			Provider:    pkg.Provider,
			ProjectID:   pkg.ProjectID,
			Filename:    pkg.Filename,
			Message:     duplicate.Error(),
			cause:       duplicate,
		}
		if len(r.missing) == 0 {
			s.recordProblem(r.key, string(pkg.Version), problem)
			s.remember(other, string(s.chosen[other].pkg.Version), problem)
		}
		return &searchFailure{blockers: map[projectKey]bool{r.key: true, other: true}, cause: problem}
	}
	choice := selection{pkg: pkg, role: candidate.FileRole}
	if len(r.missing) != 0 {
		choice.parent = r.parent
	}
	s.chosen[r.key] = &choice
	defer func() {
		delete(s.chosen, r.key)
		for _, key := range claims {
			delete(s.native, key)
		}
	}()

	var graph projectedGraph
	var state string
	if len(r.missing) != 0 {
		var err error
		graph, err = s.project()
		if err != nil {
			return &searchFailure{cause: err}
		}
		if !graph.supplies(r) {
			if mismatch := graph.supplyMismatch(r); mismatch != nil {
				choices.mismatches = append(choices.mismatches, supplierMismatch{
					key: r.key, version: string(candidate.Version), problem: *mismatch,
				})
			}
			return &searchFailure{}
		}
	}
	next := choices.pending
	if s.request.Dependencies == DependenciesOptional {
		if optional := s.dependencies(r.key, nil); len(optional) != 0 {
			s.prefetch.prefetchRequests(optional, s.previous, s.request.PinPolicy)
			next = slices.Concat(next, optional)
		}
	}
	if len(r.missing) != 0 && len(next) == 0 {
		state = s.acquisitions.key(graph.packages, s.chosen)
		if prior, ok := s.acquisitions.failed[state]; ok {
			choices.rejection = cmp.Or(choices.rejection, prior.cause)
			return &searchFailure{cause: prior.cause, unavailable: prior.unavailable}
		}
	}
	if choices.tried {
		s.backtracks++
		if s.backtracks > backtrackLimit {
			return abortSearch(&SearchLimitError{Attempts: backtrackLimit})
		}
	}
	choices.tried = true
	s.request.Logger.Debug(
		"resolve: candidate selected",
		"provider", r.key.provider,
		"project", r.key.project,
		"file", candidate.Filename,
		"modules", len(candidate.Modules),
	)
	s.request.Trace.selected(cmp.Or(r.display, r.key.project), string(candidate.Version))
	if len(r.missing) == 0 {
		return s.backtrack(ctx, next)
	}
	var failure *searchFailure
	if len(next) == 0 {
		s.request.Trace.state(len(s.chosen), 0)
		failure = s.resolveGraph(ctx, graph)
	} else {
		failure = s.backtrack(ctx, next)
	}
	if failure != nil {
		choices.rejection = cmp.Or(choices.rejection, failure.cause)
		if state != "" && !failure.aborted {
			s.acquisitions.failed[state] = acquisitionFailure{
				cause: failure.cause, unavailable: failure.unavailable,
			}
		}
	}
	return failure
}

type projectedGraph struct {
	packages []document.Package
	problems []ModuleProblem
	required [][]int
}

func (s *packageSearch) project() (projectedGraph, error) {
	packages := make([]document.Package, 0, len(s.chosen))
	var required [][]int
	for _, selected := range s.chosen {
		packages = append(packages, selected.pkg)
		if selected.parent.project != "" && required == nil {
			required = make([][]int, len(s.chosen))
		}
	}
	sortPackages(packages)
	projected, problems, err := evaluateModules(packages, s.request.Target, required)
	return projectedGraph{packages: projected, problems: problems, required: required}, err
}

// A native module can displace a bundled one. Keep the earlier supplier only
// if an enabled declaration still reaches it through required loader edges.
func (g projectedGraph) allReachable() bool {
	if g.required == nil {
		return true
	}
	seen := make([]bool, len(g.packages))
	queue := make([]int, 0, len(g.packages))
	for i := range g.packages {
		for _, r := range g.packages[i].Requirements() {
			if r.State == document.RequirementEnabled {
				seen[i] = true
				queue = append(queue, i)
				break
			}
		}
	}
	for i := 0; i < len(queue); i++ {
		for _, supplier := range g.required[queue[i]] {
			if !seen[supplier] {
				seen[supplier] = true
				queue = append(queue, supplier)
			}
		}
	}
	return len(queue) == len(g.packages)
}

// A hint is not a requirement. Only a binding of a previously unsatisfied
// declaration to the candidate can admit it (including aliases and any-of).
func (g projectedGraph) supplies(r projectRequest) bool {
	var parent, supplier *document.Package
	for i := range g.packages {
		p := &g.packages[i]
		switch packageKey(p) {
		case r.parent:
			parent = p
		case r.key:
			supplier = p
		}
	}
	if !slices.Contains(supplier.Dependents(), r.parent.ref()) {
		return false
	}
	for _, m := range parent.Modules {
		for _, problem := range r.missing {
			if len(problem.Missing) == 0 || m.ID != problem.RequiredBy || problem.dependencyIndex >= len(m.Dependencies) {
				continue
			}
			dep := &m.Dependencies[problem.dependencyIndex]
			if dep.ID != problem.Dependency || dep.Provider != r.key.provider || dep.ProjectID != r.key.project {
				continue
			}
			if slices.ContainsFunc(supplier.Modules, func(m catalog.DescriptorModule) bool {
				return m.ID == dep.ModuleID
			}) {
				return true
			}
		}
	}
	return false
}

// An unrelated hint is not evidence. Only a previously absent requirement
// that now has a version can explain why this supplier was rejected.
func (g projectedGraph) supplyMismatch(r projectRequest) *ModuleProblem {
	for i := range g.problems {
		p := &g.problems[i]
		if p.Selected == "" || p.Server || problemKey(*p) != r.parent {
			continue
		}
		for _, before := range r.missing {
			if before.Selected == "" && len(before.Missing) > 0 &&
				before.RequiredBy == p.RequiredBy && before.dependencyIndex == p.dependencyIndex &&
				before.Dependency == p.Dependency {
				return p
			}
		}
	}
	return nil
}

func (s *packageSearch) resolveGraph(ctx context.Context, graph projectedGraph) *searchFailure {
	if err := ctx.Err(); err != nil {
		return abortSearch(err)
	}
	if !graph.allReachable() {
		return &searchFailure{}
	}
	rejected := graph.problems
	if s.request.Strictness == StrictnessAcceptPackageConflicts {
		rejected = serverModuleProblems(rejected)
	}
	blockers := graphBlockers(rejected)
	needFallback := s.request.Strictness == StrictnessAcceptBroken && s.settled == nil
	if s.request.Dependencies != DependenciesDeclaredOnly && len(graph.problems) != 0 &&
		(blockers == nil || needFallback) {
		failure := s.acquire(ctx, graph.problems)
		if failure == nil || failure.aborted || failure.unavailable != nil {
			return failure
		}
		if failure.cause != nil && len(rejected) != 0 && blockers == nil {
			return failure
		}
	}
	if len(rejected) == 0 {
		s.settled = graph.packages
		s.warnings = problemErrors(graph.problems)
		return nil
	}
	if s.request.Strictness == StrictnessAcceptBroken && s.settled == nil {
		// The projection and the branch bindings are immutable. Preserve the
		// first expanded graph while searching for a clean alternative.
		s.settled = graph.packages
		s.warnings = problemErrors(rejected)
	}
	for _, problem := range rejected {
		key := problemKey(problem)
		s.recordProblem(key, string(s.chosen[key].pkg.Version), problem)
		if other := problem.fixedProvider; other != nil {
			s.remember(*other, string(s.chosen[*other].pkg.Version), problem)
		}
	}
	return &searchFailure{blockers: blockers, cause: errors.Join(problemErrors(rejected)...)}
}

// Try every parent's evidence, not only the first unresolved module. A later
// acquisition can supply several modules, including one with no hints at all.
func (s *packageSearch) acquire(ctx context.Context, problems []ModuleProblem) *searchFailure {
	choices := &alternatives{}
	failed := &searchFailure{}
	for len(problems) != 0 {
		parent := problemKey(problems[0])
		end := 1
		for end < len(problems) && problemKey(problems[end]) == parent {
			end++
		}
		group := problems[:end]
		problems = problems[end:]
		missing := slices.IndexFunc(group, func(p ModuleProblem) bool { return len(p.Missing) != 0 })
		if missing < 0 {
			continue
		}
		for _, hint := range s.dependencies(parent, group) {
			failure := s.choose(ctx, hint, choices)
			if failure == nil || failure.aborted {
				return failure
			}
			if failure.unavailable != nil && failed.unavailable == nil {
				failed.unavailable = fmt.Errorf(
					"checking %s for %s required by %s: %w",
					hint.key.ref(),
					strings.Join(group[missing].Missing, " or "),
					group[missing].RequiredBy,
					failure.unavailable,
				)
			}
		}
	}
	failed.cause = choices.rejection
	if failed.cause == nil && len(choices.mismatches) != 0 && s.request.Strictness != StrictnessAcceptBroken {
		for _, mismatch := range choices.mismatches {
			s.ledger.recordMismatch(mismatch.key, mismatch.version, mismatch.problem)
		}
		failed.cause = choices.mismatches[0].problem
	}
	return failed
}

func problemKey(p ModuleProblem) projectKey {
	return projectKey{p.Environment, p.Ecosystem, p.Provider, p.ProjectID}
}

// One fixed contradiction suffices. A missing module is not one: an alternate
// build of another root might provide it, even without a catalogue edge.
func graphBlockers(problems []ModuleProblem) map[projectKey]bool {
	for _, p := range problems {
		if p.fixedRuntime {
			return map[projectKey]bool{problemKey(p): true}
		}
		if p.fixedProvider != nil {
			return map[projectKey]bool{problemKey(p): true, *p.fixedProvider: true}
		}
	}
	return nil
}

type graphRejection struct {
	key                    projectKey
	requiredBy, dependency string
	constraint, selected   string
	missing                string
}

type rejectedSelection struct {
	version string
	problem ModuleProblem
}

func (s *packageSearch) recordProblem(key projectKey, version string, problem ModuleProblem) {
	display := cmp.Or(s.ledger.displayFor(key), key.project)
	s.ledger.recordModule(key, display, version, problem)
	s.ledger.markFailed(key)
	s.remember(key, version, problem)
	if s.request.Trace.ModuleRejected == nil {
		return
	}
	if s.reported == nil {
		s.reported = make(map[graphRejection]bool)
	}
	rejection := graphRejection{
		key:        key,
		requiredBy: problem.RequiredBy,
		dependency: problem.Dependency,
		constraint: problem.Constraint,
		selected:   problem.Selected,
		missing:    strings.Join(problem.Missing, "\x00"),
	}
	if !s.reported[rejection] {
		s.reported[rejection] = true
		s.request.Trace.moduleRejected(display, version, problem)
	}
}

func (s *packageSearch) remember(key projectKey, version string, problem ModuleProblem) {
	if s.request.Trace.SelectionChanged == nil {
		return
	}
	if s.first == nil {
		s.first = make(map[projectKey]rejectedSelection)
	}
	if _, known := s.first[key]; !known {
		s.first[key] = rejectedSelection{version: version, problem: problem}
	}
	if choice := s.chosen[key]; choice != nil && choice.parent.project != "" {
		s.remember(choice.parent, string(s.chosen[choice.parent].pkg.Version), problem)
	}
}

func (s *packageSearch) reportChange(p *document.Package) {
	key := packageKey(p)
	if first, ok := s.first[key]; ok && first.version != string(p.Version) {
		s.request.Trace.selectionChanged(
			cmp.Or(s.ledger.displayFor(key), p.ProjectID),
			first.version,
			string(p.Version),
			first.problem,
		)
	}
}
