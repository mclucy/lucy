package resolve

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/server"
	versionpkg "github.com/mclucy/lucy/version"
)

// DuplicateModule identifies a native identity claimed by two packages.
type DuplicateModule struct {
	ID string
	// Roots lists enabled manifest references when both owners are direct.
	Roots []string
}

// A project can publish several releases or files with the same version label.
type buildKey struct {
	version, release, file string
}

func buildOf(a *catalog.Artifact) buildKey {
	return buildKey{version: string(a.Version), release: a.ReleaseID, file: cmp.Or(a.FileID, a.Filename)}
}

// ModuleProblem names the module requirement that a candidate cannot satisfy,
// together with the package that ships the module. The owner lets the failure
// ledger attribute the problem to the package that caused it instead of the
// last package that happened to be selected.
type ModuleProblem struct {
	Environment      server.Environment
	Ecosystem        catalog.Ecosystem
	Provider         catalog.Provider
	ProjectID        string
	Filename         string
	Duplicate        *DuplicateModule
	SupplierConflict *SupplierConflict
	// Optional marks a conflict involving an optional package.
	Optional bool
	// RequiredBy names the module that states the requirement, Dependency the
	// module it requires, and Constraint the range that Selected fails.
	RequiredBy string
	Dependency string
	Constraint string
	Selected   string
	// Missing lists absent alternatives of a required dependency. These are
	// module IDs from the descriptor, not upstream project references.
	Missing []string
	// Server marks a requirement the server itself answers.
	Server  bool
	Message string
	// A listed native supplier can replace a mismatched bundled version.
	bundled []string
	// fixedRuntime rules out this native module regardless of other modules.
	fixedRuntime bool
	// fixedProvider identifies the other native package in a conflict that
	// cannot change while both selected builds remain in the graph.
	fixedProvider *projectKey
	// dependencyIndex identifies the declaration within RequiredBy.
	dependencyIndex int
	// cause keeps the typed cause, so callers can tell an absent module from
	// a version mismatch without reading Message.
	cause error
}

func (p ModuleProblem) Error() string {
	if len(p.Missing) == 0 {
		return p.Message
	}
	return p.Message + "; add a compatible package that provides " + strings.Join(p.Missing, " or ")
}

func (p ModuleProblem) Unwrap() error { return p.cause }

func moduleProblem(
	owner *document.Package,
	requiredBy string,
	dependency catalog.DescriptorDependency,
	selected string,
	serverProvided bool,
	message string,
) ModuleProblem {
	return ModuleProblem{
		Environment: owner.Environment,
		Ecosystem:   owner.Ecosystem,
		Provider:    owner.Provider,
		ProjectID:   owner.ProjectID,
		Filename:    owner.Filename,
		RequiredBy:  requiredBy,
		Dependency:  dependency.ID,
		Constraint:  dependency.Constraint,
		Selected:    selected,
		Server:      serverProvided,
		Message:     message,
	}
}

// SearchLimitError reports that resolution stopped before it settled a graph.
// The failure it produces keeps the rejection ledger for the command layer.
type SearchLimitError struct {
	Attempts int
}

func (e *SearchLimitError) Error() string {
	return fmt.Sprintf(
		"package resolution exhausted its budget of %d speculative retries",
		e.Attempts,
	)
}

// Rejection names why one candidate was discarded. Each variant carries the
// detail its reason shows.
//
//sumtype:decl
type Rejection interface {
	isRejection()
	// Kind is the stable name of the rejection.
	Kind() string
	// Reason is the one-line explanation used in traces and failure summaries.
	Reason() string
	// priority orders the evidence in the summary.
	priority() int
}

// RejectedVersionMismatch reports a build that does not answer a selector.
type RejectedVersionMismatch struct{ Selector string }

// RejectedFilePattern reports a build whose filename does not match the
// requirement's pattern.
type RejectedFilePattern struct{ Pattern string }

// RejectedPrimaryFile reports a secondary file of a release that no
// requirement selects.
type RejectedPrimaryFile struct{}

// RejectedChannel reports a prerelease that a stable selector excludes.
type RejectedChannel struct{}

// RejectedModules reports a build the module graph rejects.
type RejectedModules struct{ Problem ModuleProblem }

// RejectedNested reports a dependency demand the search could not settle.
type RejectedNested struct{}

// RejectedEmpty reports a project with no published build for the target.
type RejectedEmpty struct{}

func (RejectedVersionMismatch) isRejection() {}
func (RejectedFilePattern) isRejection()     {}
func (RejectedPrimaryFile) isRejection()     {}
func (RejectedChannel) isRejection()         {}
func (RejectedModules) isRejection()         {}
func (RejectedNested) isRejection()          {}
func (RejectedEmpty) isRejection()           {}

func (RejectedVersionMismatch) Kind() string { return "version-mismatch" }
func (RejectedFilePattern) Kind() string     { return "file-pattern" }
func (RejectedPrimaryFile) Kind() string     { return "not-primary-file" }
func (RejectedChannel) Kind() string         { return "not-a-release" }
func (RejectedNested) Kind() string          { return "nested" }
func (RejectedEmpty) Kind() string           { return "empty" }

func (r RejectedModules) Kind() string {
	if r.Problem.Server {
		return "server"
	}
	return "modules"
}

func (r RejectedVersionMismatch) Reason() string { return "does not match " + r.Selector }
func (r RejectedFilePattern) Reason() string     { return "filename does not match " + r.Pattern }
func (RejectedPrimaryFile) Reason() string       { return "not the primary file" }
func (RejectedChannel) Reason() string           { return "not a release build" }
func (r RejectedModules) Reason() string         { return r.Problem.Message }
func (RejectedNested) Reason() string            { return "a required dependency could not be resolved" }
func (RejectedEmpty) Reason() string             { return "no published builds match this server" }

func (RejectedVersionMismatch) priority() int { return 1 }
func (RejectedFilePattern) priority() int     { return 1 }
func (RejectedPrimaryFile) priority() int     { return 1 }
func (RejectedChannel) priority() int         { return 1 }
func (RejectedNested) priority() int          { return 0 }
func (RejectedEmpty) priority() int           { return 2 }

func (r RejectedModules) priority() int {
	if r.Problem.Server {
		return 4
	}
	// A declared requirement explains more than an empty listing or an
	// unreadable descriptor encountered while looking for a provider.
	if r.Problem.RequiredBy != "" {
		return 3
	}
	return 2
}

// RejectionGroup aggregates identical rejections of one project's candidates.
type RejectionGroup struct {
	Rejection    Rejection
	Count        int
	FirstVersion string
	LastVersion  string
}

// Failure explains why a project could not be resolved. The command layer
// renders it; this type only carries facts.
type Failure struct {
	Project    string
	Provider   catalog.Provider
	ProjectID  string
	Minecraft  versionpkg.Version
	Ecosystem  catalog.Ecosystem
	Candidates int
	Groups     []RejectionGroup
	Cause      error
	// Aborted marks a search that stopped before it settled a graph.
	Aborted bool
}

// Error reports the failure on one line. It is the fallback for surfaces that
// do not render the grouped detail.
func (f *Failure) Error() string {
	if f == nil {
		return ""
	}
	if f.Aborted {
		if f.Cause != nil {
			return f.Cause.Error()
		}
		return "package resolution stopped before it settled"
	}
	var parts []string
	for _, group := range f.Groups {
		text := group.Rejection.Reason()
		if module, ok := group.Rejection.(RejectedModules); ok {
			text = module.Problem.Error()
		}
		if group.Count > 1 {
			text = fmt.Sprintf("%s (%d builds)", text, group.Count)
		}
		parts = append(parts, text)
	}
	message := fmt.Sprintf("no build of %s works on this server", f.Project)
	if len(parts) > 0 {
		message += ": " + strings.Join(parts, "; ")
	}
	return message
}

func (f *Failure) Unwrap() error { return f.Cause }

type rejectionKey struct {
	kind   string
	detail string
}

type rejectionGroup struct {
	RejectionGroup
	builds map[buildKey]struct{}
}

type projectLedger struct {
	// A project can reject builds on the way to a successful selection.
	failed     bool
	candidates int
	groups     map[rejectionKey]*rejectionGroup
	order      []*rejectionGroup
}

// rejectionLedger records why candidates were discarded, grouped by project.
// It keeps one entry per distinct reason so the failure summary can report
// "47 builds, all for the same reason" instead of the last error alone.
type rejectionLedger struct {
	projects map[projectKey]*projectLedger
	order    []projectKey
	displays map[projectKey]string
}

func newRejectionLedger() *rejectionLedger {
	return &rejectionLedger{
		projects: map[projectKey]*projectLedger{},
		displays: map[projectKey]string{},
	}
}

func (l *rejectionLedger) markFailed(key projectKey) { l.project(key).failed = true }

func (l *rejectionLedger) noteDisplay(key projectKey, display string) {
	if display != "" {
		l.displays[key] = display
	}
}

func (l *rejectionLedger) displayFor(key projectKey) string {
	return cmp.Or(l.displays[key], key.project)
}

func (l *rejectionLedger) project(key projectKey) *projectLedger {
	entry, ok := l.projects[key]
	if !ok {
		entry = &projectLedger{groups: map[rejectionKey]*rejectionGroup{}}
		l.projects[key] = entry
		l.order = append(l.order, key)
	}
	return entry
}

func (l *rejectionLedger) setCandidates(key projectKey, count int) {
	entry := l.project(key)
	entry.candidates = max(entry.candidates, count)
}

// record returns true for the first occurrence of a rejection in this project.
func (l *rejectionLedger) record(key projectKey, build buildKey, rejection Rejection) bool {
	_, first := l.project(key).add(build, rejection)
	return first
}

func (entry *projectLedger) add(build buildKey, rejection Rejection) (*rejectionGroup, bool) {
	groupKey := rejectionKey{kind: rejection.Kind(), detail: rejection.Reason()}
	group, ok := entry.groups[groupKey]
	if !ok {
		group = &rejectionGroup{Count: 1, FirstVersion: build.version}
		if build != (buildKey{}) {
			group.builds = make(map[buildKey]struct{})
		}
		entry.groups[groupKey] = group
		entry.order = append(entry.order, group)
	}
	group.Rejection = rejection
	if group.builds != nil {
		group.builds[build] = struct{}{}
		group.Count = len(group.builds)
		group.LastVersion = build.version
	}
	return group, !ok
}

func (l *rejectionLedger) recordMismatch(key projectKey, build buildKey, problem ModuleProblem) {
	entry := l.project(key)
	// Group by the failed requirement, not by each supplier's module version.
	problem.Message = strings.TrimSpace(fmt.Sprintf("module %s requires %s %s",
		problem.RequiredBy, problem.Dependency, problem.Constraint))
	problem.Missing = nil
	group, _ := entry.add(build, RejectedModules{Problem: problem})
	if group.Count > 1 {
		problem.Selected = ""
		if group.FirstVersion != group.LastVersion {
			problem.Message += fmt.Sprintf("; incompatible builds %s … %s", group.FirstVersion, group.LastVersion)
		}
	} else {
		problem.Message += " (provided " + problem.Selected + ")"
	}
	group.Rejection = RejectedModules{Problem: problem}
	entry.failed = true
}

// summary picks the project whose rejection explains the failure best: a
// requirement the server cannot satisfy first, then the most specific reasons,
// ahead of the request that happened to be processed first.
func (l *rejectionLedger) summary(minecraft versionpkg.Version, cause error) *Failure {
	var bestKey projectKey
	var bestEntry *projectLedger
	bestPriority, bestScore, bestDirect := -1, -1, -1
	for _, key := range l.order {
		entry := l.projects[key]
		if !entry.failed {
			continue
		}
		priority, score, direct := -1, 0, 0
		for _, group := range entry.order {
			if _, nested := group.Rejection.(RejectedNested); !nested {
				direct += group.Count
			}
			rank := group.Rejection.priority()
			if rank > priority {
				priority, score = rank, 0
			}
			if rank == priority {
				score += group.Count
			}
		}
		if priority < 0 {
			continue
		}
		if priority > bestPriority ||
			(priority == bestPriority &&
				(score > bestScore || score == bestScore && direct > bestDirect)) {
			bestKey, bestEntry = key, entry
			bestPriority, bestScore, bestDirect = priority, score, direct
		}
	}
	if bestEntry == nil {
		return nil
	}
	return l.build(bestKey, bestEntry, minecraft, cause)
}

func (l *rejectionLedger) build(
	key projectKey,
	entry *projectLedger,
	minecraft versionpkg.Version,
	cause error,
) *Failure {
	groups := make([]RejectionGroup, 0, len(entry.order))
	for _, group := range entry.order {
		groups = append(groups, group.RejectionGroup)
	}
	// A nested failure is the parent's summary of a deeper cause. When the
	// parent also records a reason of its own, the summary adds nothing.
	if len(groups) > 1 {
		groups = slices.DeleteFunc(groups, func(group RejectionGroup) bool {
			_, nested := group.Rejection.(RejectedNested)
			return nested
		})
	}
	// Report the strongest evidence before incidental filter rejections.
	slices.SortStableFunc(groups, func(left, right RejectionGroup) int {
		if rank := cmp.Compare(right.Rejection.priority(), left.Rejection.priority()); rank != 0 {
			return rank
		}
		if count := cmp.Compare(right.Count, left.Count); count != 0 {
			return count
		}
		return cmp.Compare(left.Rejection.Reason(), right.Rejection.Reason())
	})
	return &Failure{
		Project:    l.displayFor(key),
		Provider:   key.provider,
		ProjectID:  key.project,
		Minecraft:  minecraft,
		Ecosystem:  key.ecosystem,
		Candidates: entry.candidates,
		Groups:     groups,
		Cause:      cause,
	}
}

func problemErrors(problems []ModuleProblem) []error {
	errs := make([]error, 0, len(problems))
	for _, problem := range problems {
		errs = append(errs, problem)
	}
	return errs
}

// resolutionFailure prefers the structured explanation over the last error,
// which only names the request that happened to fail last.
func resolutionFailure(failure *Failure, cause error) error {
	if failure != nil {
		return failure
	}
	return cause
}
