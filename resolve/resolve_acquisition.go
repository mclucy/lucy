package resolve

import (
	"context"
	"encoding/binary"
	"slices"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/upstream"
)

func (p ModuleProblem) acquirable() bool {
	return len(p.Missing) != 0 || len(p.bundled) != 0
}

// This is only a filter. A declared alias or bundled identity can disappear
// from the effective graph, so the projected binding must still prove supply.
func (s *packageSearch) declaredNeed(r projectRequest, modules []catalog.DescriptorModule) *ModuleProblem {
	for _, m := range modules {
		for _, id := range moduleIdentities(m) {
			key := s.request.Target.ModuleIdentity(r.key.environment, m.Ecosystem, id)
			for i := range r.missing {
				problem := &r.missing[i]
				for _, ids := range [][]string{problem.Missing, problem.bundled} {
					for _, needed := range ids {
						if key == s.request.Target.ModuleIdentity(r.parent.environment, r.parent.ecosystem, needed) {
							return problem
						}
					}
				}
			}
		}
	}
	return nil
}

// SupplierConflict names one inspected supplier that cannot coexist with a
// declared root. It is evidence about the tried builds, not a project ban.
type SupplierConflict struct {
	Supplier string
	Root     string
}

func (s *packageSearch) noteSupplierConflict(
	r projectRequest, modules []catalog.DescriptorModule, other projectKey,
) bool {
	if len(r.missing) == 0 {
		return false
	}
	refs := declaredReferences(&s.chosen[other].pkg, s.request.Manifest)
	if len(refs) == 0 {
		return false
	}
	need := s.declaredNeed(r, modules)
	if need == nil || len(need.Missing) == 0 {
		return false
	}
	if need.SupplierConflict == nil {
		need.SupplierConflict = &SupplierConflict{Supplier: r.key.ref().String(), Root: refs[0]}
	}
	return true
}

// A bundle can hide demand for a previously installed file. Try the exact
// pin before accepting that substitution, without listing other builds.
func (s *packageSearch) retain(ctx context.Context, graph projectedGraph) (*searchFailure, bool) {
	if !slices.ContainsFunc(graph.packages, func(p document.Package) bool {
		return slices.ContainsFunc(p.Modules, func(m catalog.DescriptorModule) bool { return m.NestedPath != "" })
	}) {
		return nil, false
	}
	choices := &alternatives{}
	for i := range graph.packages {
		parent := packageKey(&graph.packages[i])
		for _, key := range s.locked[parent] {
			prior := s.previous.byProject[key]
			if s.chosen[key] != nil || prior.Root() {
				continue
			}
			pin, ok := LockedCandidate(prior)
			if !ok {
				continue
			}
			analysis := s.prefetch.analyze(ctx, pin, key.ecosystem)
			if analysis.fatal != nil || analysis.descriptor != nil || len(analysis.modules) == 0 {
				continue
			}
			pin.Hashes, pin.Modules = analysis.hashes, analysis.modules
			r := projectRequest{key: key, parent: parent}
			failure := s.place(r, pin)
			if failure != nil {
				continue
			}
			failure = s.trySupplier(ctx, r, pin, choices)
			s.remove(key)
			if failure == nil || failure.aborted {
				return failure, true
			}
		}
	}
	return nil, false
}

// Acquisition order is irrelevant after all pending requests have been checked.
// Keep this evidence within one search. Blockers belong to a particular descent
// and are not reusable when a different parent acquired the same file.
type acquisitionMemo struct {
	builds map[acquisitionBuild]uint64
	failed map[string]acquisitionFailure
}

type acquisitionFailure struct {
	cause, unavailable error
}

type acquisitionBuild struct {
	project                                       projectKey
	release, file, filename, url, digest, version string
	role                                          upstream.FileRole
	channel                                       upstream.ReleaseChannel
	implicit                                      bool
	// The lock and the catalogue can supply different immutable hints for one file.
	hints *upstream.ProjectDependency
}

// Intern the selected files so that each failed graph stores only a sequence
// of small IDs, in the projection's canonical project order.
func (m *acquisitionMemo) key(packages []document.Package, chosen map[projectKey]*selection) string {
	if m.builds == nil {
		m.builds = make(map[acquisitionBuild]uint64)
		m.failed = make(map[string]acquisitionFailure)
	}
	key := make([]byte, 0, len(packages))
	for i := range packages {
		p := &packages[i]
		project := packageKey(p)
		selected := chosen[project]
		if selected.buildID == 0 {
			build := acquisitionBuild{
				project: project, release: p.ReleaseID, file: p.FileID, filename: p.Filename, url: p.URL,
				digest: p.Hashes["sha256"], version: string(p.Version), role: selected.role,
				channel: p.Channel, implicit: selected.parent != nil,
			}
			if len(p.Dependencies) != 0 {
				build.hints = &p.Dependencies[0]
			}
			id, ok := m.builds[build]
			if !ok {
				id = uint64(len(m.builds)) + 1
				m.builds[build] = id
			}
			selected.buildID = id
		}
		key = binary.AppendUvarint(key, selected.buildID)
	}
	return string(key)
}
