package resolve

import (
	"encoding/binary"

	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/upstream"
)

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
				channel: p.Channel, implicit: selected.parent.project != "",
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
