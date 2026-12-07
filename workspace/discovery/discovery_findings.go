package discovery

import (
	"slices"
	"sort"
)

// Finding is one typed observation condition.
//
//sumtype:decl
type Finding interface{ isFinding() }

// UnreadableFile reports an artifact whose bytes could not be read.
type UnreadableFile struct {
	Path  string
	Cause error
}

// ConflictingIdentities reports several runtimes claiming one entry point.
type ConflictingIdentities struct {
	Path       string
	Paths      []string
	Identities []Identity
}

// InvalidIdentity reports an installation whose observed identity is not
// canonical.
type InvalidIdentity struct {
	Path     string
	Identity Identity
}

// UnknownArtifact reports a root-level artifact that no recognizer claimed.
type UnknownArtifact struct {
	Path string
}

// ReceiptError reports that the local installation receipt could not be read
// or verified.
type ReceiptError struct {
	Path  string
	Cause error
}

// OwnershipError reports a recorded file whose content could not be checked.
type OwnershipError struct {
	Path     string
	Identity Identity
	Cause    error
}

// ModifiedFile reports a recorded file whose content changed after install.
type ModifiedFile struct {
	Path     string
	Identity Identity
}

// UnmanagedInstallation reports a launchable runtime that the selected layout
// did not use.
type UnmanagedInstallation struct {
	Identity  Identity
	Ownership Ownership
}

// AutomaticSelection reports a runtime chosen without an explicit request.
type AutomaticSelection struct {
	Identity    Identity
	Competitors []Identity
}

// AmbiguousInstallations reports several equally valid runtime candidates.
type AmbiguousInstallations struct {
	Identities []Identity
}

// UnmatchedInstallations reports that no runtime matched the request.
type UnmatchedInstallations struct {
	Identities []Identity
}

// MissingDeclaredInstallation reports that the persisted declaration names no
// installed runtime.
type MissingDeclaredInstallation struct{}

func (UnreadableFile) isFinding()              {}
func (ConflictingIdentities) isFinding()       {}
func (InvalidIdentity) isFinding()             {}
func (UnknownArtifact) isFinding()             {}
func (ReceiptError) isFinding()                {}
func (OwnershipError) isFinding()              {}
func (ModifiedFile) isFinding()                {}
func (UnmanagedInstallation) isFinding()       {}
func (AutomaticSelection) isFinding()          {}
func (AmbiguousInstallations) isFinding()      {}
func (UnmatchedInstallations) isFinding()      {}
func (MissingDeclaredInstallation) isFinding() {}

// Result is one discovery observation. Installations are immutable after
// Discover except for ownership labels applied by ObserveOwnership. Selection
// is the explicit read-only choice made by Select.
type Result struct {
	Installations []Installation
	Diagnostics   []Finding
	Selection     SelectionOutcome
}

// Selected returns the current selection only when it names a launchable
// installation.
func (r *Result) Selected() *Selected {
	if r == nil {
		return nil
	}
	selected, ok := r.Selection.(Selected)
	if !ok || !selected.IsValid() {
		return nil
	}
	return &selected
}

// FindInstallation returns the installation whose member paths and roles
// exactly match the given evidence. It returns nil when no installation
// matches.
func (r *Result) FindInstallation(members map[string]FileRole) *Installation {
	if r == nil || len(members) == 0 {
		return nil
	}
	for index := range r.Installations {
		installation := &r.Installations[index]
		if installationMatchesMembers(installation, members) {
			return installation
		}
	}
	return nil
}

func installationMatchesMembers(
	installation *Installation,
	members map[string]FileRole,
) bool {
	if installation == nil || len(installation.Files) != len(members) {
		return false
	}
	for _, file := range installation.Files {
		role, ok := members[file.Path]
		if !ok || role != file.Role {
			return false
		}
	}
	return true
}

// SelectionFindings derives the conditions of the current selection outcome.
// Nothing is cached, so a changed selection never leaves stale findings behind.
func (r *Result) SelectionFindings() []Finding {
	if r == nil || r.Selection == nil {
		return nil
	}
	switch selection := r.Selection.(type) {
	case NoSelection, UnsupportedSelection:
		return nil
	case Selected:
		return r.selectedFindings(selection)
	case AmbiguousSelection:
		return []Finding{AmbiguousInstallations{
			Identities: installationIdentities(selection.Matches),
		}}
	case UnmatchedSelection:
		return []Finding{UnmatchedInstallations{
			Identities: r.observedIdentities(),
		}}
	case MissingDeclaredSelection:
		return []Finding{MissingDeclaredInstallation{}}
	case InvalidSelection:
		return nil
	}
	return nil
}

func (r *Result) selectedFindings(selected Selected) []Finding {
	if !selected.IsValid() {
		return nil
	}
	findings := make([]Finding, 0, 4)
	if selected.Source == SourcePreferred || selected.Source == SourceCoverage {
		findings = append(findings, AutomaticSelection{
			Identity:    selected.Installation.Identity,
			Competitors: r.competingIdentities(),
		})
	}
	for index := range r.Installations {
		installation := &r.Installations[index]
		if installation == selected.Installation ||
			!launchableInstallation(installation) {
			continue
		}
		entry := chooseEntryPoint(installation)
		if entry == nil || entry.Ownership == OwnershipManaged {
			continue
		}
		findings = append(findings, UnmanagedInstallation{
			Identity:  installation.Identity,
			Ownership: entry.Ownership,
		})
	}
	return findings
}

// observedIdentities lists every valid identity a filter could have matched.
func (r *Result) observedIdentities() []Identity {
	identities := make([]Identity, 0, len(r.Installations))
	for index := range r.Installations {
		installation := &r.Installations[index]
		if !installation.Identity.IsValid() {
			continue
		}
		identities = append(identities, installation.Identity)
	}
	return uniqueIdentities(identities)
}

// installationIdentities returns the valid identities of installations,
// without duplicates.
func installationIdentities(installations []Installation) []Identity {
	identities := make([]Identity, 0, len(installations))
	for index := range installations {
		installation := &installations[index]
		if !installation.Identity.IsValid() {
			continue
		}
		identities = append(identities, installation.Identity)
	}
	return uniqueIdentities(identities)
}

func (r *Result) competingIdentities() []Identity {
	if r == nil {
		return nil
	}
	selected := r.Selected()
	if selected == nil {
		return nil
	}
	identities := make([]Identity, 0, len(r.Installations))
	for index := range r.Installations {
		installation := &r.Installations[index]
		if installation == selected.Installation ||
			!launchableInstallation(installation) {
			continue
		}
		identities = append(identities, installation.Identity)
	}
	return uniqueIdentities(identities)
}

// uniqueIdentities sorts the caller-owned slice and compacts equal canonical
// identities in place.
func uniqueIdentities(identities []Identity) []Identity {
	sort.SliceStable(identities, func(i, j int) bool {
		return compareIdentities(identities[i], identities[j]) < 0
	})
	unique := identities[:0]
	last := ""
	for _, identity := range identities {
		key := identityKey(identity)
		if len(unique) > 0 && key == last {
			continue
		}
		last = key
		unique = append(unique, identity)
	}
	clear(identities[len(unique):])
	return unique
}

func sortedUnique(paths []string) []string {
	if len(paths) == 0 {
		return nil
	}
	slices.Sort(paths)
	unique := paths[:0]
	for _, path := range paths {
		if len(unique) > 0 && unique[len(unique)-1] == path {
			continue
		}
		unique = append(unique, path)
	}
	return unique
}
