package install

import (
	"encoding/json/v2"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/mclucy/lucy/catalog"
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

// MissingPackage is a locked package that could not be acquired during replay.
type MissingPackage struct {
	Reference  string   `json:"reference"`
	Name       string   `json:"name"`
	Reason     string   `json:"reason"`
	RequiredBy []string `json:"required_by"`
}

func packageReference(pkg *document.Package) string {
	if bindings := pkg.Requirements(); len(bindings) != 0 {
		return bindings[0].Reference
	}
	if pkg.ProjectID == "" {
		return pkg.Filename
	}
	return catalog.Ref{Provider: pkg.Provider, Name: catalog.Name(pkg.ProjectID)}.String()
}

func missingPackageName(pkg *document.Package) string {
	if bindings := pkg.Requirements(); len(bindings) != 0 {
		if _, name, err := document.ParseReference(bindings[0].Reference); err == nil {
			return name
		}
	}
	if len(pkg.Modules) != 0 && pkg.Modules[0].ID != "" {
		return pkg.Modules[0].ID
	}
	if pkg.ProjectID != "" {
		return pkg.ProjectID
	}
	return pkg.Filename
}

func missingDependentNames(packages []document.Package) map[catalog.Ref]string {
	names := make(map[catalog.Ref]string, len(packages))
	for i := range packages {
		pkg := &packages[i]
		if !pkg.Provider.IsPackageRegistry() {
			continue
		}
		name := missingPackageName(pkg)
		if pkg.ProjectID != "" {
			names[catalog.Ref{Provider: pkg.Provider, Name: catalog.Name(pkg.ProjectID)}] = name
		}
		for _, binding := range pkg.Requirements() {
			provider, project, err := document.ParseReference(binding.Reference)
			if err == nil && provider == pkg.Provider {
				names[catalog.Ref{Provider: provider, Name: catalog.Name(project)}] = name
			}
		}
	}
	return names
}

func (r *Result) addMissing(pkg *document.Package, cause error, names map[catalog.Ref]string) {
	dependents := pkg.Dependents()
	requiredBy := make([]string, len(dependents))
	for i, ref := range dependents {
		requiredBy[i] = names[ref]
		if requiredBy[i] == "" {
			requiredBy[i] = ref.String()
		}
	}
	r.Missing = append(r.Missing, MissingPackage{
		Reference:  packageReference(pkg),
		Name:       missingPackageName(pkg),
		Reason:     cause.Error(),
		RequiredBy: requiredBy,
	})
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
	Missing         []MissingPackage       `json:"missing,omitempty"`
	ManifestChanges []ManifestChange       `json:"manifest_changes,omitempty"`
	Files           FileChanges            `json:"files"`
	Fetch           FetchSummary           `json:"fetch"`
	Phases          []Phase                `json:"phases"`
	Diagnostics     []filetrack.Diagnostic `json:"diagnostics,omitempty"`
	// Java reports the Java runtime that the server runs on. It is nil when
	// the operation stopped before it selected one.
	Java     javaruntime.Check `json:"java,omitempty"`
	Warnings []string          `json:"warnings,omitempty"`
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

// warningStrings renders warnings for machine-readable output.
func warningStrings(warnings []error) []string {
	messages := make([]string, 0, len(warnings))
	for _, warning := range warnings {
		if warning != nil {
			messages = append(messages, warning.Error())
		}
	}
	return messages
}

// PackageDownloadError identifies a failed package acquisition during lock replay.
type PackageDownloadError struct {
	Reference string
	Cause     error
}

func (e *PackageDownloadError) Error() string {
	return "cannot download " + e.Reference + ": " + e.Cause.Error()
}

func (e *PackageDownloadError) Unwrap() error { return e.Cause }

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
	name      string
	direct    bool
	version   versionpkg.Version
	releaseID string
	fileID    string
	dialect   versionpkg.Dialect
}

func packageChanges(before, after *document.Lock, d *document.Manifest) []PackageChange {
	declared := map[requirementKey]document.Requirement{}
	if d != nil {
		declared = declaredRequirements(d)
	}
	oldPackages := packageViews(before, declared)
	newPackages := packageViews(after, declared)
	dependents := dependencyNames(after, newPackages)
	changes := make([]PackageChange, 0, len(oldPackages)+len(newPackages))
	for id, current := range newPackages {
		previous, existed := oldPackages[id]
		change := PackageChange{
			Name:       current.name,
			Change:     Added{},
			Direct:     current.direct,
			RequiredBy: dependents[id],
			Version:    current.version,
			ReleaseID:  current.releaseID,
		}
		if pkg := findPackage(after, id); pkg != nil {
			change.Reference = declaredReference(pkg, declared)
			change.Provider = pkg.Provider
			change.ProjectID = pkg.ProjectID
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
			Name:    previous.name,
			Change:  Removed{},
			Direct:  previous.direct,
			Version: previous.version,
		}
		if pkg := findPackage(before, id); pkg != nil {
			change.Provider = pkg.Provider
			change.ProjectID = pkg.ProjectID
			if reference := enabledReference(pkg); reference != "" {
				change.Reference = reference
				change.Direct = true
			}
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

func packageViews(doc *document.Lock, declared map[requirementKey]document.Requirement) map[string]packageView {
	views := map[string]packageView{}
	if doc == nil {
		return views
	}
	names := packageNames(doc)
	for i := range doc.Packages {
		p := &doc.Packages[i]
		id := lockedPackageKey(p)
		reference := declaredReference(p, declared)
		if reference == "" {
			reference = enabledReference(p)
		}
		name := names[id]
		if reference != "" {
			name = referenceName(reference)
		}
		direct := reference != ""
		if len(declared) == 0 {
			direct = len(p.Requirements()) > 0
		}
		views[id] = packageView{
			name:      name,
			direct:    direct,
			version:   p.Version,
			releaseID: p.ReleaseID,
			fileID:    p.FileID,
			dialect:   packageVersionDialect(p),
		}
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

// packageNames resolves the display name of packages that no requirement
// declares: the module that dependents refer to, else the project identity.
func packageNames(doc *document.Lock) map[string]string {
	names := map[string]string{}
	if doc == nil {
		return names
	}
	for i := range doc.Packages {
		p := &doc.Packages[i]
		if p.ProjectID != "" {
			names[lockedPackageKey(p)] = p.ProjectID
		} else {
			names[lockedPackageKey(p)] = strings.TrimSuffix(p.Filename, filepath.Ext(p.Filename))
		}
	}
	moduleOwner := moduleOwners(doc)
	for i := range doc.Packages {
		p := &doc.Packages[i]
		for _, module := range p.Modules {
			for _, dependency := range module.Dependencies {
				target := dependencyTarget(p, dependency, moduleOwner, doc)
				if target == "" {
					continue
				}
				used := dependency.ModuleID
				if used == "" {
					used = dependency.ID
				}
				if used != "" {
					names[target] = used
				}
			}
		}
	}
	return names
}

func dependencyNames(doc *document.Lock, views map[string]packageView) map[string][]string {
	dependents := map[string][]string{}
	if doc == nil {
		return dependents
	}
	moduleOwner := moduleOwners(doc)
	for i := range doc.Packages {
		p := &doc.Packages[i]
		source := views[lockedPackageKey(p)].name
		for _, module := range p.Modules {
			for _, dependency := range module.Dependencies {
				target := dependencyTarget(p, dependency, moduleOwner, doc)
				if target == "" || slices.Contains(dependents[target], source) {
					continue
				}
				dependents[target] = append(dependents[target], source)
			}
		}
	}
	for target := range dependents {
		slices.Sort(dependents[target])
	}
	return dependents
}

func moduleOwners(doc *document.Lock) map[string]string {
	owners := map[string]string{}
	if doc == nil {
		return owners
	}
	for i := range doc.Packages {
		p := &doc.Packages[i]
		id := lockedPackageKey(p)
		for _, module := range p.Modules {
			owners[moduleLookupKey(p, module.ID)] = id
			for _, provided := range module.Provides {
				owners[moduleLookupKey(p, provided)] = id
			}
		}
	}
	return owners
}

func moduleLookupKey(p *document.Package, moduleID string) string {
	return string(p.Environment) + "|" + string(p.Ecosystem) + "|" + strings.ToLower(moduleID)
}

func dependencyTarget(
	source *document.Package,
	dependency catalog.DescriptorDependency,
	moduleOwner map[string]string,
	doc *document.Lock,
) string {
	if dependency.Provider != "" && dependency.ProjectID != "" {
		for i := range doc.Packages {
			candidate := &doc.Packages[i]
			if candidate.Environment == source.Environment &&
				candidate.Ecosystem == source.Ecosystem &&
				candidate.Provider == dependency.Provider &&
				candidate.ProjectID == dependency.ProjectID {
				return lockedPackageKey(candidate)
			}
		}
	}
	moduleID := dependency.ModuleID
	if moduleID == "" {
		moduleID = dependency.ID
	}
	if moduleID == "" {
		return ""
	}
	return moduleOwner[moduleLookupKey(source, moduleID)]
}

func lockedPackageKey(p *document.Package) string {
	identity := p.ProjectID
	if identity == "" {
		identity = p.Filename
	}
	return strings.Join([]string{
		string(p.Environment),
		string(p.Ecosystem),
		string(p.Provider),
		identity,
	}, "|")
}

func findPackage(doc *document.Lock, id string) *document.Package {
	if doc == nil {
		return nil
	}
	for i := range doc.Packages {
		if lockedPackageKey(&doc.Packages[i]) == id {
			return &doc.Packages[i]
		}
	}
	return nil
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
