package install

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/mclucy/lucy/artifact"
	"github.com/mclucy/lucy/artifactstore"
	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/internal/workspacewrite"
)

// localRuntimeFile is one observed runtime file the workspace already holds,
// with the digests discovery recorded for it. A file satisfies an artifact
// only when every trusted digest it pins, and the observed SHA-256, match its
// bytes; a name or role never stands in for that proof.
type localRuntimeFile struct {
	root, path, rel string
	digests         map[string]string
	// storePath is the verified artifact store object this file was imported
	// as. It carries no hash map, so every request builds its own.
	storePath string
}

func newLocalRuntimeFiles(root string, observed []AdoptedRuntimeFile) []localRuntimeFile {
	files := make([]localRuntimeFile, 0, len(observed))
	for _, file := range observed {
		digest := normalizeDigest(file.ExpectedSHA256)
		path := file.Path
		if !filepath.IsAbs(path) {
			path = filepath.Join(root, filepath.FromSlash(path))
		}
		relative, ok := workspaceRelative(root, path)
		if !ok || digest == "" {
			continue
		}
		digests := map[string]string{"sha256": digest}
		for algorithm, value := range file.ExpectedHashes {
			if value = normalizeDigest(value); value != "" {
				digests[algorithm] = value
			}
		}
		files = append(files, localRuntimeFile{
			root:    root,
			path:    path,
			rel:     relative,
			digests: digests,
		})
	}
	return files
}

func normalizeDigest(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}

// localMaterialize imports an artifact the observed runtime proves instead of
// transferring it. A miss leaves the caller on the configured acquisition
// path.
func (s *downloadStore) localMaterialize(
	ctx context.Context,
	a *catalog.Artifact,
) (artifact.MaterializedFile, bool, error) {
	if len(s.local) == 0 || a.Embedded != "" {
		return artifact.MaterializedFile{}, false, nil
	}
	pins := make(map[string]string, len(a.Hashes)+1)
	for algorithm, digest := range a.Hashes {
		if digest = normalizeDigest(digest); digest != "" {
			pins[algorithm] = digest
		}
	}
	if len(pins) == 0 {
		return artifact.MaterializedFile{}, false, nil
	}
	s.localMu.Lock()
	defer s.localMu.Unlock()
	for index := range s.local {
		file := &s.local[index]
		if !file.matches(pins) {
			continue
		}
		if file.storePath != "" {
			return file.materialization(pins), true, nil
		}
		if !confined(file) {
			continue
		}
		expected := maps.Clone(pins)
		expected["sha256"] = file.digests["sha256"]
		if err := ctx.Err(); err != nil {
			return artifact.MaterializedFile{}, false, err
		}
		err := s.importLocal(file, expected)
		switch {
		case err == nil:
			return file.materialization(expected), true, nil
		case errors.Is(err, errArtifactDigestMismatch),
			errors.Is(err, os.ErrNotExist),
			errors.Is(err, errSourceUnreadable):
			// The workspace copy changed, vanished, or became unreadable
			// after observation. Try the next observed copy, then fall back
			// to normal acquisition.
			continue
		default:
			return artifact.MaterializedFile{}, false, err
		}
	}
	return artifact.MaterializedFile{}, false, nil
}

// materialization returns a fresh digest map for one request: the store's
// SHA-256 and only the digests that request pinned. The cached digest map
// stays private, so a later request cannot change a map already returned to
// an earlier caller.
func (f *localRuntimeFile) materialization(requested map[string]string) artifact.MaterializedFile {
	hashes := make(map[string]string, len(requested)+1)
	hashes["sha256"] = f.digests["sha256"]
	for algorithm := range requested {
		hashes[algorithm] = f.digests[algorithm]
	}
	return artifact.MaterializedFile{Path: f.storePath, Hashes: hashes}
}

// matches first rejects files any known digest already disproves, then
// digests only the missing pinned algorithms and the observed SHA-256 in one
// pass over the file. Computed digests are cached before comparison, so a
// non-matching file never hashes twice.
func (f *localRuntimeFile) matches(pins map[string]string) bool {
	needed := map[string]string{"sha256": f.digests["sha256"]}
	for algorithm, digest := range pins {
		if known := f.digests[algorithm]; known != "" {
			if !strings.EqualFold(known, digest) {
				return false
			}
		} else {
			needed[algorithm] = ""
		}
	}
	if len(needed) == 1 {
		return true
	}
	if !confined(f) {
		return false
	}
	computed, err := DigestFile(f.path, needed)
	if err != nil {
		return false
	}
	maps.Copy(f.digests, computed)
	for algorithm, digest := range pins {
		if !strings.EqualFold(f.digests[algorithm], digest) {
			return false
		}
	}
	return true
}

func confined(file *localRuntimeFile) bool {
	info, err := os.Lstat(file.path)
	return err == nil && info.Mode().IsRegular() &&
		workspacewrite.SafePath(file.root, file.rel) == nil
}

func (s *downloadStore) importLocal(
	file *localRuntimeFile,
	expected map[string]string,
) error {
	store, err := artifactstore.Open()
	if err != nil {
		return err
	}
	defer store.Close()
	object, _, err := importFile(store, file.path, file.rel, expected)
	if err != nil {
		return err
	}
	file.storePath = store.Path(object.Digest)
	return nil
}

// importServer imports the core and inputs a metadata resolver pinned and
// attaches a SHA-256 the observed runtime proved when the artifact lacks one.
// It never downloads or replaces an existing pin: the existing map is cloned
// and the proven digest added, so the caller's lock is never mutated and an
// artifact that already pins SHA-256 keeps its exact values. It reports
// whether any artifact gained a SHA-256.
func (s *downloadStore) importServer(
	ctx context.Context,
	server document.LockedServer,
) (document.LockedServer, bool, error) {
	if len(s.local) == 0 {
		return server, false, nil
	}
	server.Inputs = slices.Clone(server.Inputs)
	changed := false
	artifacts := make([]*catalog.Artifact, 0, len(server.Inputs)+1)
	artifacts = append(artifacts, &server.Artifact)
	for index := range server.Inputs {
		artifacts = append(artifacts, &server.Inputs[index])
	}
	for _, entry := range artifacts {
		materialized, matched, err := s.localMaterialize(ctx, entry)
		if err != nil {
			return server, false, err
		}
		if !matched {
			continue
		}
		proven := normalizeDigest(materialized.Hashes["sha256"])
		if proven == "" || normalizeDigest(entry.Hashes["sha256"]) != "" {
			continue
		}
		hashes := maps.Clone(entry.Hashes)
		if hashes == nil {
			hashes = make(map[string]string, 1)
		}
		hashes["sha256"] = proven
		entry.Hashes = hashes
		changed = true
	}
	return server, changed, nil
}

// withProvenServer returns old carrying the server digests the observed
// runtime proved. It keeps every pin the lock already carried and returns old
// itself when the proof added nothing, so an unchanged lock keeps its exact
// bytes and pointer identity.
func withProvenServer(
	old *document.Lock,
	server document.LockedServer,
	changed bool,
) *document.Lock {
	if !changed {
		return old
	}
	enriched := *old
	enriched.Server = server
	enriched.Packages = slices.Clone(old.Packages)
	enriched.Files = slices.Clone(old.Files)
	return &enriched
}
