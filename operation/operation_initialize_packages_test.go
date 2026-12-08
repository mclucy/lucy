package operation

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/mclucy/lucy/cache"
	"github.com/mclucy/lucy/catalog"
	documentpkg "github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/install"
	"github.com/mclucy/lucy/linkmode"
	"github.com/mclucy/lucy/upstream"
	versionpkg "github.com/mclucy/lucy/version"
)

// packageMapperTestSource answers the artifact-mapper and release lookups that
// package adoption consumes. Each provider identifies the file independently
// and lists its own releases, so a test controls which upstreams recognize the
// jar and which of them can select a release.
type packageMapperTestSource struct {
	initializeTestSource
	mappers  map[catalog.Provider]fakePackageMapper
	releases map[catalog.Provider][]upstream.Candidate
	// unidentified adds a jar without a readable descriptor, so initialization
	// has to identify it through the upstream lookup.
	unidentified bool

	// artifactURL and artifactSHA256 locate the jar every release points at.
	// initializePackageMapperLayout sets them after serving the jar.
	artifactURL    string
	artifactSHA256 string
}

// mapperTestProviders are the hash lookups the fake source publishes, in
// trial order.
var mapperTestProviders = []catalog.Provider{
	catalog.ProviderModrinth,
	catalog.ProviderCurseForge,
}

func (s packageMapperTestSource) HashLookups() []upstream.HashLookup {
	lookups := make([]upstream.HashLookup, 0, len(mapperTestProviders))
	for _, provider := range mapperTestProviders {
		mapper, ok := s.mappers[provider]
		if !ok {
			continue
		}
		lookups = append(lookups, fakeHashLookup{
			fakePackageMapper: mapper,
			candidates:        s.releases[provider],
			url:               s.artifactURL,
			sha256:            s.artifactSHA256,
		})
	}
	return lookups
}

// ResolveArtifactsByHash reports the lookups that fail, so identification sees
// the incomplete results this source configures instead of an empty answer.
// Every artifact gets the same failure set, matching what each lookup would
// report for the package files this fixture serves.
func (s packageMapperTestSource) ResolveArtifactsByHash(
	_ context.Context,
	artifacts []upstream.ArtifactFingerprint,
) []upstream.Lookup {
	outcomes := make([]upstream.Lookup, len(artifacts))
	for i := range outcomes {
		outcomes[i] = upstream.Miss{}
		var failures []upstream.ProviderError
		for _, provider := range mapperTestProviders {
			mapper, ok := s.mappers[provider]
			if !ok || mapper.err == nil {
				continue
			}
			failures = append(failures, upstream.ProviderError{
				Provider: provider,
				Err:      mapper.err,
			})
		}
		if len(failures) > 0 {
			outcomes[i] = upstream.Failed{Errors: failures}
		}
	}
	return outcomes
}

func (s packageMapperTestSource) Candidates(
	_ context.Context,
	provider catalog.Provider,
	_ string,
	_ string,
	_ catalog.Ecosystem,
) ([]upstream.Candidate, error) {
	out := slices.Clone(s.releases[provider])
	for i := range out {
		out[i].URL = s.artifactURL
		out[i].Hashes = map[string]string{"sha256": s.artifactSHA256}
	}
	return out, nil
}

// packageMapperInstallSource hands the installer's release lookups to the same
// fake catalogue the operation service uses. Resolution of the adopted lock
// runs through the installer, so without this its candidate list is empty.
type packageMapperInstallSource struct {
	initializeInstallSource
	catalogue packageMapperTestSource
}

func (s packageMapperInstallSource) Candidates(
	ctx context.Context,
	registry catalog.Provider,
	project, minecraft string,
	ecosystem catalog.Ecosystem,
) ([]upstream.Candidate, error) {
	return s.catalogue.Candidates(ctx, registry, project, minecraft, ecosystem)
}

// fakePackageMapper names the project a provider recognizes and whose
// releases the test lists. err makes the lookup fail the way an unreachable
// upstream does.
type fakePackageMapper struct {
	provider catalog.Provider
	name     catalog.Name
	version  versionpkg.Version
	err      error
}

func (m fakePackageMapper) Provider() catalog.Provider { return m.provider }

// fakeHashLookup answers a hash lookup with the first listed release. A
// provider with no listed release does not recognize the file.
type fakeHashLookup struct {
	fakePackageMapper
	candidates []upstream.Candidate
	url        string
	sha256     string
}

func (m fakeHashLookup) ReleasesByHash(
	_ context.Context,
	artifacts []upstream.ArtifactFingerprint,
) []upstream.ArtifactReleaseLookup {
	answers := make([]upstream.ArtifactReleaseLookup, len(artifacts))
	for i := range answers {
		switch {
		case m.err != nil:
			answers[i].Err = m.err
		case len(m.candidates) == 0:
			continue
		default:
			candidate := m.candidates[0]
			candidate.URL = m.url
			candidate.Hashes = map[string]string{"sha256": m.sha256}
			answers[i].Matched = true
			answers[i].Release = upstream.Release{
				Ref: catalog.VersionedRef{
					Name:      m.name,
					Provider:  m.provider,
					Ecosystem: catalog.EcosystemFabric,
					Version:   m.version,
				},
				Candidate:         candidate,
				MinecraftVersions: []string{"1.21.1"},
				Loaders:           []string{"fabric"},
			}
		}
	}
	return answers
}

func (m fakeHashLookup) ServerSideByName(
	context.Context,
	string,
) (upstream.ProjectServerSide, bool, error) {
	return upstream.ProjectServerSide{}, false, nil
}

// releaseCandidate is one published release of a project, as the upstream
// catalogue lists it.
func releaseCandidate(
	provider catalog.Provider,
	projectID string,
	version string,
) upstream.Candidate {
	return upstream.Candidate{
		Artifact: catalog.Artifact{
			Provider:  provider,
			ProjectID: projectID,
			ReleaseID: "release-" + version,
			Version:   versionpkg.Version(version),
			Filename:  "example.jar",
		},
		FileRole: upstream.FilePrimary,
	}
}

// initializePackageMapperLayout initializes a fabric server holding one mod
// jar that every mapper examines, and returns the root with the written
// manifest and lock.
func initializePackageMapperLayout(
	t *testing.T,
	source packageMapperTestSource,
) (string, *documentpkg.Manifest, *documentpkg.Lock) {
	t.Helper()
	root, _ := initializePackageMapperResult(t, source)
	return root, readManifest(t, root), readLock(t, root)
}

// initializePackageMapperResult initializes the same layout and returns the
// whole result, so a test can inspect the warnings it records.
func initializePackageMapperResult(
	t *testing.T,
	source packageMapperTestSource,
) (string, *InitResult) {
	t.Helper()
	root := t.TempDir()
	writeFabricTestLauncher(t, root, "0.19.5", "1.21.1")
	modPath := filepath.Join(root, "mods", "example.jar")
	writeInitializeTestJar(t, modPath, map[string]string{
		"fabric.mod.json": `{"schemaVersion":1,"id":"example","version":"1.0.0"}`,
	})
	if source.unidentified {
		writeInitializeTestJar(
			t,
			filepath.Join(root, "mods", "unidentified.jar"),
			map[string]string{"data.txt": "no descriptor"},
		)
	}
	jar := readFileBytes(t, modPath)
	var artifactDownloads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		artifactDownloads.Add(1)
		_, _ = w.Write(jar)
	}))
	t.Cleanup(server.Close)
	digest := sha256.Sum256(jar)
	source.artifactURL = server.URL + "/example.jar"
	source.artifactSHA256 = hex.EncodeToString(digest[:])
	svc := newInitializeTestServiceWithSource(t, source)
	network := cache.New(t.TempDir(), cache.DefaultCacheConfig(), http.DefaultClient, nil)
	svc.install = install.NewService(install.Dependencies{
		Source:    packageMapperInstallSource{catalogue: source},
		Network:   network,
		Registry:  svc.registry,
		Logger:    svc.logger,
		Link:      linkmode.Clone,
		Artifacts: operationTestArtifacts(t),
	})
	result, err := svc.Initialize(
		t.Context(),
		root,
		InitOptions{},
	)
	if err != nil {
		t.Fatalf("Initialize: %v", err)
	}
	if got := artifactDownloads.Load(); got != 0 {
		t.Fatalf("initialization downloaded %d artifacts that were already installed", got)
	}
	return root, result
}

// A file only CurseForge recognizes becomes managed under its
// provider-qualified reference and project identity.
func TestInitializeAdoptsCurseForgeOnlyMatch(t *testing.T) {
	_, manifest, lock := initializePackageMapperLayout(t, packageMapperTestSource{
		mappers: map[catalog.Provider]fakePackageMapper{
			catalog.ProviderCurseForge: {provider: catalog.ProviderCurseForge, name: "example", version: "1.0.0"},
		},
		releases: map[catalog.Provider][]upstream.Candidate{
			catalog.ProviderCurseForge: {releaseCandidate(catalog.ProviderCurseForge, "123", "1.0.0")},
		},
	})
	requirements := manifest.Server.Packages[catalog.EcosystemFabric]
	requirement, ok := requirements["curseforge:example"]
	if !ok {
		t.Fatalf("manifest packages = %v, want curseforge:example", requirements)
	}
	if got := requirement.Selector.String(); got != "1.0.0" {
		t.Fatalf("requirement selector = %q, want 1.0.0", got)
	}
	if len(lock.Packages) != 1 {
		t.Fatalf("lock packages = %d, want 1", len(lock.Packages))
	}
	if got := lock.Packages[0].Provider; got != catalog.ProviderCurseForge {
		t.Fatalf("lock provider = %q, want curseforge", got)
	}
	if got := lock.Packages[0].ProjectID; got != "123" {
		t.Fatalf("lock project ID = %q, want 123", got)
	}
}

// When both upstreams recognize the file, Modrinth is tried first and wins;
// CurseForge does not claim the same jar.
func TestInitializePrefersModrinthWhenBothMatch(t *testing.T) {
	_, manifest, lock := initializePackageMapperLayout(t, packageMapperTestSource{
		mappers: map[catalog.Provider]fakePackageMapper{
			catalog.ProviderModrinth:   {provider: catalog.ProviderModrinth, name: "example", version: "1.0.0"},
			catalog.ProviderCurseForge: {provider: catalog.ProviderCurseForge, name: "example", version: "1.0.0"},
		},
		releases: map[catalog.Provider][]upstream.Candidate{
			catalog.ProviderModrinth:   {releaseCandidate(catalog.ProviderModrinth, "abcd1234", "1.0.0")},
			catalog.ProviderCurseForge: {releaseCandidate(catalog.ProviderCurseForge, "123", "1.0.0")},
		},
	})
	requirements := manifest.Server.Packages[catalog.EcosystemFabric]
	if len(requirements) != 1 {
		t.Fatalf("manifest packages = %v, want only modrinth:example", requirements)
	}
	if _, ok := requirements["modrinth:example"]; !ok {
		t.Fatalf("manifest packages = %v, want modrinth:example", requirements)
	}
	if len(lock.Packages) != 1 {
		t.Fatalf("lock packages = %d, want 1", len(lock.Packages))
	}
	if got := lock.Packages[0].Provider; got != catalog.ProviderModrinth {
		t.Fatalf("lock provider = %q, want modrinth", got)
	}
	if got := lock.Packages[0].ProjectID; got != "abcd1234" {
		t.Fatalf("lock project ID = %q, want abcd1234", got)
	}
}

// Without any configured mapper, an installed package stays unmanaged: the
// declaration gains no requirement and the file is left in place.
func TestInitializeLeavesPackageUnmanagedWithoutMapper(t *testing.T) {
	root, manifest, lock := initializePackageMapperLayout(
		t,
		packageMapperTestSource{},
	)
	if got := len(manifest.Server.Packages[catalog.EcosystemFabric]); got != 0 {
		t.Fatalf("manifest packages = %d, want none", got)
	}
	if got := len(lock.Packages); got != 0 {
		t.Fatalf("lock packages = %d, want none", got)
	}
	readFileBytes(t, filepath.Join(root, "mods", "example.jar"))
}

// A failed lookup leaves packages unmanaged and reports the provider failure
// once per affected file, including files without a descriptor.
func TestInitializeLeavesPackageUnmanagedWhenHashLookupFails(t *testing.T) {
	_, result := initializePackageMapperResult(t, packageMapperTestSource{
		unidentified: true,
		mappers: map[catalog.Provider]fakePackageMapper{
			catalog.ProviderModrinth: {
				provider: catalog.ProviderModrinth,
				name:     "example",
				version:  "1.0.0",
				err:      errors.New("modrinth unavailable"),
			},
		},
	})
	for _, filename := range []string{"example.jar", "unidentified.jar"} {
		count := 0
		for _, warning := range result.Warnings {
			message := warning.Error()
			if !strings.Contains(message, "mods/"+filename+" is not managed by Lucy") {
				continue
			}
			count++
			if !strings.Contains(message, "provider hash lookup did not finish") ||
				!strings.Contains(message, "modrinth unavailable") {
				t.Errorf("warning for %s = %q, want the provider failure", filename, message)
			}
		}
		if count != 1 {
			t.Errorf("warnings = %v, want one unmanaged warning for %s", result.Warnings, filename)
		}
	}
	if got := len(result.Document.Server.Packages[catalog.EcosystemFabric]); got != 0 {
		t.Fatalf("manifest packages = %d, want none", got)
	}
}
