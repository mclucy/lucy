package info

import (
	"context"
	"path/filepath"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/terminal/style"
	"github.com/mclucy/lucy/version"
	"github.com/mclucy/lucy/workspace"
	"github.com/mclucy/lucy/workspace/discovery"
)

// infoObserveWorkspace is a read-only observation used for installed facts.
// Failure to observe is not an info failure: the project document still
// renders without local facts.
func infoObserveWorkspace(ctx context.Context, root string) *workspace.Workspace {
	if root == "" {
		return nil
	}
	return workspace.Observe(
		ctx,
		root,
		discovery.InferredRequest{Policy: discovery.PolicyPreferModified},
		nil,
	)
}

// infoReadLock reports the workspace lock when one is readable. A missing or
// invalid lock only removes lock-derived matching; it never fails info.
func infoReadLock(root string) *document.Lock {
	if root == "" {
		return nil
	}
	lock, err := document.LockFile(root).Read()
	if err != nil {
		return nil
	}
	return lock
}

// infoInstalledAt reports an installed package only when the workspace
// contains the actual file. The lock may identify which file belongs to the
// project, but it never proves installation by itself.
func infoInstalledAt(
	root string,
	request catalog.Ref,
	observed *workspace.Workspace,
	lock *document.Lock,
) *infoInstalled {
	if observed == nil || len(observed.Packages) == 0 {
		return nil
	}

	locked := infoLockProjectPackages(lock, request)
	matches := make([]workspace.DiscoveredPackage, 0, len(observed.Packages))
	matchedLock := make([]*document.Package, 0, len(observed.Packages))

	// A lock binding names the project; the recorded filename ties that
	// binding to an observed file even when the descriptor uses another id.
	for _, lockedPackage := range locked {
		filename := filepath.Base(lockedPackage.Filename)
		if filename == "" || filename == "." {
			continue
		}
		for _, observedPackage := range observed.Packages {
			if filepath.Base(observedPackage.Path) != filename {
				continue
			}
			matches = append(matches, observedPackage)
			matchedLock = append(matchedLock, lockedPackage)
		}
	}

	if len(matches) == 0 {
		var identityLock *document.Package
		if len(locked) > 0 {
			identityLock = locked[0]
		}
		for _, observedPackage := range observed.Packages {
			if !infoInstalledNameMatches(request, observedPackage.ID) {
				continue
			}
			matches = append(matches, observedPackage)
			matchedLock = append(matchedLock, identityLock)
		}
	}
	if len(matches) == 0 {
		return nil
	}

	if len(matches) > 1 {
		identityMatches := make([]workspace.DiscoveredPackage, 0, len(matches))
		identityLocks := make([]*document.Package, 0, len(matches))
		for index, match := range matches {
			if !infoInstalledNameMatches(request, match.ID) {
				continue
			}
			identityMatches = append(identityMatches, match)
			identityLocks = append(identityLocks, matchedLock[index])
		}
		if len(identityMatches) > 0 {
			matches = identityMatches
			matchedLock = identityLocks
		}
	}

	best := 0
	for index := 1; index < len(matches); index++ {
		if matches[index].Path < matches[best].Path {
			best = index
		}
	}
	installed := matches[best]
	lockedPackage := matchedLock[best]
	versionText := infoVersionText(installed.ID.Version)
	for _, match := range matches {
		if infoVersionText(match.ID.Version) != versionText {
			versionText = ""
			break
		}
	}

	return &infoInstalled{
		Ref:     infoInstalledRef(installed, lockedPackage, request),
		Version: versionText,
		Path:    infoClean(style.DisplayPath(root, installed.Path), infoTextPath),
	}
}

// infoInstalledRef qualifies the installed ref with the upstream project the
// lock or request matched. A local descriptor id may differ from that project
// slug, so it must not be paired with an inferred provider. Without upstream
// attribution the ref stays an honest, unqualified local identity.
func infoInstalledRef(
	installed workspace.DiscoveredPackage,
	lockedPackage *document.Package,
	request catalog.Ref,
) string {
	if lockedPackage != nil {
		provider, name := infoLockPackageIdentity(lockedPackage, request)
		if name != "" {
			if !infoProviderUsable(provider) &&
				infoProviderUsable(request.Provider) {
				provider = request.Provider
			}
			return infoProjectRef(name, provider, version.Any)
		}
	}
	if infoProviderUsable(request.Provider) {
		return infoProjectRef(request.Name.String(), request.Provider, version.Any)
	}
	return infoProjectRef(
		installed.ID.Name.String(),
		catalog.ProviderUnspecified,
		version.Any,
	)
}

func infoLockProjectPackages(
	lock *document.Lock,
	request catalog.Ref,
) []*document.Package {
	if lock == nil {
		return nil
	}
	matches := make([]*document.Package, 0, len(lock.Packages))
	for index := range lock.Packages {
		lockedPackage := &lock.Packages[index]
		if infoLockPackageMatches(lockedPackage, request) {
			matches = append(matches, lockedPackage)
		}
	}
	return matches
}

func infoLockPackageMatches(
	lockedPackage *document.Package,
	request catalog.Ref,
) bool {
	for _, binding := range lockedPackage.Requirements() {
		provider, project, err := document.ParseReference(binding.Reference)
		if err != nil {
			continue
		}
		if infoProjectIdentityMatches(request, provider, project) {
			return true
		}
	}
	provider := lockedPackage.Provider
	if !infoProviderUsable(provider) {
		provider = request.Provider
	}
	if infoProviderUsable(request.Provider) &&
		infoProviderUsable(provider) &&
		request.Provider != provider {
		return false
	}
	return infoNormalizedName(lockedPackage.ProjectID) ==
		infoNormalizedName(request.Name.String())
}

func infoProjectIdentityMatches(
	request catalog.Ref,
	provider catalog.Provider,
	project string,
) bool {
	if infoProviderUsable(request.Provider) &&
		infoProviderUsable(provider) &&
		request.Provider != provider {
		return false
	}
	return infoNormalizedName(project) ==
		infoNormalizedName(request.Name.String())
}

func infoInstalledNameMatches(
	request catalog.Ref,
	identity catalog.VersionedRef,
) bool {
	if infoNormalizedName(identity.Name.String()) !=
		infoNormalizedName(request.Name.String()) {
		return false
	}
	if !infoProviderUsable(request.Provider) {
		return true
	}
	if !infoProviderUsable(identity.Provider) {
		return true
	}
	return request.Provider == identity.Provider
}

func infoLockPackageProvider(
	lockedPackage *document.Package,
) catalog.Provider {
	if infoProviderUsable(lockedPackage.Provider) {
		return lockedPackage.Provider
	}
	provider := catalog.ProviderUnspecified
	for _, binding := range lockedPackage.Requirements() {
		candidate, _, err := document.ParseReference(binding.Reference)
		if err != nil || !infoProviderUsable(candidate) {
			continue
		}
		if provider != catalog.ProviderUnspecified && provider != candidate {
			return catalog.ProviderUnspecified
		}
		provider = candidate
	}
	return provider
}

// infoLockPackageIdentity reports the project identity this lock package
// satisfies for the request. A binding that names the request wins over the
// package's opaque provider project id.
func infoLockPackageIdentity(
	lockedPackage *document.Package,
	request catalog.Ref,
) (catalog.Provider, string) {
	for _, binding := range lockedPackage.Requirements() {
		provider, project, err := document.ParseReference(binding.Reference)
		if err != nil {
			continue
		}
		if infoProjectIdentityMatches(request, provider, project) {
			return provider, project
		}
	}
	return infoLockPackageProvider(lockedPackage), lockedPackage.ProjectID
}

func infoProviderLabel(provider catalog.Provider) string {
	if !infoProviderUsable(provider) {
		return "the provider"
	}
	return provider.Title()
}
