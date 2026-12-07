package discovery

import (
	"slices"
	"strings"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/server"
	versionpkg "github.com/mclucy/lucy/version"
)

// SelectionSource records why an installation was selected.
type SelectionSource string

const (
	SourceUnknown  SelectionSource = ""
	SourceInferred SelectionSource = "inferred"
	SourceDeclared SelectionSource = "declared"
	SourceExplicit SelectionSource = "explicit"
	// SourceCoverage selects the installation whose recognized members
	// account for strictly more files than any other candidate's.
	SourceCoverage  SelectionSource = "coverage"
	SourcePreferred SelectionSource = "preferred"
)

// SelectionPolicy controls whether an ambiguous observation may be resolved
// by the read-only preference order.
type SelectionPolicy string

const (
	PolicyUnknown        SelectionPolicy = ""
	PolicyStrict         SelectionPolicy = "strict"
	PolicyPreferModified SelectionPolicy = "prefer_modified"
)

// Expectation narrows candidate installations by identity. Empty fields match
// any value; a concrete version excludes a conflicting concrete observation.
// Unknown observed metadata never conflicts. It describes both an invocation
// filter and the persisted declaration.
type Expectation struct {
	Product     server.Product
	Minecraft   versionpkg.Version
	CoreVersion versionpkg.Version
}

// Request is one selection attempt.
//
//sumtype:decl
type Request interface{ isRequest() }

// InstallationRequest selects an observed installation directly.
type InstallationRequest struct {
	Installation *Installation
}

// ExpectationRequest narrows the candidates by this invocation's filters.
type ExpectationRequest struct {
	Expectation Expectation
}

// DeclarationRequest selects by the persisted declaration.
type DeclarationRequest struct {
	Expectation Expectation
}

// InferredRequest selects the only launchable installation, a coverage
// leader, or the preferred candidate under its policy.
type InferredRequest struct {
	Policy SelectionPolicy
}

func (InstallationRequest) isRequest() {}
func (ExpectationRequest) isRequest()  {}
func (DeclarationRequest) isRequest()  {}
func (InferredRequest) isRequest()     {}

// SelectionOutcome is the closed result of a selection request.
//
//sumtype:decl
type SelectionOutcome interface{ isSelectionOutcome() }

// NoSelection reports that the directory holds no server installation.
type NoSelection struct{}

// Selected names the chosen installation and the reason for the choice.
type Selected struct {
	Installation *Installation
	Source       SelectionSource
}

// AmbiguousSelection reports several equally valid installations.
type AmbiguousSelection struct {
	Matches []Installation
}

// UnmatchedSelection reports that no installation matched an invocation
// filter. Observed lists every observed installation.
type UnmatchedSelection struct {
	Observed []Installation
}

// MissingDeclaredSelection reports that the persisted declaration names no
// installed runtime. Installed lists the launchable installations.
type MissingDeclaredSelection struct {
	Installed []Installation
}

// InvalidSelection reports that no observed installation is launchable.
type InvalidSelection struct {
	Candidates []Installation
}

// UnsupportedSelection reports a request form the selector does not
// implement.
type UnsupportedSelection struct{}

func (NoSelection) isSelectionOutcome()              {}
func (Selected) isSelectionOutcome()                 {}
func (AmbiguousSelection) isSelectionOutcome()       {}
func (UnmatchedSelection) isSelectionOutcome()       {}
func (MissingDeclaredSelection) isSelectionOutcome() {}
func (InvalidSelection) isSelectionOutcome()         {}
func (UnsupportedSelection) isSelectionOutcome()     {}

// IsValid reports whether the selection names a launchable installation.
func (s Selected) IsValid() bool {
	return launchableInstallation(s.Installation)
}

// Product returns the selected installation product.
func (s Selected) Product() server.Product {
	if !s.IsValid() {
		return server.ProductUnknown
	}
	return s.Installation.Identity.Product()
}

// MinecraftVersion returns the selected installation Minecraft version.
func (s Selected) MinecraftVersion() versionpkg.Version {
	if !s.IsValid() {
		return versionpkg.Unknown
	}
	return s.Installation.Identity.MinecraftVersion()
}

// Ecosystem returns the selected installation loader ecosystem.
func (s Selected) Ecosystem() catalog.Ecosystem {
	if !s.IsValid() {
		return catalog.EcosystemUnspecified
	}
	return s.Installation.Identity.Ecosystem()
}

// Select updates the result selection without mutating or reordering members.
// It never writes files. Every non-selected outcome returns *SelectionError.
func (r *Result) Select(request Request) error {
	if r == nil {
		return &SelectionError{Outcome: NoSelection{}}
	}
	if request == nil {
		request = InferredRequest{}
	}
	r.Selection = NoSelection{}
	selectable := r.selectableInstallations()
	switch typed := request.(type) {
	case InstallationRequest:
		return r.selectDirect(typed.Installation, selectable)
	case *InstallationRequest:
		if typed != nil {
			return r.selectDirect(typed.Installation, selectable)
		}
	case ExpectationRequest:
		return r.selectExpectation(&typed.Expectation, selectable)
	case *ExpectationRequest:
		if typed != nil {
			return r.selectExpectation(&typed.Expectation, selectable)
		}
	case DeclarationRequest:
		return r.selectDeclared(&typed.Expectation, selectable)
	case *DeclarationRequest:
		if typed != nil {
			return r.selectDeclared(&typed.Expectation, selectable)
		}
	case InferredRequest:
		return r.selectInferred(typed.Policy, selectable)
	case *InferredRequest:
		if typed != nil {
			return r.selectInferred(typed.Policy, selectable)
		}
	}
	return r.reject(UnsupportedSelection{})
}

// selectDirect applies a caller's direct installation choice. The installation
// must belong to this result and satisfy the launchability evidence.
func (r *Result) selectDirect(
	installation *Installation,
	selectable []*Installation,
) error {
	if slices.Contains(selectable, installation) {
		r.selectCandidate(installation, SourceExplicit)
		return nil
	}
	return r.reject(InvalidSelection{Candidates: slices.Clone(r.Installations)})
}

func (r *Result) selectExpectation(expectation *Expectation, selectable []*Installation) error {
	return r.selectMatching(
		installationsMatchingExpectation(selectable, expectation),
		SourceExplicit,
		func() SelectionOutcome {
			return UnmatchedSelection{Observed: slices.Clone(r.Installations)}
		},
	)
}

// selectDeclared selects by the persisted declaration. A declaration without
// a product names no installed runtime.
func (r *Result) selectDeclared(
	declaration *Expectation,
	selectable []*Installation,
) error {
	if declaration == nil || declaration.Product == server.ProductUnknown {
		return r.reject(MissingDeclaredSelection{Installed: cloneInstallations(selectable)})
	}
	return r.selectMatching(
		installationsMatchingExpectation(selectable, declaration),
		SourceDeclared,
		func() SelectionOutcome {
			return MissingDeclaredSelection{
				Installed: cloneInstallations(selectable),
			}
		},
	)
}

// selectMatching applies one filter outcome: one match selects, no match
// reports none, and several matches stay ambiguous.
func (r *Result) selectMatching(
	matches []*Installation,
	source SelectionSource,
	none func() SelectionOutcome,
) error {
	switch len(matches) {
	case 1:
		r.selectCandidate(matches[0], source)
		return nil
	case 0:
		return r.reject(none())
	default:
		return r.reject(AmbiguousSelection{Matches: cloneInstallations(matches)})
	}
}

// reject records a failed outcome and returns it as the typed selection error.
func (r *Result) reject(outcome SelectionOutcome) error {
	r.Selection = outcome
	return &SelectionError{Outcome: outcome}
}

func (r *Result) selectInferred(
	policy SelectionPolicy,
	selectable []*Installation,
) error {
	switch len(selectable) {
	case 0:
		if len(r.Installations) > 0 {
			return r.reject(InvalidSelection{Candidates: slices.Clone(r.Installations)})
		}
		return r.reject(NoSelection{})
	case 1:
		r.selectCandidate(selectable[0], SourceInferred)
		return nil
	}
	if leading := coverageLeader(selectable); leading != nil {
		r.selectCandidate(leading, SourceCoverage)
		return nil
	}
	if policy == PolicyPreferModified {
		if preferred := preferredInstallation(selectable); preferred != nil {
			r.selectCandidate(preferred, SourcePreferred)
			return nil
		}
	}
	return r.reject(AmbiguousSelection{Matches: cloneInstallations(selectable)})
}

// coverageLeader returns the only candidate whose member coverage is strictly
// higher than every other candidate's. It returns nil for a tie at the top, so
// the caller keeps the existing preference or ambiguity behavior.
func coverageLeader(selectable []*Installation) *Installation {
	var leader *Installation
	highest, tied := 0, false
	for _, installation := range selectable {
		switch coverage := memberCoverage(installation); {
		case coverage > highest:
			highest, leader, tied = coverage, installation, false
		case coverage == highest && leader != nil:
			tied = true
		}
	}
	if tied {
		return nil
	}
	return leader
}

// memberCoverage counts the members that prove this runtime owns the
// directory. Configuration sidecars and unreadable members prove nothing.
func memberCoverage(installation *Installation) int {
	if installation == nil {
		return 0
	}
	coverage := 0
	for _, file := range installation.Files {
		if file.Role == RoleConfiguration || file.Ownership == OwnershipUnreadable {
			continue
		}
		coverage++
	}
	return coverage
}

func (r *Result) selectCandidate(installation *Installation, source SelectionSource) {
	r.Selection = Selected{Installation: installation, Source: source}
}

func (r *Result) selectableInstallations() []*Installation {
	selectable := make([]*Installation, 0, len(r.Installations))
	for index := range r.Installations {
		if launchableInstallation(&r.Installations[index]) {
			selectable = append(selectable, &r.Installations[index])
		}
	}
	return selectable
}

// launchableInstallation reports whether discovery has layout evidence that the
// installation can start. Entry-point members prove launchability.
func launchableInstallation(installation *Installation) bool {
	if installation == nil || !installation.Identity.IsValid() {
		return false
	}
	entry := chooseEntryPoint(installation)
	return entry != nil && entry.Ownership != OwnershipUnreadable
}

// installationMatchesProduct matches the catalogued product first. Products
// outside the server catalog, such as a Paper fork named only by its primary
// identity, match by canonical primary name.
func installationMatchesProduct(
	installation *Installation,
	product server.Product,
) bool {
	if installation == nil || product == server.ProductUnknown {
		return false
	}
	return installation.Identity.Product() == product ||
		strings.EqualFold(
			installation.Identity.PrimaryRef().Name.String(),
			string(product),
		)
}

// installationsMatchingExpectation applies an invocation filter. Empty fields
// match any observed value; concrete expectation versions must equal an
// observed concrete version. Unknown observed metadata never proves a conflict.
func installationsMatchingExpectation(
	installations []*Installation,
	expectation *Expectation,
) []*Installation {
	if expectation == nil {
		return nil
	}
	matches := make([]*Installation, 0, len(installations))
	for _, installation := range installations {
		if !installation.Identity.IsValid() ||
			expectation.Product != server.ProductUnknown &&
				!installationMatchesProduct(installation, expectation.Product) {
			continue
		}
		if concreteVersion(expectation.Minecraft) {
			observed := installation.Identity.MinecraftVersion()
			if concreteVersion(observed) && observed != expectation.Minecraft {
				continue
			}
		}
		if concreteVersion(expectation.CoreVersion) {
			observed := installation.Identity.PrimaryRef().Version
			if concreteVersion(observed) && observed != expectation.CoreVersion {
				continue
			}
		}
		matches = append(matches, installation)
	}
	return matches
}

// chooseEntryPoint prefers a receipt-managed entry point, then a locally
// modified owned entry point, then a readable unmanaged entry point, and
// finally any remaining unreadable entry point. Filesystem timestamps never
// participate.
func firstEntryPoint(installation *Installation) *File {
	for file := range installation.EntryPoints() {
		return file
	}
	return nil
}

func chooseEntryPoint(installation *Installation) *File {
	if installation == nil {
		return nil
	}
	var best *File
	bestRank := -1
	for file := range installation.EntryPoints() {
		rank := entryPointPreference(file.Ownership)
		if rank > bestRank || rank == bestRank && file.Path < best.Path {
			best, bestRank = file, rank
		}
	}
	return best
}

// entryPointPreference ranks entry points for launch: a readable entry point
// outranks an unreadable one, and managed outranks modified.
func entryPointPreference(ownership Ownership) int {
	switch ownership {
	case OwnershipManaged:
		return 3
	case OwnershipModified:
		return 2
	case OwnershipUnreadable:
		return 0
	case OwnershipUnknown, OwnershipUnmanaged:
		return 1
	default:
		return 1
	}
}

func entryPointOwnershipRank(installation *Installation) int {
	best := 0
	for file := range installation.EntryPoints() {
		if rank := file.Ownership.rank(); rank > best {
			best = rank
		}
	}
	return best
}

func preferredInstallation(candidates []*Installation) *Installation {
	if len(candidates) == 0 {
		return nil
	}
	best := candidates[0]
	for _, candidate := range candidates[1:] {
		if preferInstallation(candidate, best) < 0 {
			best = candidate
		}
	}
	return best
}

func preferInstallation(left, right *Installation) int {
	leftTier, leftOrder := productRank(left.Identity)
	rightTier, rightOrder := productRank(right.Identity)
	if leftTier != rightTier {
		return leftTier - rightTier
	}
	if leftOrder != rightOrder {
		return leftOrder - rightOrder
	}
	leftRank, rightRank := entryPointOwnershipRank(left), entryPointOwnershipRank(right)
	if leftRank != rightRank {
		return rightRank - leftRank
	}
	if result := compareIdentities(left.Identity, right.Identity); result != 0 {
		return result
	}
	return strings.Compare(firstEntryPointPath(left), firstEntryPointPath(right))
}

func firstEntryPointPath(installation *Installation) string {
	path := ""
	for file := range installation.EntryPoints() {
		if path == "" || file.Path < path {
			path = file.Path
		}
	}
	return path
}

func cloneInstallations(installations []*Installation) []Installation {
	cloned := make([]Installation, 0, len(installations))
	for _, installation := range installations {
		if installation != nil {
			cloned = append(cloned, *installation)
		}
	}
	return cloned
}
