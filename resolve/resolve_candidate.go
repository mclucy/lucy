package resolve

import (
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/upstream"

	versionpkg "github.com/mclucy/lucy/version"
)

// candidateDecision records the first reason a candidate cannot answer a
// request. A later rule may also fail; the first failure is the one reported.
type candidateDecision struct {
	eligible  bool
	rejection Rejection
}

// decideCandidate applies the request's hard filters to one candidate.
func decideCandidate(
	candidate upstream.Candidate,
	request projectRequest,
) (candidateDecision, error) {
	decision := candidateDecision{eligible: true}
	reject := func(rejection Rejection) {
		decision.eligible = false
		if decision.rejection == nil {
			decision.rejection = rejection
		}
	}
	// Remote release hints are advisory. They order candidates, but a build
	// the dependent did not name can still satisfy the dependency.
	constrained := false
	for _, requirement := range request.requirements {
		if requirement.State == document.RequirementDisabled {
			continue
		}
		constrained = true
		switch requirement.Selector {
		case versionpkg.Stable:
			if candidate.Channel != upstream.ReleaseChannelRelease {
				reject(RejectedChannel{})
			}
		case versionpkg.Any, versionpkg.Beta, "":
		default:
			if candidate.Version != requirement.Selector &&
				candidate.ReleaseID != string(requirement.Selector) &&
				candidate.FileID != string(requirement.Selector) &&
				candidate.Filename != string(requirement.Selector) {
				reject(RejectedVersionMismatch{Selector: string(requirement.Selector)})
			}
		}
		if requirement.FilePattern != "" {
			match, err := filepath.Match(requirement.FilePattern, candidate.Filename)
			if err != nil {
				return decision, err
			}
			if !match {
				reject(RejectedFilePattern{Pattern: requirement.FilePattern})
			}
		} else if candidate.FileRole != upstream.FilePrimary &&
			(request.previous == nil || !candidate.SamePublishedFile(&request.previous.Artifact)) {
			// Only the primary file answers an unconstrained requirement. The
			// lock records the file an earlier resolution or adoption chose,
			// and that variant must stay eligible so a later resolution does
			// not silently swap in the release's primary file.
			reject(RejectedPrimaryFile{})
		}
	}
	// A dependency request carries no requirement of its own, so no enabled
	// binding rejects the extra files a release publishes: the sources and dev
	// jars carry a readable descriptor and would otherwise win the version race
	// on publication date alone.
	if !constrained && candidate.FileRole != upstream.FilePrimary {
		reject(RejectedPrimaryFile{})
	}
	return decision, nil
}

// orderCandidates applies the cache order: newest publication first, then the
// previously locked build. The release-channel preference depends on each
// request's selectors, so the caller applies it after reading the cache.
func orderCandidates(
	list []upstream.Candidate,
	pin *document.Package,
) []upstream.Candidate {
	ordered := slices.Clone(list)
	sort.SliceStable(ordered, func(i, j int) bool {
		return ordered[i].PublishedAt.After(ordered[j].PublishedAt)
	})
	if pin != nil {
		for i := range ordered {
			if ordered[i].SamePublishedFile(&pin.Artifact) {
				candidate := ordered[i]
				copy(ordered[1:i+1], ordered[:i])
				ordered[0] = candidate
				break
			}
		}
	}
	return ordered
}

// preferCandidates applies the per-request ordering on top of the cache
// order. The default `any` selector takes a release over a prerelease when both
// exist; `beta` keeps publication order, and `stable` rejects prereleases in
// the candidate loop. Remote release hints then move the builds a dependent
// named to the front; the hints are advisory and another build can still
// satisfy the dependency.
func preferCandidates(
	list []upstream.Candidate,
	requirements []document.RequirementBinding,
	hints []releaseHint,
) []upstream.Candidate {
	prefer := false
	for _, requirement := range requirements {
		if requirement.State != document.RequirementDisabled &&
			(requirement.Selector == versionpkg.Any || requirement.Selector == "") {
			prefer = true
		}
	}
	if prefer {
		ordered := make([]upstream.Candidate, 0, len(list))
		for _, candidate := range list {
			if candidate.Channel == upstream.ReleaseChannelRelease {
				ordered = append(ordered, candidate)
			}
		}
		for _, candidate := range list {
			if candidate.Channel != upstream.ReleaseChannelRelease {
				ordered = append(ordered, candidate)
			}
		}
		list = ordered
	}
	hinted := make(map[string]bool, len(hints))
	for _, hint := range hints {
		if hint.releaseID != "" {
			hinted[hint.releaseID] = true
		}
	}
	if len(hinted) == 0 {
		return list
	}
	ordered := make([]upstream.Candidate, 0, len(list))
	for _, candidate := range list {
		if hinted[candidate.ReleaseID] {
			ordered = append(ordered, candidate)
		}
	}
	for _, candidate := range list {
		if !hinted[candidate.ReleaseID] {
			ordered = append(ordered, candidate)
		}
	}
	return ordered
}

type analysisEntry struct {
	modules []catalog.DescriptorModule
	hashes  map[string]string
}

// AnalysisCache reuses artifact analysis within one resolution session. The
// cache is safe for concurrent use, because speculative analysis runs beside
// the search that may consume it.
type AnalysisCache struct {
	mu      sync.Mutex
	entries map[analysisKey]analysisEntry
	content map[analysisContentKey]analysisEntry
}

func NewAnalysisCache() *AnalysisCache {
	return &AnalysisCache{
		entries: make(map[analysisKey]analysisEntry),
		content: make(map[analysisContentKey]analysisEntry),
	}
}

// has reports whether the cache holds analysis for key. It copies nothing.
func (c *AnalysisCache) has(key analysisKey, expected map[string]string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, hit := c.lookupLocked(key, expected)
	return hit
}

// RecordVerified records descriptor modules of an artifact whose bytes the
// caller already verified and made available for replay.
func (c *AnalysisCache) RecordVerified(candidate upstream.Candidate, target Target, ecosystem catalog.Ecosystem, modules []catalog.DescriptorModule, hashes map[string]string) {
	key := analysisKeyFor(candidate, target.DescriptorLoader(ecosystem), target.Minecraft)
	c.put(key, analysisEntry{modules: modules, hashes: hashes})
}

// SeedPrevious records the analysis a lock already carries. A locked package
// names its artifact and hashes, so a pinned candidate whose lock recorded its
// modules needs no materialization or reopen. Packages without recorded
// modules are skipped: an absent module list does not prove the artifact has
// none. Packages whose modules finalization trimmed are skipped too, because
// the trimmed list omits descriptors that a different selection may need. A
// descriptor reader selects its files by loader and Minecraft version, so a
// package resolved for previousTarget is seeded only when both match target.
func (c *AnalysisCache) SeedPrevious(previous []document.Package, previousTarget, target Target) {
	if previousTarget.Minecraft == "" || previousTarget.Minecraft != target.Minecraft {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := range previous {
		p := &previous[i]
		if p.Artifact.Filename == "" || len(p.Artifact.Modules) == 0 || p.ModuleCoverage == document.ModuleCoverageFiltered {
			continue
		}
		loader := target.DescriptorLoader(p.Ecosystem)
		if previousTarget.DescriptorLoader(p.Ecosystem) != loader {
			continue
		}
		candidate := upstream.Candidate{Artifact: p.Artifact}
		key := analysisKeyFor(candidate, loader, target.Minecraft)
		// A shared cache may seed the same lock again for another search.
		if _, hit := c.lookupLocked(key, p.Artifact.Hashes); hit {
			continue
		}
		c.putLocked(key, analysisEntry{
			modules: p.Artifact.Modules,
			hashes:  p.Artifact.Hashes,
		})
	}
}

func (c *AnalysisCache) get(key analysisKey, expected map[string]string) (analysisEntry, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, hit := c.lookupLocked(key, expected)
	if !hit {
		return analysisEntry{}, false
	}
	entry.modules = cloneModules(entry.modules)
	return entry, true
}

// lookupLocked resolves an entry without copying its modules. The caller
// holds the cache mutex.
func (c *AnalysisCache) lookupLocked(key analysisKey, expected map[string]string) (analysisEntry, bool) {
	entry, hit := c.entries[key]
	if hit && matchesAnalysisHashes(entry.hashes, expected) {
		return analysisEntry{modules: entry.modules, hashes: entry.hashes}, true
	}
	if expected["sha256"] == "" {
		return analysisEntry{}, false
	}
	entry, hit = c.content[key.contentKey(expected["sha256"])]
	if !hit || !matchesAnalysisHashes(entry.hashes, expected) {
		return analysisEntry{}, false
	}
	hashes := make(map[string]string, len(expected))
	for algorithm := range expected {
		hashes[algorithm] = entry.hashes[algorithm]
	}
	return analysisEntry{modules: entry.modules, hashes: hashes}, true
}

func matchesAnalysisHashes(actual, expected map[string]string) bool {
	for algorithm, digest := range expected {
		if value, found := actual[algorithm]; !found || digest != "" && !strings.EqualFold(value, digest) {
			return false
		}
	}
	return true
}

func (c *AnalysisCache) put(key analysisKey, entry analysisEntry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.putLocked(key, entry)
}

// putLocked stores an entry. The caller holds the cache mutex.
func (c *AnalysisCache) putLocked(key analysisKey, entry analysisEntry) {
	entry.modules = cloneModules(entry.modules)
	c.entries[key] = entry
	if digest := entry.hashes["sha256"]; digest != "" {
		c.content[key.contentKey(digest)] = entry
	}
}

type analysisKey struct {
	provider                              catalog.Provider
	project, release, file, url, filename string
	loader                                catalog.Ecosystem
	minecraft                             versionpkg.Version
}

type analysisContentKey struct {
	digest, extension string
	loader            catalog.Ecosystem
	minecraft         versionpkg.Version
}

func (key analysisKey) contentKey(digest string) analysisContentKey {
	return analysisContentKey{
		digest:    strings.ToLower(digest),
		extension: strings.ToLower(filepath.Ext(key.filename)),
		loader:    key.loader,
		minecraft: key.minecraft,
	}
}

func analysisKeyFor(c upstream.Candidate, loader catalog.Ecosystem, minecraft versionpkg.Version) analysisKey {
	return analysisKey{c.Provider, c.ProjectID, c.ReleaseID, c.FileID, c.URL, c.Filename, loader, minecraft}
}

func cloneModules(modules []catalog.DescriptorModule) []catalog.DescriptorModule {
	if len(modules) == 0 {
		return nil
	}
	out := make([]catalog.DescriptorModule, len(modules))
	for i, module := range modules {
		out[i] = module
		out[i].Provides = slices.Clone(module.Provides)
		out[i].Dependencies = slices.Clone(module.Dependencies)
	}
	return out
}
