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
	r.Selection = UnsupportedSelection{}
	return &SelectionError{Outcome: UnsupportedSelection{}}
}

// selectDirect applies a caller's direct installation choice. The installation
// must belong to this result and satisfy the launchability evidence.
func (r *Result) selectDirect(
	installation *Installation,
	selectable []*Installation,
) error {
	for _, candidate := range selectable {
		if candidate == installation {
			r.selectCandidate(candidate, SourceExplicit)
			return nil
		}
	}
	r.Selection = InvalidSelection{
		Candidates: copyInstallations(r.Installations),
	}
	return &SelectionError{
		Outcome: InvalidSelection{
			Candidates: copyInstallations(r.Installations),
		},
	}
}

// selectExpectation filters the launchable installations by identity. It never
// supplies a fact that discovery did not observe.
func (r *Result) selectExpectation(
	expectation *Expectation,
	selectable []*Installation,
) error {
	matches := installationsMatchingExpectation(selectable, expectation)
	switch len(matches) {
	case 1:
		r.selectCandidate(matches[0], SourceExplicit)
		return nil
	case 0:
		outcome := UnmatchedSelection{
			Observed: copyInstallations(r.Installations),
		}
		r.Selection = outcome
		return &SelectionError{Outcome: outcome}
	default:
		outcome := AmbiguousSelection{
			Matches: cloneInstallations(matches),
		}
		r.Selection = outcome
		return &SelectionError{Outcome: outcome}
	}
}

func (r *Result) selectDeclared(
	declaration *Expectation,
	selectable []*Installation,
) error {
	matches := installationsMatchingDeclaration(selectable, declaration)
	switch len(matches) {
	case 1:
		r.selectCandidate(matches[0], SourceDeclared)
		return nil
	case 0:
		outcome := MissingDeclaredSelection{
			Installed: cloneInstallations(selectable),
		}
		r.Selection = outcome
		return &SelectionError{Outcome: outcome}
	default:
		outcome := AmbiguousSelection{
			Matches: cloneInstallations(matches),
		}
		r.Selection = outcome
		return &SelectionError{Outcome: outcome}
	}
}

func (r *Result) selectInferred(
	policy SelectionPolicy,
	selectable []*Installation,
) error {
	switch len(selectable) {
	case 0:
		if len(r.Installations) > 0 {
			outcome := InvalidSelection{
				Candidates: copyInstallations(r.Installations),
			}
			r.Selection = outcome
			return &SelectionError{Outcome: outcome}
		}
		r.Selection = NoSelection{}
		return &SelectionError{Outcome: NoSelection{}}
	case 1:
		r.selectCandidate(selectable[0], SourceInferred)
		return nil
	default:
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
	}
	outcome := AmbiguousSelection{Matches: cloneInstallations(selectable)}
	r.Selection = outcome
	return &SelectionError{Outcome: outcome}
}

// coverageLeader returns the only candidate whose member coverage is strictly
// higher than every other candidate's. It returns nil for a tie at the top, so
// the caller keeps the existing preference or ambiguity behavior.
func coverageLeader(selectable []*Installation) *Installation {
	var leader *Installation
	highest := 0
	tied := false
	for _, installation := range selectable {
		coverage := memberCoverage(installation)
		switch {
		case coverage > highest:
			highest = coverage
			leader = installation
			tied = false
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
// directory. Entry points, payloads, and libraries are files the recognizer
// proved belong to the runtime, so the runtime the directory was built around
// owns the most of them. Configuration sidecars do not show which runtime was
// installed, and unreadable members prove nothing.
func memberCoverage(installation *Installation) int {
	if installation == nil {
		return 0
	}
	coverage := 0
	for _, file := range installation.Files {
		if file.Role == RoleConfiguration ||
			file.Ownership == OwnershipUnreadable {
			continue
		}
		coverage++
	}
	return coverage
}

func (r *Result) selectCandidate(
	installation *Installation,
	source SelectionSource,
) {
	r.Selection = Selected{
		Installation: installation,
		Source:       source,
	}
}

func (r *Result) selectableInstallations() []*Installation {
	selectable := make([]*Installation, 0, len(r.Installations))
	for index := range r.Installations {
		installation := &r.Installations[index]
		if !launchableInstallation(installation) {
			continue
		}
		selectable = append(selectable, installation)
	}
	return selectable
}

// launchableInstallation reports whether discovery has layout evidence that the
// installation can start. Entry-point members prove launchability; they never
// enter Selection.
func launchableInstallation(installation *Installation) bool {
	if installation == nil || !installation.Identity.IsValid() ||
		firstEntryPoint(installation) == nil {
		return false
	}
	entry := chooseEntryPoint(installation)
	return entry != nil && entry.Ownership != OwnershipUnreadable
}

// A known version conflict excludes an installation. Missing metadata does not
// establish a conflict or prove equality between candidates; selection still
// requires one matching installation.
func installationsMatchingDeclaration(
	installations []*Installation,
	declaration *Expectation,
) []*Installation {
	if declaration == nil || declaration.Product == server.ProductUnknown {
		return nil
	}
	return installationsMatchingExpectation(installations, declaration)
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
	if installation.Identity.Product() == product {
		return true
	}
	return strings.EqualFold(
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
		if !installation.Identity.IsValid() {
			continue
		}
		if expectation.Product != server.ProductUnknown &&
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

func firstEntryPoint(installation *Installation) *File {
	if installation == nil {
		return nil
	}
	for file := range installation.EntryPoints() {
		return file
	}
	return nil
}

// chooseEntryPoint prefers a receipt-managed entry point, then a locally
// modified owned entry point, then a readable unmanaged entry point, and
// finally any remaining unreadable entry point. Filesystem timestamps never participate.
func chooseEntryPoint(installation *Installation) *File {
	if installation == nil {
		return nil
	}
	var firstReadable, unreadable, modified, managed *File
	for file := range installation.EntryPoints() {
		if file.Ownership == OwnershipUnreadable {
			if unreadable == nil || file.Path < unreadable.Path {
				unreadable = file
			}
			continue
		}
		if firstReadable == nil || file.Path < firstReadable.Path {
			firstReadable = file
		}
		if file.Ownership == OwnershipModified &&
			(modified == nil || file.Path < modified.Path) {
			modified = file
		}
		if file.Ownership == OwnershipManaged &&
			(managed == nil || file.Path < managed.Path) {
			managed = file
		}
	}
	if managed != nil {
		return managed
	}
	if modified != nil {
		return modified
	}
	if firstReadable != nil {
		return firstReadable
	}
	return unreadable
}

func entryPointOwnershipRank(installation *Installation) int {
	best := 0
	for file := range installation.EntryPoints() {
		rank := 0
		switch file.Ownership {
		case OwnershipManaged:
			rank = 4
		case OwnershipModified:
			rank = 3
		case OwnershipUnreadable:
			rank = 2
		case OwnershipUnmanaged:
			rank = 1
		case OwnershipUnknown:
		}
		if rank > best {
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
	leftRank := entryPointOwnershipRank(left)
	rightRank := entryPointOwnershipRank(right)
	if leftRank != rightRank {
		return rightRank - leftRank
	}
	if result := strings.Compare(identityKey(left.Identity), identityKey(right.Identity)); result != 0 {
		return result
	}
	return strings.Compare(firstEntryPointPath(left), firstEntryPointPath(right))
}

func firstEntryPointPath(installation *Installation) string {
	if installation == nil {
		return ""
	}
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
		if installation == nil {
			continue
		}
		cloned = append(cloned, *installation)
	}
	return cloned
}

func copyInstallations(installations []Installation) []Installation {
	return slices.Clone(installations)
}
