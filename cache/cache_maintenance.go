package cache

import (
	"time"

	"github.com/mclucy/lucy/cas"
)

const manifestFilename = "cache.json"

type key string

// ResetReport counts unique objects actually removed, collapsing shared URL
// references. Removed lists the paths of those objects.
type ResetReport struct {
	TotalFreedSize int64
	FileCount      int
	Removed        []string
}

// maintainLocked drops expired entries, then evicts until each kind fits its
// quota. It reports the digests and keys it dropped.
func (h *handler) maintainLocked(removed []cas.Digest) ([]cas.Digest, []key, error) {
	var dropped []key
	drop := func(k key) error {
		digest, err := cas.ParseDigest(h.index.entries[k].ContentHash)
		if err != nil {
			return err
		}
		removed = append(removed, digest)
		dropped = append(dropped, k)
		h.index.delete(k)
		return nil
	}
	for _, k := range expiredEntries(h.index.entries, time.Now()) {
		if err := drop(k); err != nil {
			return nil, nil, err
		}
	}
	for _, target := range evictionCandidates(h.index.entries, h.config) {
		if err := drop(target.key); err != nil {
			return nil, nil, err
		}
	}
	return removed, dropped, nil
}

func (h *handler) collectCandidatesLocked(digests []cas.Digest) error {
	references, err := h.referencesLocked()
	if err != nil {
		return err
	}
	for _, digest := range digests {
		if _, kept := references[digest]; kept {
			continue
		}
		if _, err := h.store.Remove(digest); err != nil {
			return err
		}
	}
	return nil
}

func (h *handler) collectAllLocked(report *ResetReport) error {
	removed, err := h.store.Sweep(func() (map[cas.Digest]struct{}, func() error, error) {
		references, err := h.referencesLocked()
		return references, nil, err
	})
	if report != nil {
		for _, object := range removed {
			report.TotalFreedSize += object.Size
			report.FileCount++
			report.Removed = append(report.Removed, h.store.Path(object.Digest))
		}
	}
	return err
}

// referencesLocked collects the digests the index still references. A malformed
// content hash fails the sweep: an unknowable reference set must not authorize
// deletion.
func (h *handler) referencesLocked() (map[cas.Digest]struct{}, error) {
	references := make(map[cas.Digest]struct{}, len(h.index.entries))
	for _, entry := range h.index.entries {
		digest, err := cas.ParseDigest(entry.ContentHash)
		if err != nil {
			return nil, err
		}
		references[digest] = struct{}{}
	}
	return references, nil
}
