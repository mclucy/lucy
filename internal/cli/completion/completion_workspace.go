package completion

import (
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/mclucy/lucy/app"
	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/resolve"
	"github.com/mclucy/lucy/serverregistry"
	"github.com/mclucy/lucy/version"
	"github.com/spf13/cobra"
)

// FlagServer names the root persistent flag that selects a registered server.
const FlagServer = "server"

// CompletionDirectory resolves the directory completion reads workspace files
// from. Completion runs before ResolveServer, so --server is resolved here
// without failing the shell when the name is unknown; fallback names the
// invocation directory.
func CompletionDirectory(cmd *cobra.Command, fallback string) string {
	name, err := cmd.Root().PersistentFlags().GetString(FlagServer)
	if err != nil || name == "" {
		return fallback
	}
	paths, err := (app.Paths{}).Resolve()
	if err != nil {
		return fallback
	}
	entry, ok := resolveServerForCompletion(
		serverregistry.NewAt(paths.Data), name)
	if !ok {
		return fallback
	}
	return entry.Path
}

func ScriptCandidates(root string) []CompletionCandidate {
	manifest, ok := readManifest(root)
	if !ok {
		return nil
	}
	candidates := make([]CompletionCandidate, 0, len(manifest.Scripts))
	for _, name := range slices.Sorted(maps.Keys(manifest.Scripts)) {
		candidates = append(candidates, CompletionCandidate{Value: name})
	}
	return candidates
}

// serverResolutionBudget bounds registry observation during completion. A slow
// unrelated workspace falls back to the invocation directory instead of
// stalling Tab.
const serverResolutionBudget = 300 * time.Millisecond

func resolveServerForCompletion(
	registry *serverregistry.Registry,
	name string,
) (serverregistry.Entry, bool) {
	type result struct {
		entry serverregistry.Entry
		err   error
	}
	done := make(chan result, 1)
	go func() {
		entry, err := registry.Resolve(name)
		done <- result{entry: entry, err: err}
	}()
	select {
	case resolved := <-done:
		return resolved.entry, resolved.err == nil
	case <-time.After(serverResolutionBudget):
		return serverregistry.Entry{}, false
	}
}

// RegisteredServerCandidates lists names that select exactly one available
// server. Duplicate names stay out because Resolve rejects them as ambiguous.
func RegisteredServerCandidates() []CompletionCandidate {
	paths, err := (app.Paths{}).Resolve()
	if err != nil {
		return nil
	}
	entries, ok := listServersForCompletion(
		serverregistry.NewAt(paths.Data))
	if !ok {
		return nil
	}
	counts := make(map[string]int, len(entries))
	for _, entry := range entries {
		if entry.State == serverregistry.StateAvailable && entry.Name != "" {
			counts[entry.Name]++
		}
	}
	candidates := make([]CompletionCandidate, 0, len(entries))
	for _, entry := range entries {
		if entry.State != serverregistry.StateAvailable ||
			entry.Name == "" ||
			counts[entry.Name] != 1 {
			continue
		}
		candidates = append(candidates, CompletionCandidate{
			Value:       entry.Name,
			Description: entry.Path,
		})
	}
	return sortedUniqueCandidates(candidates)
}

// listServersForCompletion bounds registry observation. A failed or incomplete
// scan yields no suggestions because uniqueness cannot be inferred from it.
func listServersForCompletion(
	registry *serverregistry.Registry,
) ([]serverregistry.Entry, bool) {
	type result struct {
		entries []serverregistry.Entry
		err     error
	}
	done := make(chan result, 1)
	go func() {
		entries, err := registry.List()
		done <- result{entries: entries, err: err}
	}()
	select {
	case listed := <-done:
		return listed.entries, listed.err == nil
	case <-time.After(serverResolutionBudget):
		return nil, false
	}
}

// LockPackageCandidates lists the packages the current lock resolves, both as
// "provider:project" references and as bare project names that resolve to one
// reference.
func LockPackageCandidates(root string) []CompletionCandidate {
	lock, ok := readLock(root)
	if !ok {
		return nil
	}
	references := make(map[string]map[string]struct{}, len(lock.Packages))
	for _, pkg := range lock.Packages {
		if pkg.Provider == catalog.ProviderUnspecified || pkg.ProjectID == "" {
			continue
		}
		if references[pkg.ProjectID] == nil {
			references[pkg.ProjectID] = make(map[string]struct{})
		}
		references[pkg.ProjectID][pkg.Provider.String()+":"+pkg.ProjectID] = struct{}{}
	}
	candidates := make([]CompletionCandidate, 0, len(lock.Packages)*2)
	for _, pkg := range lock.Packages {
		if pkg.Provider == catalog.ProviderUnspecified || pkg.ProjectID == "" {
			continue
		}
		description := string(pkg.Environment) + "/" +
			pkg.Ecosystem.String() + " " + pkg.Version.String()
		candidates = append(candidates, CompletionCandidate{
			Value:       pkg.Provider.String() + ":" + pkg.ProjectID,
			Description: description,
		})
		if len(references[pkg.ProjectID]) == 1 {
			candidates = append(candidates, CompletionCandidate{
				Value:       pkg.ProjectID,
				Description: description,
			})
		}
	}
	return sortedUniqueCandidates(candidates)
}

// EffectivePackageEcosystem returns the ecosystem remove selects when the
// caller does not name one. It mirrors servedEcosystem for an unobserved
// workspace.
func EffectivePackageEcosystem(root string) string {
	manifest, ok := readManifest(root)
	if !ok {
		return ""
	}
	target := resolve.Target{Product: manifest.Server.Core.Product}
	if runtime, ok := target.PackageRuntime(); ok {
		return runtime.String()
	}
	if manifest.Server.Core.Repository != "" {
		return catalog.EcosystemPaper.String()
	}
	if manifest.MCDR != nil {
		return catalog.EcosystemMCDR.String()
	}
	return ""
}

// ManifestRootCandidates lists the package requirements declared in the
// manifest, both as "provider:project" keys and as bare project names that are
// unique among the selected requirements. Pass an empty ecosystem to select
// every ecosystem.
func ManifestRootCandidates(root, ecosystem string) []CompletionCandidate {
	manifest, ok := readManifest(root)
	if !ok {
		return nil
	}
	lock, _ := readLock(root)
	type packageSet struct {
		ecosystem catalog.Ecosystem
		packages  map[string]document.Requirement
	}
	filter := ecosystem
	sets := make([]packageSet, 0, len(manifest.Server.Packages)+1)
	for candidate, packages := range manifest.Server.Packages {
		if filter != "" && candidate.String() != filter {
			continue
		}
		sets = append(sets, packageSet{ecosystem: candidate, packages: packages})
	}
	if manifest.MCDR != nil &&
		(filter == "" || filter == catalog.EcosystemMCDR.String()) {
		sets = append(sets, packageSet{
			ecosystem: catalog.EcosystemMCDR,
			packages:  manifest.MCDR.Packages,
		})
	}
	slices.SortFunc(sets, func(a, b packageSet) int {
		return strings.Compare(a.ecosystem.String(), b.ecosystem.String())
	})
	type manifestRoot struct {
		key         string
		project     string
		ecosystem   catalog.Ecosystem
		requirement document.Requirement
	}
	roots := make([]manifestRoot, 0, len(manifest.Server.Packages)+1)
	projectCounts := make(map[string]int)
	for _, set := range sets {
		packages := set.packages
		keys := make([]string, 0, len(packages))
		for key := range packages {
			keys = append(keys, key)
		}
		slices.Sort(keys)
		for _, key := range keys {
			requirement := packages[key]
			if key == "" || requirement.State == document.RequirementDisabled {
				continue
			}
			_, project, _ := strings.Cut(key, ":")
			if project != "" {
				projectCounts[project]++
			}
			roots = append(roots, manifestRoot{
				key:         key,
				project:     project,
				ecosystem:   set.ecosystem,
				requirement: requirement,
			})
		}
	}
	candidates := make([]CompletionCandidate, 0, len(roots)*2)
	for _, declaredRoot := range roots {
		description := declaredRoot.ecosystem.Title()
		if selector := declaredRoot.requirement.Selector; selector != "" &&
			selector != version.Any {
			description += " " + selector.String()
		}
		candidates = append(candidates, CompletionCandidate{
			Value:       declaredRoot.key,
			Description: description,
		})
		if declaredRoot.project != "" &&
			projectCounts[declaredRoot.project] == 1 &&
			manifestBareReference(lock, declaredRoot.project, declaredRoot.key) {
			candidates = append(candidates, CompletionCandidate{
				Value:       declaredRoot.project,
				Description: description,
			})
		}
	}
	return sortedUniqueCandidates(candidates)
}

// manifestBareReference reports whether a bare project name resolves to the
// exact manifest root, which is what remove and upgrade match. Without a lock
// the name is not provably unambiguous, so it stays out.
func manifestBareReference(
	lock *document.Lock,
	project, key string,
) bool {
	if lock == nil {
		return false
	}
	reference, err := lock.LookupReference(project)
	return err == nil && reference == key
}

// CompletePackageToken completes a package reference at the token's current
// segment. Returned values replace the whole token, as cobra appends them
// verbatim.
func CompletePackageToken(
	token string,
	candidates []CompletionCandidate,
	allowVersion bool,
) []CompletionCandidate {
	base, version, hasVersion := strings.Cut(token, "@")
	if hasVersion {
		if !allowVersion {
			return nil
		}
		resolvable := false
		for _, candidate := range candidates {
			if strings.EqualFold(candidate.Value, base) {
				resolvable = true
				break
			}
		}
		if !resolvable {
			return nil
		}
		versions := FilterByPrefix(StaticVersionCandidates(), version)
		offered := make([]CompletionCandidate, 0, len(versions))
		for _, candidate := range versions {
			candidate.Value = base + "@" + candidate.Value
			offered = append(offered, candidate)
		}
		return offered
	}
	offered := make([]CompletionCandidate, 0, len(candidates))
	seen := make(map[string]bool, len(candidates))
	add := func(candidate CompletionCandidate) {
		if candidate.Value == "" || seen[candidate.Value] {
			return
		}
		seen[candidate.Value] = true
		offered = append(offered, candidate)
	}
	if strings.Contains(token, ":") {
		for _, candidate := range FilterByPrefix(candidates, token) {
			add(candidate)
		}
		return offered
	}
	for _, candidate := range FilterByPrefix(candidates, token) {
		if strings.HasSuffix(candidate.Value, ":") {
			add(candidate)
		}
	}
	bare := make([]CompletionCandidate, 0, len(candidates))
	for _, candidate := range candidates {
		if !strings.Contains(candidate.Value, ":") &&
			hasPrefixFold(candidate.Value, token) {
			bare = append(bare, candidate)
		}
	}
	bareProjects := make(map[string]bool, len(bare))
	for _, candidate := range bare {
		add(candidate)
		bareProjects[strings.ToLower(candidate.Value)] = true
	}
	// A project without a unique bare alias is still reachable through its
	// full references, so offer those rather than hiding it.
	for _, candidate := range candidates {
		_, project, ok := strings.Cut(candidate.Value, ":")
		if !ok || project == "" {
			continue
		}
		if hasPrefixFold(project, token) &&
			!bareProjects[strings.ToLower(project)] {
			add(candidate)
		}
	}
	return offered
}

// PackageRegistryPrefixCandidates offers the "provider:" prefix so a user can
// then complete that provider's projects.
func PackageRegistryPrefixCandidates(
	providers ...catalog.Provider,
) []CompletionCandidate {
	if len(providers) == 0 {
		providers = catalog.PackageRegistries()
	}
	candidates := make([]CompletionCandidate, 0, len(providers))
	for _, provider := range providers {
		if provider == catalog.ProviderUnspecified ||
			provider == catalog.ProviderUnknown {
			continue
		}
		candidates = append(candidates, CompletionCandidate{
			Value:       provider.String() + ":",
			Description: provider.Title() + " packages",
		})
	}
	return sortedUniqueCandidates(candidates)
}

func hasPrefixFold(value, prefix string) bool {
	return strings.HasPrefix(strings.ToLower(value), strings.ToLower(prefix))
}
