package completion

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/filetrack"
)

// DeclaredFileCandidates lists the paths the workspace currently tracks.
func DeclaredFileCandidates(root string) []CompletionCandidate {
	files := declaredTrackedFiles(root)
	candidates := make([]CompletionCandidate, 0, len(files))
	for _, file := range files {
		candidates = append(candidates, CompletionCandidate{Value: file.Path})
	}
	return uniqueCandidates(candidates)
}

// declaredTrackedFiles prefers the manifest declarations and falls back to the
// lock when only an installed workspace remains. A present but unusable
// target yields no declarations, and completion never opens a non-regular
// file.
func declaredTrackedFiles(root string) []document.TrackedFile {
	if manifest, ok := readManifest(root); ok {
		return manifest.Files
	}
	if exists, _ := documentState(root, document.ManifestFilename); exists {
		return nil
	}
	if lock, ok := readLock(root); ok {
		return lock.Files
	}
	return nil
}

// FileHistoryCandidates lists declared paths first, then every path the
// history mentions, so paths no longer tracked stay completable.
func FileHistoryCandidates(root string) []CompletionCandidate {
	declared := DeclaredFileCandidates(root)
	events, err := filetrack.History(root, "")
	if err != nil {
		return declared
	}
	candidates := make([]CompletionCandidate, 0, len(declared)+len(events))
	candidates = append(candidates, declared...)
	for _, event := range events {
		for _, change := range event.Changes {
			candidates = append(candidates, CompletionCandidate{
				Value: change.Path,
			})
		}
	}
	return uniqueCandidates(candidates)
}

// AcceptedHashCandidates lists the accepted revisions of one path with the
// event that accepted each digest.
func AcceptedHashCandidates(root, path string) []CompletionCandidate {
	if path == "" {
		return nil
	}
	events, err := filetrack.History(root, path)
	if err != nil {
		return nil
	}
	candidates := make([]CompletionCandidate, 0, len(events))
	for _, event := range events {
		for _, change := range event.Changes {
			if !change.Accepted || change.After == nil {
				continue
			}
			candidates = append(candidates, CompletionCandidate{
				Value:       change.After.Hash(),
				Description: fmt.Sprintf("Event #%d", event.Sequence),
			})
		}
	}
	return uniqueCandidates(candidates)
}

// RevisionSequenceCandidates lists the 1-based event sequences that accepted
// a revision of one path.
func RevisionSequenceCandidates(root, path string) []CompletionCandidate {
	if path == "" {
		return nil
	}
	events, err := filetrack.History(root, path)
	if err != nil {
		return nil
	}
	candidates := make([]CompletionCandidate, 0, len(events))
	for _, event := range events {
		accepted := false
		for _, change := range event.Changes {
			if change.Accepted {
				accepted = true
				break
			}
		}
		if !accepted {
			continue
		}
		candidates = append(candidates, CompletionCandidate{
			Value:       strconv.FormatUint(event.Sequence, 10),
			Description: fmt.Sprintf("Event #%d", event.Sequence),
		})
	}
	return uniqueCandidates(candidates)
}

// uniqueCandidates drops empty values and keeps the first candidate for each
// exact value, preserving insertion order.
func uniqueCandidates(
	candidates []CompletionCandidate,
) []CompletionCandidate {
	seen := make(map[string]bool, len(candidates))
	unique := make([]CompletionCandidate, 0, len(candidates))
	for _, candidate := range candidates {
		if candidate.Value == "" {
			continue
		}
		if seen[candidate.Value] {
			continue
		}
		seen[candidate.Value] = true
		unique = append(unique, candidate)
	}
	return unique
}

// FilterTrackedPathCandidates keeps candidates the completion protocol can
// carry. It drops tabs and line breaks that would split a candidate. A path
// that begins with an option marker is offered only after the user starts a
// path with "./"; a bare suggestion would parse as an option instead.
func FilterTrackedPathCandidates(
	candidates []CompletionCandidate,
	prefix string,
) []CompletionCandidate {
	pathForm := strings.HasPrefix(prefix, "./")
	prefix = strings.TrimPrefix(prefix, "./")
	filtered := FilterByPrefix(candidates, prefix)
	offered := make([]CompletionCandidate, 0, len(filtered))
	seen := make(map[string]bool, len(filtered))
	for _, candidate := range filtered {
		// The shell token is trimmed, so leading or trailing whitespace would
		// complete a different path. Tabs and line breaks split candidates.
		if strings.TrimSpace(candidate.Value) != candidate.Value ||
			strings.ContainsAny(candidate.Value, "\r\n\t") {
			continue
		}
		switch {
		case pathForm:
			candidate.Value = "./" + candidate.Value
		case strings.HasPrefix(candidate.Value, "-"):
			continue
		}
		if seen[candidate.Value] {
			continue
		}
		seen[candidate.Value] = true
		offered = append(offered, candidate)
	}
	return offered
}
