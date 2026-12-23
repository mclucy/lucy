package resolve

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"iter"
	"maps"
	"slices"
	"strings"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/upstream"
)

type packageSearch struct {
	rules        moduleRules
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
	native map[ModuleIdentity]projectKey

	settled  []document.Package
	warnings []error
	first    map[projectKey]rejectedSelection
}

type selection struct {
	pkg     document.Package
	role    upstream.FileRole
	buildID uint64
	claims  []ModuleIdentity
	// The original requester may no longer be in the projected graph.
	parent *selection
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
	prior, found := s.chosen[r.key]
	if !found {
		return s.choose(ctx, r, rest)
	}
	return s.reuse(ctx, r, rest, prior)
}

func (s *packageSearch) reuse(
	ctx context.Context, r projectRequest, rest []projectRequest, prior *selection,
) *searchFailure {
	// Two references can resolve to the same project. Recheck the second
	// selector against the original file role, including locked variants.
	selected := upstream.Candidate{Artifact: prior.pkg.Artifact, FileRole: prior.role, Channel: prior.pkg.Channel}
	if rejection := decideCandidate(selected, r); rejection != nil {
		s.reject(r, selected, rejection)
		s.ledger.markFailed(r.key)
		blockers := map[projectKey]bool{r.key: true}
		if r.parent.project != "" {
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
	tried bool
	// Once a hint has proven a binding, a further missing module is the
	// actionable failure. Do not replace it with the original absence.
	rejection  error
	mismatches []supplierMismatch
}

type supplierMismatch struct {
	key     projectKey
	build   buildKey
	problem ModuleProblem
}

// builds yields analyzed files lazily so an accepted pin needs no listing.
func (s *packageSearch) builds(ctx context.Context, r projectRequest, failed *searchFailure) iter.Seq[upstream.Candidate] {
	return func(yield func(upstream.Candidate) bool) {
		try := func(candidate upstream.Candidate) bool {
			if err := ctx.Err(); err != nil {
				*failed = *abortSearch(err)
				return false
			}
			if rejection := decideCandidate(candidate, r); rejection != nil {
				s.reject(r, candidate, rejection)
				return true
			}
			analysis := s.prefetch.analyze(ctx, candidate, r.key.ecosystem)
			if analysis.fatal != nil {
				failed.unavailable = cmp.Or(failed.unavailable, analysis.fatal)
				return true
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
				return analysis.descriptor != nil || len(r.missing) == 0
			}
			candidate.Hashes, candidate.Modules = analysis.hashes, analysis.modules
			return yield(candidate)
		}
		prior := r.previous
		var pin upstream.Candidate
		var pinned bool
		if s.request.PinPolicy == PinPrefer {
			pin, pinned = pinAccepts(r)
			if pinned {
				s.ledger.setCandidates(r.key, 1)
				if !try(pin) {
					return
				}
			}
		}
		list, err := s.listCandidates(ctx, r, prior)
		if err != nil {
			if r.parent.project == "" {
				err = fmt.Errorf("%s:%s: %w", r.key.provider, r.display, err)
			}
			failed.unavailable = cmp.Or(failed.unavailable, err)
		} else if len(list) == 0 {
			s.ledger.record(r.key, buildKey{}, RejectedEmpty{})
		}
		for _, candidate := range preferCandidates(list, r.requirements, r.releaseHints) {
			if pinned && repeatsTriedPin(candidate, pin) {
				continue
			}
			if !try(candidate) {
				return
			}
		}
	}
}

func (s *packageSearch) choose(ctx context.Context, r projectRequest, rest []projectRequest) *searchFailure {
	failed := &searchFailure{blockers: make(map[projectKey]bool)}
	tried := false
	for candidate := range s.builds(ctx, r, failed) {
		child := s.place(r, candidate)
		if child == nil {
			if child = s.selectBuild(r, candidate, &tried); child == nil {
				child = s.backtrack(ctx, s.withOptional(r.key, rest))
			}
			s.remove(r.key)
		}
		if child == nil || child.aborted {
			return child
		}
		if child.blockers != nil && !child.blockers[r.key] {
			// The conflicting selections precede this request. No build of
			// the request can change a single one of them.
			return child
		}
		if problem, ok := errors.AsType[ModuleProblem](child.cause); ok && problemKey(problem) != r.key {
			s.ledger.record(r.key, buildOf(&candidate.Artifact), RejectedNested{})
		}
		failed.combine(r.key, child)
	}
	s.ledger.markFailed(r.key)
	if r.parent.project != "" && failed.blockers != nil {
		// Even a project with no eligible builds can disappear when its
		// parent changes. It is not an impossible manifest requirement.
		failed.blockers[r.parent] = true
	}
	return failed
}

func (s *packageSearch) reject(r projectRequest, c upstream.Candidate, reason Rejection) {
	s.ledger.record(r.key, buildOf(&c.Artifact), reason)
	s.request.Trace.rejected(cmp.Or(r.display, r.key.project), string(c.Version), reason.Reason())
	s.request.Logger.Debug(
		"resolve: candidate rejected",
		"provider", r.key.provider,
		"project", r.key.project,
		"parent", r.parent.project,
		"file", c.Filename,
		"reason", reason.Reason(),
	)
}

func (s *packageSearch) place(r projectRequest, candidate upstream.Candidate) *searchFailure {
	implicit := len(r.requirements) == 0
	requirements := r.requirements
	if disabled := s.disabled[r.key]; len(disabled) != 0 {
		requirements = slices.Concat(disabled, requirements)
	}
	var provisional []catalog.Ref
	if implicit {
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
	if duplicate != "" {
		problem := duplicateNativeModule(duplicate, &pkg, &s.chosen[other].pkg, s.request.Manifest)
		if implicit {
			s.noteSupplierConflict(r, pkg.Modules, other)
		} else {
			s.recordProblem(r.key, buildOf(&pkg.Artifact), problem)
			s.remember(other, string(s.chosen[other].pkg.Version), problem)
		}
		return &searchFailure{blockers: map[projectKey]bool{r.key: true, other: true}, cause: problem}
	}
	choice := selection{pkg: pkg, role: candidate.FileRole, claims: claims}
	if implicit {
		choice.parent = s.chosen[r.parent]
	}
	s.chosen[r.key] = &choice
	return nil
}

func (s *packageSearch) remove(project projectKey) {
	for _, key := range s.chosen[project].claims {
		delete(s.native, key)
	}
	delete(s.chosen, project)
}

func (s *packageSearch) withOptional(parent projectKey, pending []projectRequest) []projectRequest {
	if s.request.Dependencies == DependenciesOptional {
		if optional := s.dependencies(parent, nil); len(optional) != 0 {
			s.prefetch.prefetchRequests(optional, s.request.PinPolicy)
			return slices.Concat(pending, optional)
		}
	}
	return pending
}

func (s *packageSearch) tryHint(ctx context.Context, r projectRequest, choices *alternatives) *searchFailure {
	failed := &searchFailure{}
	first := true
	for candidate := range s.builds(ctx, r, failed) {
		if first && s.declaredNeed(r, candidate.Modules) == nil {
			break
		}
		first = false
		child := s.place(r, candidate)
		if child != nil {
			continue
		}
		child = s.trySupplier(ctx, r, candidate, choices)
		s.remove(r.key)
		if child == nil || child.aborted {
			return child
		}
		failed.unavailable = cmp.Or(failed.unavailable, child.unavailable)
		if child.blockers != nil && !child.blockers[r.key] {
			break
		}
	}
	return failed
}

func (s *packageSearch) trySupplier(
	ctx context.Context,
	r projectRequest,
	candidate upstream.Candidate,
	choices *alternatives,
) *searchFailure {
	graph, err := s.project()
	if err != nil {
		return &searchFailure{cause: err}
	}
	if !graph.supplies(r) {
		if mismatch := graph.supplyMismatch(r); mismatch != nil {
			choices.mismatches = append(choices.mismatches, supplierMismatch{
				key: r.key, build: buildOf(&candidate.Artifact), problem: *mismatch,
			})
		}
		return &searchFailure{}
	}
	if s.request.Strictness == StrictnessStrict && len(r.missing) > 0 {
		for _, problem := range graph.problems {
			if problem.fixedProvider == nil {
				continue
			}
			a, b := problemKey(problem), *problem.fixedProvider
			if b == r.key {
				a, b = b, a
			}
			if a == r.key && s.noteSupplierConflict(r, candidate.Modules, b) {
				return &searchFailure{}
			}
		}
	}
	next := s.withOptional(r.key, nil)
	var state string
	if len(next) == 0 {
		state = s.acquisitions.key(graph.packages, s.chosen)
		if prior, ok := s.acquisitions.failed[state]; ok {
			choices.rejection = cmp.Or(choices.rejection, prior.cause)
			return &searchFailure{cause: prior.cause, unavailable: prior.unavailable}
		}
	}
	if failure := s.selectBuild(r, candidate, &choices.tried); failure != nil {
		return failure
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

func (s *packageSearch) selectBuild(r projectRequest, candidate upstream.Candidate, tried *bool) *searchFailure {
	if *tried {
		s.backtracks++
		if s.backtracks > backtrackLimit {
			return abortSearch(&SearchLimitError{Attempts: backtrackLimit})
		}
	}
	*tried = true
	s.request.Logger.Debug(
		"resolve: candidate selected",
		"provider", r.key.provider,
		"project", r.key.project,
		"file", candidate.Filename,
		"modules", len(candidate.Modules),
	)
	s.request.Trace.selected(cmp.Or(r.display, r.key.project), string(candidate.Version))
	return nil
}

type projectedGraph struct {
	packages []document.Package
	problems []ModuleProblem
	required [][]int
}

func (s *packageSearch) project() (projectedGraph, error) {
	packages := make([]document.Package, 0, len(s.chosen))
	for _, selected := range s.chosen {
		packages = append(packages, selected.pkg)
	}
	sortPackages(packages)
	return s.rules.evaluate(packages)
}

// A nil mask means every file is reachable from an enabled declaration.
func (g projectedGraph) reachable() []bool {
	if g.required == nil {
		return nil
	}
	seen := make([]bool, len(g.packages))
	queue := make([]int, 0, len(g.packages))
	for i := range g.packages {
		if g.packages[i].Root() {
			seen[i] = true
			queue = append(queue, i)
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
	if len(queue) == len(g.packages) {
		return nil
	}
	return seen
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
	if len(r.missing) == 0 {
		return true
	}
	for _, m := range parent.Modules {
		for _, problem := range r.missing {
			if !problem.acquirable() || m.ID != problem.RequiredBy || problem.dependencyIndex >= len(m.Dependencies) {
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
	if keep := graph.reachable(); keep != nil {
		return s.resolveReachable(ctx, graph, keep)
	}
	return s.resolveSelection(ctx, graph)
}

// A supplier can displace its own requester. Release the requester's
// identities on this branch, but keep them reserved for sibling choices.
func (s *packageSearch) resolveReachable(ctx context.Context, graph projectedGraph, keep []bool) *searchFailure {
	chosen, native := s.chosen, s.native
	s.chosen, s.native = maps.Clone(chosen), maps.Clone(native)
	defer func() { s.chosen, s.native = chosen, native }()

	for ; keep != nil; keep = graph.reachable() {
		packages := graph.packages[:0]
		for i, selected := range keep {
			key := packageKey(&graph.packages[i])
			if !selected {
				s.remove(key)
			} else {
				packages = append(packages, s.chosen[key].pkg)
			}
		}
		var err error
		graph, err = s.rules.evaluate(packages)
		if err != nil {
			return &searchFailure{cause: err}
		}
	}
	// A released project can be acquired again. Revisiting this same
	// selection before it returns would repeat the same search.
	state := s.acquisitions.key(graph.packages, s.chosen)
	if prior, seen := s.acquisitions.failed[state]; seen {
		return &searchFailure{cause: prior.cause, unavailable: prior.unavailable}
	}
	s.acquisitions.failed[state] = acquisitionFailure{}
	defer delete(s.acquisitions.failed, state)
	return s.resolveSelection(ctx, graph)
}

func (s *packageSearch) resolveSelection(ctx context.Context, graph projectedGraph) *searchFailure {
	if s.request.PinPolicy == PinPrefer && len(s.locked) != 0 {
		if result, done := s.retain(ctx, graph); done {
			return result
		}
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
	for i := range rejected {
		problem := &rejected[i]
		key := problemKey(*problem)
		if s.request.Dependencies == DependenciesOptional {
			problem.Optional = s.optionalProject(key) ||
				problem.fixedProvider != nil && s.optionalProject(*problem.fixedProvider)
		}
		s.recordProblem(key, buildOf(&s.chosen[key].pkg.Artifact), *problem)
		if other := problem.fixedProvider; other != nil {
			s.remember(*other, string(s.chosen[*other].pkg.Version), *problem)
		}
	}
	return &searchFailure{blockers: blockers, cause: errors.Join(problemErrors(rejected)...)}
}

// Try every parent's evidence, not only the first unresolved module. A later
// acquisition can supply several modules, including one with no hints at all.
func (s *packageSearch) acquire(ctx context.Context, problems []ModuleProblem) *searchFailure {
	var hints []projectRequest
	for len(problems) != 0 {
		parent := problemKey(problems[0])
		end := 1
		for end < len(problems) && problemKey(problems[end]) == parent {
			end++
		}
		group := problems[:end]
		problems = problems[end:]
		missing := slices.IndexFunc(group, ModuleProblem.acquirable)
		if missing < 0 {
			continue
		}
		hints = append(hints, s.dependencies(parent, group[missing:])...)
	}
	s.prefetch.prefetchRequests(hints, s.request.PinPolicy)
	choices := &alternatives{}
	failed := &searchFailure{}
	for _, hint := range hints {
		failure := s.tryHint(ctx, hint, choices)
		if failure == nil || failure.aborted {
			return failure
		}
		if failure.unavailable != nil && failed.unavailable == nil {
			problem := hint.missing[0]
			failed.unavailable = fmt.Errorf(
				"checking %s for %s required by %s: %w",
				hint.key.ref(),
				strings.Join(slices.Concat(problem.Missing, problem.bundled), " or "),
				problem.RequiredBy,
				failure.unavailable,
			)
		}
	}
	failed.cause = choices.rejection
	if failed.cause == nil && len(choices.mismatches) != 0 && s.request.Strictness != StrictnessAcceptBroken {
		for _, mismatch := range choices.mismatches {
			s.ledger.recordMismatch(mismatch.key, mismatch.build, mismatch.problem)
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

type rejectedSelection struct {
	version string
	problem ModuleProblem
}

func (s *packageSearch) optionalProject(key projectKey) bool {
	p := &s.chosen[key].pkg
	return p.Root() && len(declaredReferences(p, s.request.Manifest)) == 0
}

func (s *packageSearch) recordProblem(key projectKey, build buildKey, problem ModuleProblem) {
	first := s.ledger.record(key, build, RejectedModules{Problem: problem})
	s.ledger.markFailed(key)
	s.remember(key, build.version, problem)
	if first && s.request.Trace.ModuleRejected != nil {
		s.request.Trace.moduleRejected(s.ledger.displayFor(key), build.version, problem)
	}
}

func (s *packageSearch) remember(key projectKey, version string, problem ModuleProblem) {
	if s.request.Trace.SelectionChanged == nil {
		return
	}
	if s.first == nil {
		s.first = make(map[projectKey]rejectedSelection)
	}
	for choice := s.chosen[key]; ; choice = choice.parent {
		if _, known := s.first[key]; !known {
			s.first[key] = rejectedSelection{version: version, problem: problem}
		}
		if choice == nil || choice.parent == nil {
			return
		}
		key = packageKey(&choice.parent.pkg)
		version = string(choice.parent.pkg.Version)
	}
}

func (s *packageSearch) reportChange(p *document.Package) {
	key := packageKey(p)
	if first, ok := s.first[key]; ok && first.version != string(p.Version) {
		s.request.Trace.selectionChanged(
			s.ledger.displayFor(key),
			first.version,
			string(p.Version),
			first.problem,
		)
	}
}
