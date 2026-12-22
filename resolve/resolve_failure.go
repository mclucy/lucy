package resolve

import (
	"cmp"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/server"
	versionpkg "github.com/mclucy/lucy/version"
)

// ModuleProblem names the module requirement that a candidate cannot satisfy,
// together with the package that ships the module. The owner lets the failure
// ledger attribute the problem to the package that caused it instead of the
// last package that happened to be selected.
type ModuleProblem struct {
	Environment server.Environment
	Ecosystem   catalog.Ecosystem
	Provider    catalog.Provider
	ProjectID   string
	Filename    string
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
	// Describe is the detail the failure summary groups and shows.
	Describe() string
	// Reason is the one-line explanation a trace reports.
	Reason() string
	// priority orders the evidence in the summary.
	priority() int
}

// ModuleRejection is a rejection that attributes the failure to a module.
type ModuleRejection interface {
	Rejection
	ModuleProblem() ModuleProblem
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

// RejectedServer reports a module requirement only the server can answer.
type RejectedServer struct{ Problem ModuleProblem }

// RejectedNested reports a dependency demand the search could not settle.
type RejectedNested struct{}

// RejectedEmpty reports a project with no published build for the target.
type RejectedEmpty struct{}

func (RejectedVersionMismatch) isRejection() {}
func (RejectedFilePattern) isRejection()     {}
func (RejectedPrimaryFile) isRejection()     {}
func (RejectedChannel) isRejection()         {}
func (RejectedModules) isRejection()         {}
func (RejectedServer) isRejection()          {}
func (RejectedNested) isRejection()          {}
func (RejectedEmpty) isRejection()           {}

func (RejectedVersionMismatch) Kind() string { return "version-mismatch" }
func (RejectedFilePattern) Kind() string     { return "file-pattern" }
func (RejectedPrimaryFile) Kind() string     { return "not-primary-file" }
func (RejectedChannel) Kind() string         { return "not-a-release" }
func (RejectedModules) Kind() string         { return "modules" }
func (RejectedServer) Kind() string          { return "server" }
func (RejectedNested) Kind() string          { return "nested" }
func (RejectedEmpty) Kind() string           { return "empty" }

func (r RejectedVersionMismatch) Describe() string { return r.Selector }
func (r RejectedFilePattern) Describe() string     { return r.Pattern }
func (RejectedPrimaryFile) Describe() string       { return "" }
func (RejectedChannel) Describe() string           { return "requested a release build" }
func (r RejectedModules) Describe() string         { return r.Problem.Message }
func (r RejectedServer) Describe() string          { return r.Problem.Message }
func (RejectedNested) Describe() string            { return nestedReason }
func (RejectedEmpty) Describe() string             { return emptyReason }

const (
	nestedReason = "a required dependency could not be resolved"
	emptyReason  = "no published builds match this server"
)

func (r RejectedVersionMismatch) Reason() string { return "does not match " + r.Selector }
func (r RejectedFilePattern) Reason() string     { return "filename does not match " + r.Pattern }
func (RejectedPrimaryFile) Reason() string       { return "not the primary file" }
func (RejectedChannel) Reason() string           { return "not a release build" }
func (r RejectedModules) Reason() string         { return r.Problem.Message }
func (r RejectedServer) Reason() string          { return r.Problem.Message }
func (RejectedNested) Reason() string            { return nestedReason }
func (RejectedEmpty) Reason() string             { return emptyReason }

func (RejectedVersionMismatch) priority() int { return 1 }
func (RejectedFilePattern) priority() int     { return 1 }
func (RejectedPrimaryFile) priority() int     { return 1 }
func (RejectedChannel) priority() int         { return 1 }
func (RejectedServer) priority() int          { return 4 }
func (RejectedNested) priority() int          { return 0 }
func (RejectedEmpty) priority() int           { return 2 }

func (r RejectedModules) priority() int {
	// A declared requirement explains more than an empty listing or an
	// unreadable descriptor encountered while looking for a provider.
	if r.Problem.RequiredBy != "" {
		return 3
	}
	return 2
}

func (r RejectedModules) ModuleProblem() ModuleProblem { return r.Problem }
func (r RejectedServer) ModuleProblem() ModuleProblem  { return r.Problem }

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
		text := group.Rejection.Describe()
		if module, ok := group.Rejection.(ModuleRejection); ok {
			text = module.ModuleProblem().Error()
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
	rejection    Rejection
	count        int
	versions     map[string]struct{}
	firstVersion string
	lastVersion  string
}

type projectLedger struct {
	display    string
	provider   catalog.Provider
	projectID  string
	candidates int
	groups     map[rejectionKey]*rejectionGroup
	order      []rejectionKey
}

// rejectionLedger records why candidates were discarded, grouped by project.
// It keeps one entry per distinct reason so the failure summary can report
// "47 builds, all for the same reason" instead of the last error alone.
type rejectionLedger struct {
	projects map[projectKey]*projectLedger
	order    []projectKey
	displays map[projectKey]string
	// failed holds the projects whose resolution gave up. Projects that only
	// rejected builds on the way to a selection are not failures.
	failed map[projectKey]bool
}

func newRejectionLedger() *rejectionLedger {
	return &rejectionLedger{
		projects: map[projectKey]*projectLedger{},
		displays: map[projectKey]string{},
		failed:   map[projectKey]bool{},
	}
}

func (l *rejectionLedger) markFailed(key projectKey) { l.failed[key] = true }

func (l *rejectionLedger) noteDisplay(key projectKey, display string) {
	if display != "" {
		l.displays[key] = display
	}
}

func (l *rejectionLedger) displayFor(key projectKey) string {
	return l.displays[key]
}

func (l *rejectionLedger) project(key projectKey, display string) *projectLedger {
	entry, ok := l.projects[key]
	if !ok {
		entry = &projectLedger{
			display:   display,
			provider:  key.provider,
			projectID: key.project,
			groups:    map[rejectionKey]*rejectionGroup{},
		}
		l.projects[key] = entry
		l.order = append(l.order, key)
	}
	if display != "" {
		entry.display = display
	}
	return entry
}

func (l *rejectionLedger) setCandidates(key projectKey, display string, count int) {
	entry := l.project(key, display)
	if count > entry.candidates {
		entry.candidates = count
	}
}

func (l *rejectionLedger) record(
	key projectKey,
	display string,
	version string,
	rejection Rejection,
) {
	l.add(l.project(key, display), version, rejection)
}

// recordModule records a module requirement rejection. A requirement the
// server answers becomes a server rejection, which the summary prefers over
// every package-level reason.
func (l *rejectionLedger) recordModule(
	key projectKey,
	display string,
	version string,
	problem ModuleProblem,
) {
	rejection := Rejection(RejectedModules{Problem: problem})
	if problem.Server {
		rejection = RejectedServer{Problem: problem}
	}
	l.add(l.project(key, display), version, rejection).rejection = rejection
}

func (l *rejectionLedger) add(
	entry *projectLedger,
	version string,
	rejection Rejection,
) *rejectionGroup {
	groupKey := rejectionKey{rejection.Kind(), rejection.Describe()}
	group, ok := entry.groups[groupKey]
	if !ok {
		group = &rejectionGroup{rejection: rejection}
		entry.groups[groupKey] = group
		entry.order = append(entry.order, groupKey)
	}
	group.count++
	if version != "" {
		if group.versions == nil {
			group.versions = map[string]struct{}{}
		}
		group.versions[version] = struct{}{}
		if group.firstVersion == "" {
			group.firstVersion = version
		}
		group.lastVersion = version
	}
	return group
}

func (l *rejectionLedger) recordMismatch(key projectKey, version string, problem ModuleProblem) {
	entry := l.project(key, "")
	// Group by the failed requirement, not by each supplier's module version.
	problem.Message = strings.TrimSpace(fmt.Sprintf("module %s requires %s %s",
		problem.RequiredBy, problem.Dependency, problem.Constraint))
	problem.Missing = nil
	group := l.add(entry, version, RejectedModules{Problem: problem})
	if len(group.versions) > 1 {
		problem.Selected = ""
		problem.Message += fmt.Sprintf("; incompatible builds %s … %s", group.firstVersion, group.lastVersion)
	} else {
		problem.Message += " (provided " + problem.Selected + ")"
	}
	group.rejection = RejectedModules{Problem: problem}
	l.markFailed(key)
}

// summary picks the project whose rejection explains the failure best: a
// requirement the server cannot satisfy first, then the most specific reasons,
// ahead of the request that happened to be processed first.
func (l *rejectionLedger) summary(minecraft versionpkg.Version, cause error) *Failure {
	var bestKey projectKey
	var bestEntry *projectLedger
	bestPriority, bestScore, bestDirect := -1, -1, -1
	for _, key := range l.order {
		if !l.failed[key] {
			continue
		}
		entry := l.projects[key]
		priority, score, direct := -1, 0, 0
		for _, group := range entry.groups {
			if _, nested := group.rejection.(RejectedNested); !nested {
				direct += group.count
			}
			rank := group.rejection.priority()
			if rank > priority {
				priority, score = rank, 0
			}
			if rank == priority {
				score += group.count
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
	for _, groupKey := range entry.order {
		group := entry.groups[groupKey]
		count := group.count
		if len(group.versions) > 0 {
			count = len(group.versions)
		}
		groups = append(groups, RejectionGroup{
			Rejection:    group.rejection,
			Count:        count,
			FirstVersion: group.firstVersion,
			LastVersion:  group.lastVersion,
		})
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
	sort.SliceStable(groups, func(i, j int) bool {
		left, right := groups[i], groups[j]
		if left.Rejection.priority() != right.Rejection.priority() {
			return left.Rejection.priority() > right.Rejection.priority()
		}
		if left.Count != right.Count {
			return left.Count > right.Count
		}
		return left.Rejection.Describe() < right.Rejection.Describe()
	})
	display := cmp.Or(entry.display, l.displays[key], entry.projectID)
	return &Failure{
		Project:    display,
		Provider:   entry.provider,
		ProjectID:  entry.projectID,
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
