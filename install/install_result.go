package install

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"path/filepath"
	"slices"
	"sort"
	"strings"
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
	// Unchanged records a server core the operation left alone.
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
	pin        *document.Package
	requiredBy []string
	name       string
	direct     bool
	version    versionpkg.Version
	releaseID  string
	fileID     string
	dialect    versionpkg.Dialect
}

func packageChanges(before, after *document.Lock, d *document.Manifest) []PackageChange {
	declared := map[requirementKey]document.Requirement{}
	if d != nil {
		declared = declaredRequirements(d)
	}
	multiple := multiFileProjects(before, after)
	oldPackages := packageViews(before, declared, multiple, false)
	newPackages := packageViews(after, declared, multiple, true)
	changes := make([]PackageChange, 0, len(oldPackages)+len(newPackages))
	for id, current := range newPackages {
		previous, existed := oldPackages[id]
		change := PackageChange{
			Reference:  declaredReference(current.pin, declared),
			Provider:   current.pin.Provider,
			ProjectID:  current.pin.ProjectID,
			Name:       current.name,
			Change:     Added{},
			Direct:     current.direct,
			RequiredBy: current.requiredBy,
			Version:    current.version,
			ReleaseID:  current.releaseID,
		}
		if existed {
			switch {
			case previous.version == current.version:
				if previous.releaseID == current.releaseID && previous.fileID == current.fileID {
					continue
				}
				change.Change = Rebuilt{Previous: previous.version, PreviousReleaseID: previous.releaseID}
			default:
				comparison, canCompare := comparePackageVersions(previous, current)
				switch {
				case !canCompare:
					change.Change = Changed{Previous: previous.version}
				case comparison < 0:
					change.Change = Upgraded{Previous: previous.version}
				case comparison > 0:
					change.Change = Downgraded{Previous: previous.version}
				default:
					change.Change = Changed{Previous: previous.version}
				}
			}
		}
		changes = append(changes, change)
	}
	for id, previous := range oldPackages {
		if _, still := newPackages[id]; still {
			continue
		}
		change := PackageChange{
			Provider:  previous.pin.Provider,
			ProjectID: previous.pin.ProjectID,
			Name:      previous.name,
			Change:    Removed{},
			Direct:    previous.direct,
			Version:   previous.version,
		}
		if reference := enabledReference(previous.pin); reference != "" {
			change.Reference = reference
			change.Direct = true
		}
		changes = append(changes, change)
	}
	sort.SliceStable(changes, func(i, j int) bool {
		a, b := &changes[i], &changes[j]
		if a.Direct != b.Direct {
			return a.Direct
		}
		return a.Name < b.Name
	})
	return changes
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
	multiple map[packageIdentity]bool,
	includeDependents bool,
) map[packageIdentity]packageView {
	if doc == nil {
		return nil
	}
	key := func(p *document.Package) packageIdentity {
		id := lockedPackageKey(p)
		if id.projectID == "" || multiple[id] {
			id.filename = p.Filename
		}
		return id
	}
	// Keep endpoints as lock positions until every display name is known.
	names := make([]string, len(doc.Packages))
	dependents := make(map[int][]int)
	for source, target := range depgraph.Bindings(doc.Packages) {
		if source.Package == target.Package {
			continue
		}
		names[target.Package] = doc.Packages[target.Package].Modules[target.Module].ID
		if includeDependents {
			dependents[target.Package] = append(dependents[target.Package], source.Package)
		}
	}
	views := make(map[packageIdentity]packageView, len(doc.Packages))
	for i := range doc.Packages {
		p := &doc.Packages[i]
		reference := declaredReference(p, declared)
		if reference == "" {
			reference = enabledReference(p)
		}
		if reference != "" {
			names[i] = referenceName(reference)
		} else if names[i] == "" {
			names[i] = p.ProjectID
			if names[i] == "" {
				names[i] = strings.TrimSuffix(p.Filename, filepath.Ext(p.Filename))
			}
		}
		direct := reference != ""
		if len(declared) == 0 {
			direct = len(p.Requirements()) > 0
		}
		views[key(p)] = packageView{
			pin:       p,
			name:      names[i],
			direct:    direct,
			version:   p.Version,
			releaseID: p.ReleaseID,
			fileID:    p.FileID,
			dialect:   packageVersionDialect(p),
		}
	}
	for target, sources := range dependents {
		id := key(&doc.Packages[target])
		view := views[id]
		for _, source := range sources {
			if !slices.Contains(view.requiredBy, names[source]) {
				view.requiredBy = append(view.requiredBy, names[source])
			}
		}
		slices.Sort(view.requiredBy)
		views[id] = view
	}
	return views
}

// enabledReference returns the reference a package records for itself. A
// package the current manifest no longer names, such as one being removed,
// still carries the requirement that declared it.
func enabledReference(p *document.Package) string {
	for _, binding := range p.Requirements() {
		if binding.State == document.RequirementEnabled {
			return binding.Reference
		}
	}
	if len(p.Requirements()) > 0 {
		return p.Requirements()[0].Reference
	}
	return ""
}

func declaredReference(p *document.Package, declared map[requirementKey]document.Requirement) string {
	for _, binding := range p.Requirements() {
		if _, ok := declared[requirementKey{p.Environment, p.Ecosystem, binding.Reference}]; ok {
			return binding.Reference
		}
	}
	return ""
}

func referenceName(reference string) string {
	_, project, err := document.ParseReference(reference)
	if err != nil {
		return reference
	}
	return project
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

func comparePackageVersions(previous, current packageView) (int, bool) {
	dialect := current.dialect
	if !dialect.Valid() {
		dialect = previous.dialect
	}
	if !dialect.Valid() {
		return 0, false
	}
	before, err := versionpkg.ParseVersion(previous.version, dialect)
	if err != nil {
		return 0, false
	}
	after, err := versionpkg.ParseVersion(current.version, dialect)
	if err != nil {
		return 0, false
	}
	return versionpkg.Compare(before, after)
}
