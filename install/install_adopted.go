package install

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"

	"github.com/mclucy/lucy/artifact"
	"github.com/mclucy/lucy/artifactstore"
	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/internal/workspacewrite"
	"github.com/mclucy/lucy/resolve"
	"github.com/mclucy/lucy/upstream"
)

// AdoptedRelease pairs a release the workspace already holds with the manifest
// reference that declares it.
type AdoptedRelease struct {
	Reference string
	Ecosystem catalog.Ecosystem
	Candidate upstream.Candidate
	Path      string
	SHA256    string
	Analysis  *artifact.Analysis
}

// adoptedCandidate answers a catalogue lookup from a release the workspace
// already holds. Adoption declares the installed version, so no catalogue
// query can select different bytes for it. The reference answers the project
// name as written; the project identity answers a demand that names it.
func adoptedCandidate(
	adopted []AdoptedRelease,
	registry catalog.Provider,
	project string,
	ecosystem catalog.Ecosystem,
) (upstream.Candidate, bool) {
	for _, release := range adopted {
		if release.Ecosystem != ecosystem {
			continue
		}
		if release.Candidate.Provider != registry {
			continue
		}
		provider, name, err := document.ParseReference(release.Reference)
		if err != nil || provider != release.Candidate.Provider {
			continue
		}
		if name == project || release.Candidate.ProjectID == project {
			candidate := release.Candidate
			candidate.FileRole = upstream.FilePrimary
			return candidate, true
		}
	}
	return upstream.Candidate{}, false
}

func supersededByAdoption(pkg document.Package, adopted []AdoptedRelease) bool {
	for _, release := range adopted {
		if release.Ecosystem != pkg.Ecosystem || release.Candidate.Provider != pkg.Provider {
			continue
		}
		if release.Candidate.ProjectID == pkg.ProjectID {
			return true
		}
		for _, req := range pkg.Requirements() {
			if req.Reference == release.Reference {
				return true
			}
		}
	}
	return false
}

func adoptionMatchesLock(adopted []AdoptedRelease, lock *document.Lock) bool {
	for _, release := range adopted {
		candidate := release.Candidate
		matches := false
		for _, pkg := range lock.Packages {
			if pkg.Ecosystem == release.Ecosystem && pkg.Provider == candidate.Provider &&
				pkg.ProjectID == candidate.ProjectID && pkg.ReleaseID == candidate.ReleaseID &&
				pkg.FileID == candidate.FileID && pkg.Filename == candidate.Filename &&
				strings.EqualFold(pkg.Hashes["sha256"], release.SHA256) {
				matches = true
				break
			}
		}
		if !matches {
			return false
		}
	}
	return true
}

// prepareAdoptedArtifacts imports the observed bytes of every accepted adopted
// package through one artifact store and records each package's descriptor
// view in a resolution cache. Each import verifies the observed SHA-256 and
// every digest the candidate pinned.
func prepareAdoptedArtifacts(
	ctx context.Context,
	root string,
	adopted []AdoptedRelease,
	target resolve.Target,
	artifacts func() (*artifactstore.Store, error),
) (*resolve.AnalysisCache, error) {
	if len(adopted) == 0 {
		return nil, nil
	}
	store, err := artifacts()
	if err != nil {
		return nil, err
	}
	cache := resolve.NewAnalysisCache()
	for _, release := range adopted {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if release.Analysis == nil {
			return nil, fmt.Errorf("missing local evidence for adopted package %s", release.Reference)
		}
		hashes, err := importAdoptedArtifact(ctx, root, store, release)
		if err != nil {
			return nil, err
		}
		view, err := release.Analysis.Descriptor(
			ctx,
			target.DescriptorLoader(release.Ecosystem),
			string(target.Minecraft),
		)
		if err != nil {
			return nil, fmt.Errorf("read descriptor for adopted package %s: %w", release.Reference, err)
		}
		cache.RecordVerified(release.Candidate, target, release.Ecosystem, view.Modules, hashes)
	}
	return cache, nil
}

// replayAdoptedArtifacts imports the observed bytes of every accepted adopted
// package through one artifact store, seeding it for an offline replay. Each
// import verifies the observed SHA-256 and every digest the candidate pinned.
func replayAdoptedArtifacts(
	ctx context.Context,
	root string,
	adopted []AdoptedRelease,
	artifacts func() (*artifactstore.Store, error),
) error {
	if len(adopted) == 0 {
		return nil
	}
	store, err := artifacts()
	if err != nil {
		return err
	}
	for _, release := range adopted {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, err := importAdoptedArtifact(ctx, root, store, release); err != nil {
			return err
		}
	}
	return nil
}

// importAdoptedArtifact verifies one adopted release's observed bytes against
// its candidate pins and imports them into store. It returns the digests the
// store recorded for the imported object.
func importAdoptedArtifact(
	ctx context.Context,
	root string,
	store *artifactstore.Store,
	release AdoptedRelease,
) (map[string]string, error) {
	if name := release.Candidate.Filename; name == "" ||
		filepath.Base(name) != name || strings.ContainsAny(name, "/\\") {
		return nil, fmt.Errorf("invalid artifact filename %q", name)
	}
	observed := release.Path
	if !filepath.IsAbs(observed) {
		observed = filepath.Join(root, filepath.FromSlash(observed))
	}
	relative, ok := workspaceRelative(root, observed)
	if !ok || release.SHA256 == "" {
		return nil, fmt.Errorf("missing local evidence for adopted package %s", release.Reference)
	}
	if err := workspacewrite.SafePath(root, relative); err != nil {
		return nil, err
	}
	info, err := os.Lstat(observed)
	if err != nil || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("missing local evidence for adopted package %s", release.Reference)
	}
	candidate := release.Candidate
	candidate.Hashes = maps.Clone(release.Candidate.Hashes)
	if candidate.Hashes == nil {
		candidate.Hashes = make(map[string]string, 1)
	}
	if digest := candidate.Hashes["sha256"]; digest != "" &&
		!strings.EqualFold(digest, release.SHA256) {
		return nil, fmt.Errorf("sha256 checksum mismatch for adopted package %s", release.Reference)
	}
	candidate.Hashes["sha256"] = release.SHA256
	_, hashes, err := importFile(store, observed, relative, candidate.Hashes)
	if err != nil {
		return nil, fmt.Errorf("store adopted package %s: %w", release.Reference, err)
	}
	return hashes, nil
}
