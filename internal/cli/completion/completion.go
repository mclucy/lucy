// Package completion builds shell completion candidates from workspace and
// machine state. It depends only on model packages so command wiring can
// import it without a cycle.
package completion

import (
	"slices"
	"strings"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/document"
	"github.com/spf13/cobra"
)

type CompletionCandidate struct {
	Value       string
	Description string
}

// FilterByPrefix keeps candidates whose Value starts with prefix,
// matching case-insensitively.
func FilterByPrefix(
	candidates []CompletionCandidate,
	prefix string,
) []CompletionCandidate {
	if prefix == "" {
		return candidates
	}
	lower := strings.ToLower(prefix)
	var out []CompletionCandidate
	for _, c := range candidates {
		if strings.HasPrefix(strings.ToLower(c.Value), lower) {
			out = append(out, c)
		}
	}
	return out
}

// ToCobraCompletions formats candidates as cobra's "value\tDescription" lines.
func ToCobraCompletions(candidates []CompletionCandidate) []string {
	out := make([]string, 0, len(candidates))
	for _, c := range candidates {
		if c.Description != "" {
			out = append(out, c.Value+"\t"+c.Description)
		} else {
			out = append(out, c.Value)
		}
	}
	return out
}

// CompleteNoFiles offers candidates without shell file completion.
func CompleteNoFiles(
	candidates []CompletionCandidate,
) ([]string, cobra.ShellCompDirective) {
	return ToCobraCompletions(candidates), cobra.ShellCompDirectiveNoFileComp
}

// CompleteFiles offers candidates and keeps shell file completion, for flags
// whose value may be a real path.
func CompleteFiles(
	candidates []CompletionCandidate,
) ([]string, cobra.ShellCompDirective) {
	return ToCobraCompletions(candidates), cobra.ShellCompDirectiveDefault
}

// CompleteNothing disables completion without offering any candidate.
func CompleteNothing() ([]string, cobra.ShellCompDirective) {
	return nil, cobra.ShellCompDirectiveNoFileComp
}

// sortedUniqueCandidates drops entries with an empty value, keeps the first
// candidate for each value, and sorts the result by value.
func sortedUniqueCandidates(
	candidates []CompletionCandidate,
) []CompletionCandidate {
	unique := make(map[string]CompletionCandidate, len(candidates))
	for _, candidate := range candidates {
		if candidate.Value == "" {
			continue
		}
		if _, exists := unique[candidate.Value]; !exists {
			unique[candidate.Value] = candidate
		}
	}
	values := make([]string, 0, len(unique))
	for value := range unique {
		values = append(values, value)
	}
	slices.Sort(values)
	sorted := make([]CompletionCandidate, 0, len(values))
	for _, value := range values {
		sorted = append(sorted, unique[value])
	}
	return sorted
}

func StaticStatusLogoCandidates() []CompletionCandidate {
	return []CompletionCandidate{
		{Value: "small", Description: "Compact logo (default)"},
		{Value: "none", Description: "Hide the logo"},
		{Value: "large", Description: "Full-size logo"},
	}
}

// StaticSearchEcosystemCandidates lists the ecosystems offered in the search rollout.
func StaticSearchEcosystemCandidates() []CompletionCandidate {
	return []CompletionCandidate{
		{Value: catalog.EcosystemFabric.String(), Description: "Fabric mods"},
		{Value: catalog.EcosystemQuilt.String(), Description: "Quilt mods"},
		{Value: catalog.EcosystemForge.String(), Description: "Forge mods"},
		{Value: catalog.EcosystemNeoForge.String(), Description: "NeoForge mods"},
		{Value: catalog.EcosystemBukkit.String(), Description: "Bukkit/Spigot plugins"},
		{Value: catalog.EcosystemPaper.String(), Description: "Paper plugins"},
	}
}

func StaticSearchRegistryCandidates() []CompletionCandidate {
	providers := catalog.PackageRegistries()
	candidates := make([]CompletionCandidate, 0, len(providers))
	for _, provider := range providers {
		candidates = append(candidates, CompletionCandidate{
			Value:       provider.String(),
			Description: provider.Title(),
		})
	}
	return candidates
}

func StaticVersionCandidates() []CompletionCandidate {
	return []CompletionCandidate{
		{Value: "any", Description: "Latest version, any stability (default)"},
		{Value: "stable", Description: "Latest stable release, no betas"},
		{Value: "beta", Description: "Latest version, allow pre-releases"},
	}
}

// ResolveLockReference resolves a native module name to the single manifest
// reference the current lock binds it to. An empty result means the lock
// resolves no such package; an error means the name is ambiguous and the
// caller must supply an explicit "provider:project".
func ResolveLockReference(root, name string) (string, error) {
	lock, err := document.LockFile(root).Read()
	if err != nil {
		return "", nil
	}
	return lock.LookupReference(name)
}
