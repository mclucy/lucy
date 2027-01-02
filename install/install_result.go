package install

import (
	"cmp"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"slices"
	"time"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/depgraph"
	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/filetrack"
	"github.com/mclucy/lucy/internal/union"
	"github.com/mclucy/lucy/javaruntime"
	"github.com/mclucy/lucy/server"
	versionpkg "github.com/mclucy/lucy/version"
)

// ResultSchema versions the machine-readable result.
const ResultSchema = 1

// Change names what happened to one package or to the server record.
//
//sumtype:decl
type Change interface{ isChange() }

type (
	// Added records a package or server the previous lock did not hold.
	Added struct{}
	// Removed records a package the new lock no longer selects.
	Removed struct{}
	// Upgraded records a newer compatible version.
	Upgraded struct {
		Previous versionpkg.Version `json:"previous,omitempty"`
	}
	// Downgraded records an older version.
	Downgraded struct {
		Previous versionpkg.Version `json:"previous,omitempty"`
	}
	// Rebuilt records the same version selecting another build.
	Rebuilt struct {
		Previous          versionpkg.Version `json:"previous,omitempty"`
		PreviousReleaseID string             `json:"previous_release_id,omitempty"`
	}
	// Changed records another build whose versions do not compare.
	Changed struct {
		Previous versionpkg.Version `json:"previous,omitempty"`
	}
	// Unchanged records an unchanged server core or a retained package build.
	Unchanged struct{}
)

func (Added) isChange()      {}
func (Removed) isChange()    {}
func (Upgraded) isChange()   {}
func (Downgraded) isChange() {}
func (Rebuilt) isChange()    {}
func (Changed) isChange()    {}
func (Unchanged) isChange()  {}

var changeVariants = union.New([]union.Variant[Change]{
	{Kind: "added", Zero: Added{}},
	{Kind: "removed", Zero: Removed{}},
	{Kind: "upgraded", Zero: Upgraded{}},
	{Kind: "downgraded", Zero: Downgraded{}},
	{Kind: "rebuilt", Zero: Rebuilt{}},
	{Kind: "changed", Zero: Changed{}},
	{Kind: "unchanged", Zero: Unchanged{}},
}...)

// Outcome records how the operation produced its lock.
//
//sumtype:decl
type Outcome interface{ isOutcome() }

type (
	// Replayed reused a lock that already answered the manifest.
	Replayed struct {
		Reason string `json:"reason,omitempty"`
	}
	// Resolved produced a new lock.
	Resolved struct {
		Reason string `json:"reason,omitempty"`
	}
	// Rebound rewrote declared requirements in an otherwise current lock.
	Rebound struct {
		Reason string `json:"reason,omitempty"`
	}
	// Adopted claimed ownership of files the workspace already held.
	Adopted struct{}
)

func (Replayed) isOutcome() {}
func (Resolved) isOutcome() {}
func (Rebound) isOutcome()  {}
func (Adopted) isOutcome()  {}

var outcomeVariants = union.New([]union.Variant[Outcome]{
	{Kind: "replayed", Zero: Replayed{}},
	{Kind: "resolved", Zero: Resolved{}},
	{Kind: "rebound", Zero: Rebound{}},
	{Kind: "adopted", Zero: Adopted{}},
}...)

// ResultUnions lists the union tables used in installation results.
func ResultUnions() []union.Definition {
	return []union.Definition{changeVariants, outcomeVariants}
}

var resultMarshalers = json.JoinMarshalers(changeVariants.Marshalers(), outcomeVariants.Marshalers())

func ResultMarshalers() *json.Marshalers { return resultMarshalers }

// PackageChange is one difference between the previous lock and the committed
// one, or between no lock and the first one.
type PackageChange struct {
	Reference  string             `json:"reference,omitempty"`
	Name       string             `json:"name"`
	Provider   catalog.Provider   `json:"provider"`
	ProjectID  string             `json:"project_id,omitempty"`
	Version    versionpkg.Version `json:"version,omitempty"`
	ReleaseID  string             `json:"release_id,omitempty"`
	Change     Change             `json:"change"`
	Direct     bool               `json:"direct"`
	RequiredBy []string           `json:"required_by,omitempty"`
	RetainedBy []string           `json:"retained_by,omitempty"`
}

// ManifestChange records a declared selector that the operation rewrites.
type ManifestChange struct {
	Reference        string             `json:"reference"`
	PreviousSelector versionpkg.Version `json:"previous_selector"`
	Selector         versionpkg.Version `json:"selector"`
}

// ServerChange reports a new or changed server core.
type ServerChange struct {
	Change    Change             `json:"change"`
	Product   server.Product     `json:"product,omitempty"`
	Minecraft versionpkg.Version `json:"minecraft,omitempty"`
	Version   versionpkg.Version `json:"version,omitempty"`
}

// FileChanges counts the managed runtime outputs the commit touched.
// Displaced lists the workspace paths whose previous content the commit kept
// under the workspace's displaced directory.
type FileChanges struct {
	Created   int      `json:"created"`
	Replaced  int      `json:"replaced"`
	Removed   int      `json:"removed"`
	Displaced []string `json:"displaced"`
}

// FetchSummary counts artifact transfers: local reuse and network downloads.
type FetchSummary struct {
	Cached     int   `json:"cached"`
	Downloaded int   `json:"downloaded"`
	Bytes      int64 `json:"bytes"`
}

// Phase is one timed stage of the operation.
type Phase struct {
	Name    PhaseKind     `json:"name"`
	Elapsed time.Duration `json:"-"`
	Seconds float64       `json:"seconds"`
}

// Result reports what one operation decided and changed. It carries facts
// only; the command layer renders them.
type Result struct {
	Schema          int                    `json:"schema"`
	Outcome         Outcome                `json:"outcome"`
	Server          ServerChange           `json:"server"`
	Packages        []PackageChange        `json:"packages"`
	ManifestChanges []ManifestChange       `json:"manifest_changes,omitempty"`
	Files           FileChanges            `json:"files"`
	Fetch           FetchSummary           `json:"fetch"`
	Phases          []Phase                `json:"phases"`
	Diagnostics     []filetrack.Diagnostic `json:"diagnostics,omitempty"`
	// Java reports the Java runtime that the server runs on. It is nil when
	// the operation stopped before it selected one.
	Java     javaruntime.Check `json:"java,omitempty"`
	Warnings Warnings          `json:"warnings,omitempty"`
	// TotalPackages counts every package the committed lock records.
	TotalPackages int `json:"total_packages"`
	// PublishedManifest and PublishedLock report which documents changed.
	PublishedManifest bool `json:"published_manifest"`
	PublishedLock     bool `json:"published_lock"`
	// Resolved is the lock the operation produced. It is nil when the
	// operation replayed or committed an existing lock.
	Resolved *document.Lock `json:"-"`
}

func newResult() *Result {
	return &Result{
		Schema:  ResultSchema,
		Outcome: Resolved{},
		Server:  ServerChange{Change: Unchanged{}},
		Files:   FileChanges{Displaced: []string{}},
	}
}

// Warnings keeps error types available to callers. The result document
// exposes only their messages.
type Warnings []error

func (warnings Warnings) MarshalJSONTo(enc *jsontext.Encoder) error {
	if err := enc.WriteToken(jsontext.BeginArray); err != nil {
		return err
	}
	for _, warning := range warnings {
		if warning != nil {
			if err := enc.WriteToken(jsontext.String(warning.Error())); err != nil {
				return err
			}
		}
	}
	return enc.WriteToken(jsontext.EndArray)
}

// CommittedError marks a failure after the installation was committed. The
// published files and documents stay in place; nothing is rolled back.
type CommittedError struct{ Err error }

func (e *CommittedError) Error() string { return e.Err.Error() }

func (e *CommittedError) Unwrap() error { return e.Err }

func (r *Result) addPhase(name PhaseKind, elapsed time.Duration) {
	if r == nil {
		return
	}
	r.Phases = append(r.Phases, Phase{Name: name, Elapsed: elapsed, Seconds: elapsed.Seconds()})
}

// Changed reports whether the operation changed the workspace at all.
func (r *Result) Changed() bool {
	if r == nil {
		return false
	}
	switch r.Server.Change.(type) {
	case nil, Unchanged:
	case Added, Removed, Upgraded, Downgraded, Rebuilt, Changed:
		return true
	}
	return len(r.Packages) > 0 ||
		len(r.ManifestChanges) > 0 ||
		r.PublishedManifest ||
		r.PublishedLock ||
		r.Files.Created > 0 ||
		r.Files.Replaced > 0 ||
		r.Files.Removed > 0
}

func (r *Result) applyChanges(before, after *document.Lock, d *document.Manifest) {
	if r == nil || after == nil {
		return
	}
	r.TotalPackages = len(after.Packages)
	r.Server = serverChange(before, after)
	r.Packages = packageChanges(before, after, d)
}

func serverChange(before, after *document.Lock) ServerChange {
	current := ServerChange{
		Change:    Unchanged{},
		Product:   after.Server.Product,
		Minecraft: after.Server.Minecraft,
		Version:   after.Server.CoreVersion,
	}
	switch {
	case before == nil:
		current.Change = Added{}
	case before.Server.Product != after.Server.Product ||
		before.Server.CoreVersion != after.Server.CoreVersion:
		current.Change = Upgraded{Previous: before.Server.CoreVersion}
	}
	return current
}

type packageView struct {
	pin       *document.Package
	name      string
	reference string
}

func packageChanges(before, after *document.Lock, d *document.Manifest) []PackageChange {
	var declared map[requirementKey]document.Requirement
	if d != nil {
		declared = declaredRequirements(d)
	}
	multiple := multiFileProjects(before, after)
	key := func(p *document.Package) packageIdentity {
		id := lockedPackageKey(p)
		if id.projectID == "" || multiple[id] {
			id.filename = p.Filename
		}
		return id
	}
	oldPackages := packageViews(before, declared)
	newPackages := packageViews(after, declared)
	unmatched := make(map[packageIdentity]*document.Package, len(oldPackages))
	for _, previous := range oldPackages {
		unmatched[key(previous.pin)] = previous.pin
	}
	var dependents dependentIndex
	parents := func() dependentIndex {
		if dependents == nil {
			dependents = indexDependents(after.Packages)
		}
		return dependents
	}
	changes := []PackageChange{}
	for i, current := range newPackages {
		p := current.pin
		id := key(p)
		previous := unmatched[id]
		kind := packageDelta(previous, p)
		delete(unmatched, id)
		required := p.Demand() == document.DependencyRequired
		var retainedBy []string
		if required && previous != nil && previous.Root() && !p.Root() {
			retainedBy = parents().retainingRoots(after.Packages, i, declared)
		}
		if kind == nil {
			if len(retainedBy) == 0 {
				continue
			}
			kind = Unchanged{}
		}
		change := PackageChange{
			Reference: current.reference,
			Provider:  p.Provider,
			ProjectID: p.ProjectID,
			Name:      current.name,
			Change:    kind,
			Direct:    len(p.Requirements()) != 0,
			Version:   p.Version,
			ReleaseID: p.ReleaseID,
		}
		if required {
			change.RequiredBy = parents().requiredBy(p, newPackages)
		}
		if len(retainedBy) != 0 {
			change.Direct = false
			change.Reference = depgraph.PackageReference(previous)
			change.RetainedBy = retainedBy
		}
		changes = append(changes, change)
	}
	for _, previous := range oldPackages {
		p := previous.pin
		if unmatched[key(p)] == nil {
			continue
		}
		changes = append(changes, PackageChange{
			Reference: depgraph.PackageReference(p),
			Provider:  p.Provider,
			ProjectID: p.ProjectID,
			Name:      previous.name,
			Change:    Removed{},
			Direct:    len(p.Requirements()) != 0,
			Version:   p.Version,
		})
	}
	slices.SortStableFunc(changes, func(a, b PackageChange) int {
		switch {
		case a.Direct == b.Direct:
			return cmp.Compare(a.Name, b.Name)
		case a.Direct:
			return -1
		default:
			return 1
		}
	})
	return changes
}

func packageDelta(previous, current *document.Package) Change {
	if previous == nil {
		return Added{}
	}
	if previous.Version == current.Version {
		if previous.ReleaseID == current.ReleaseID && previous.FileID == current.FileID {
			return nil
		}
		return Rebuilt{Previous: previous.Version, PreviousReleaseID: previous.ReleaseID}
	}
	comparison, ok := comparePackageVersions(previous, current)
	switch {
	case ok && comparison < 0:
		return Upgraded{Previous: previous.Version}
	case ok && comparison > 0:
		return Downgraded{Previous: previous.Version}
	default:
		return Changed{Previous: previous.Version}
	}
}

type packageIdentity struct {
	environment server.Environment
	ecosystem   catalog.Ecosystem
	provider    catalog.Provider
	projectID   string
	filename    string
}

func lockedPackageKey(p *document.Package) packageIdentity {
	return packageIdentity{
		environment: p.Environment,
		ecosystem:   p.Ecosystem,
		provider:    p.Provider,
		projectID:   p.ProjectID,
	}
}

// A project alone can pair two pins across an upgrade only if each lock
// selects a single file. Otherwise keep the installation slots separate.
func multiFileProjects(locks ...*document.Lock) map[packageIdentity]bool {
	multiple := make(map[packageIdentity]bool)
	seen := make(map[packageIdentity]bool)
	for _, lock := range locks {
		if lock == nil {
			continue
		}
		clear(seen)
		for i := range lock.Packages {
			key := lockedPackageKey(&lock.Packages[i])
			if seen[key] {
				multiple[key] = true
			}
			seen[key] = true
		}
	}
	return multiple
}

func packageViews(
	doc *document.Lock,
	declared map[requirementKey]document.Requirement,
) []packageView {
	if doc == nil {
		return nil
	}
	// Even an optional binding identifies the module to display for a pin.
	views := make([]packageView, len(doc.Packages))
	for source, target := range depgraph.Bindings(doc.Packages) {
		if source.Package == target.Package {
			continue
		}
		views[target.Package].name = doc.Packages[target.Package].Modules[target.Module].ID
	}
	for i := range doc.Packages {
		p := &doc.Packages[i]
		view := &views[i]
		view.pin = p
		view.reference = declaredReference(p, declared)
		view.name = depgraph.PackageName(p, view.reference, view.name)
	}
	return views
}

// The lock records the effective required projects, including the selected
// alternative of a dependency group. Optional and load-order bindings only
// identify modules, never dependents.
func (index dependentIndex) requiredBy(p *document.Package, views []packageView) []string {
	var names []string
	for _, source := range p.Dependents() {
		for _, parent := range index.parents(p, source) {
			view := &views[parent]
			if view.pin != p && view.pin.Enabled() {
				names = append(names, view.name)
			}
		}
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// Follow required edges back to all enabled manifest declarations. Optional
// selections can carry synthetic bindings that the manifest never declared.
func (index dependentIndex) retainingRoots(
	packages []document.Package,
	start int,
	declared map[requirementKey]document.Requirement,
) []string {
	var roots []string
	seen := make([]bool, len(packages))
	seen[start] = true
	queue := []int{start}
	for i := 0; i < len(queue); i++ {
		p := &packages[queue[i]]
		for _, binding := range p.Requirements() {
			if binding.State != document.RequirementEnabled {
				continue
			}
			key := requirementKey{p.Environment, p.Ecosystem, binding.Reference}
			if req, ok := declared[key]; ok && req == binding.Requirement {
				roots = append(roots, binding.Reference)
			}
		}
		if p.Demand() != document.DependencyRequired {
			continue
		}
		for _, source := range p.Dependents() {
			for _, parent := range index.parents(p, source) {
				if !seen[parent] && packages[parent].Enabled() {
					seen[parent] = true
					queue = append(queue, parent)
				}
			}
		}
	}
	slices.Sort(roots)
	return slices.Compact(roots)
}

func declaredReference(p *document.Package, declared map[requirementKey]document.Requirement) string {
	for _, binding := range p.Requirements() {
		if _, ok := declared[requirementKey{p.Environment, p.Ecosystem, binding.Reference}]; ok {
			return binding.Reference
		}
	}
	return ""
}

func countDeclared(d *document.Manifest) int {
	if d == nil {
		return 0
	}
	count := 0
	for _, packages := range d.Server.Packages {
		for _, requirement := range packages {
			if requirement.State == document.RequirementEnabled {
				count++
			}
		}
	}
	if d.MCDR != nil {
		for _, requirement := range d.MCDR.Packages {
			if requirement.State == document.RequirementEnabled {
				count++
			}
		}
	}
	return count
}

func packageVersionDialect(p *document.Package) versionpkg.Dialect {
	for _, module := range p.Modules {
		if module.VersionDialect.Valid() {
			return module.VersionDialect
		}
	}
	return p.Ecosystem.VersionDialect()
}

func comparePackageVersions(previous, current *document.Package) (int, bool) {
	dialect := packageVersionDialect(current)
	if !dialect.Valid() {
		dialect = packageVersionDialect(previous)
	}
	if !dialect.Valid() {
		return 0, false
	}
	before, err := versionpkg.ParseVersion(previous.Version, dialect)
	if err != nil {
		return 0, false
	}
	after, err := versionpkg.ParseVersion(current.Version, dialect)
	if err != nil {
		return 0, false
	}
	return versionpkg.Compare(before, after)
}
