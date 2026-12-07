package install_test

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/mclucy/lucy/artifact"
	"github.com/mclucy/lucy/artifactstore"
	"github.com/mclucy/lucy/bootstrap"
	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/filetrack"
	"github.com/mclucy/lucy/install"
	"github.com/mclucy/lucy/internal/workspacewrite"
	"github.com/mclucy/lucy/linkmode"
	serverpkg "github.com/mclucy/lucy/server"
	"github.com/mclucy/lucy/serverregistry"
	"github.com/mclucy/lucy/upstream"
	versionpkg "github.com/mclucy/lucy/version"
	"go.yaml.in/yaml/v4"
)

// isolateInstallHome keeps Java selection and configuration reads inside the
// test process, so a developer's machine configuration cannot decide an
// in-process installation outcome.
func isolateInstallHome(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, "cache"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, "data"))
	t.Setenv("LOCALAPPDATA", filepath.Join(home, "appdata"))
}

func installTestRegistry(t *testing.T) *serverregistry.Registry {
	t.Helper()
	registry, err := serverregistry.New()
	if err != nil {
		t.Fatalf("server registry: %v", err)
	}
	return registry
}

func installTestWrite(t *testing.T, root, relative string, data []byte, mode os.FileMode) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(relative))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("create parent for %s: %v", relative, err)
	}
	if err := os.WriteFile(path, data, mode); err != nil {
		t.Fatalf("write %s: %v", relative, err)
	}
}

func installTestRead(t *testing.T, root, relative string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(relative)))
	if err != nil {
		t.Fatalf("read %s: %v", relative, err)
	}
	return data
}

func installTestDigest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// installTestMaterializer writes injected bytes to a private directory and
// returns their path. Installation recomputes the digests, so the mapping must
// name every artifact the pipeline asks for.
func installTestMaterializer(t *testing.T, files map[string][]byte) artifact.Materializer {
	t.Helper()
	directory := t.TempDir()
	return func(_ context.Context, a *catalog.Artifact) (artifact.MaterializedFile, error) {
		data, ok := files[a.Filename]
		if !ok {
			return artifact.MaterializedFile{}, fmt.Errorf("unexpected artifact %s", a.Filename)
		}
		path := filepath.Join(directory, a.Filename)
		if err := os.WriteFile(path, data, 0o644); err != nil {
			return artifact.MaterializedFile{}, err
		}
		return artifact.MaterializedFile{
			Path:   path,
			Hashes: map[string]string{"sha256": installTestDigest(data)},
		}, nil
	}
}

// installTestArtifacts returns one private artifact store for a test service,
// so no test touches the per-user store.
func installTestArtifacts(t *testing.T) func() (*artifactstore.Store, error) {
	t.Helper()
	store, err := artifactstore.OpenAt(t.TempDir())
	if err != nil {
		t.Fatalf("open test artifact store: %v", err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Errorf("close test artifact store: %v", err)
		}
	})
	return func() (*artifactstore.Store, error) { return store, nil }
}

func installTestService(t *testing.T) *install.Service {
	t.Helper()
	return install.NewService(install.Dependencies{
		Tracker:   filetrack.NewService(&http.Client{}, nil),
		Registry:  installTestRegistry(t),
		Link:      linkmode.Clone,
		Artifacts: installTestArtifacts(t),
	})
}

func installTestReceipt(t *testing.T, root string) map[string]string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, ".lucy", "install.yaml"))
	if err != nil {
		t.Fatalf("read installation receipt: %v", err)
	}
	var receipt struct {
		Version int `yaml:"version"`
		Entries []struct {
			Path   string `yaml:"path"`
			SHA256 string `yaml:"sha256"`
			Mode   uint32 `yaml:"mode"`
		} `yaml:"entries"`
	}
	if err := yaml.Load(raw, &receipt); err != nil {
		t.Fatalf("decode installation receipt: %v", err)
	}
	entries := make(map[string]string, len(receipt.Entries))
	for _, entry := range receipt.Entries {
		entries[entry.Path] = entry.SHA256
	}
	return entries
}

func installTestManifest(coreVersion string) *document.Manifest {
	return &document.Manifest{
		SchemaVersion: document.ManifestSchemaVersion,
		Name:          "test",
		Server: document.ManifestServer{
			Minecraft: "1.21.4",
			Directory: "server",
			Core: document.ManifestCore{
				Product:        serverpkg.ProductMinecraft,
				ProductVersion: versionpkg.Version(coreVersion),
			},
			Packages: map[catalog.Ecosystem]map[string]document.Requirement{},
		},
	}
}

// pipelineSource supplies the single server artifact the resolution test
// installs. Catalogue packages stay empty so the test exercises the
// source-driven pipeline without a provider or network.
type pipelineSource struct {
	core catalog.Artifact
}

func (s *pipelineSource) Candidates(
	context.Context,
	catalog.Provider,
	string,
	string,
	catalog.Ecosystem,
) ([]upstream.Candidate, error) {
	return nil, nil
}

func (s *pipelineSource) Metadata(context.Context, string, any) error {
	return fmt.Errorf("unexpected metadata request")
}

func (s *pipelineSource) ResolveServerProduct(
	_ context.Context,
	request upstream.ServerProductRequest,
	_ artifact.Materializer,
) (upstream.ServerProductResolution, error) {
	core := s.core
	core.Version = request.ProductVersion
	return upstream.ServerProductResolution{
		Minecraft:      request.Minecraft,
		Product:        request.Product,
		ProductVersion: request.ProductVersion,
		Artifact:       core,
		Bootstrap:      serverpkg.BootstrapMethodVanilla,
		JavaAdvisory:   21,
	}, nil
}

func TestResolveInstallUsesInjectedSourceAndArtifacts(t *testing.T) {
	isolateInstallHome(t)
	root := t.TempDir()
	core := []byte("resolved core bytes\n")
	manifest := installTestManifest("1.21.4")
	if err := document.ManifestFile(root).Write(manifest); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	manifestBytes := installTestRead(t, root, document.ManifestFilename)
	source := &pipelineSource{core: catalog.Artifact{
		Provider:  catalog.ProviderMojang,
		ProjectID: "minecraft",
		Version:   "1.21.4",
		Filename:  "server.jar",
		URL:       "https://example.invalid/server.jar",
		Hashes:    map[string]string{"sha256": installTestDigest(core)},
	}}
	tracker := filetrack.NewService(&http.Client{}, nil)
	service := install.NewService(install.Dependencies{
		Source:    source,
		Tracker:   tracker,
		Registry:  installTestRegistry(t),
		Link:      linkmode.Clone,
		Artifacts: installTestArtifacts(t),
	})
	materialize := installTestMaterializer(t, map[string][]byte{"server.jar": core})
	result, err := service.Sync(t.Context(), root, install.Converge{
		Basis: install.Basis{
			Manifest:    manifest,
			Acquisition: install.Acquisition{Materialize: materialize},
		},
	})
	if err != nil {
		t.Fatalf("Sync() error = %v", err)
	}
	if _, resolved := result.Outcome.(install.Resolved); !resolved {
		t.Fatalf("Sync() outcome = %T, want %T", result.Outcome, install.Resolved{})
	}
	if actual := installTestRead(t, root, "server/server.jar"); !bytes.Equal(actual, core) {
		t.Fatalf("server core = %q, want %q", actual, core)
	}
	lock, err := document.LockFile(root).Read()
	if err != nil {
		t.Fatalf("read resolved lock: %v", err)
	}
	if lock.Server.Product != serverpkg.ProductMinecraft || lock.Server.CoreVersion != "1.21.4" ||
		lock.Server.Artifact.Hashes["sha256"] != installTestDigest(core) {
		t.Fatalf("resolved lock = %+v", lock.Server)
	}
	entries := installTestReceipt(t, root)
	if entries["server/server.jar"] != installTestDigest(core) {
		t.Fatalf("receipt core entry = %q, want %q", entries["server/server.jar"], installTestDigest(core))
	}
	if !bytes.Equal(installTestRead(t, root, document.ManifestFilename), manifestBytes) {
		t.Fatal("resolution rewrote the manifest it did not publish")
	}
}

func TestLockedReplayInstallsEmptyWorkspaceWithoutRewritingIntent(t *testing.T) {
	isolateInstallHome(t)
	root := t.TempDir()
	core := []byte("replay core bytes\n")
	pkg := []byte("replay package bytes\n")

	manifest := installTestManifest("1.21.4")
	manifest.Server.Packages[catalog.EcosystemFabric] = map[string]document.Requirement{
		"modrinth:alpha": {Selector: "1.0.0"},
	}
	if err := document.ManifestFile(root).Write(manifest); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	fingerprint, err := manifest.Fingerprint()
	if err != nil {
		t.Fatalf("fingerprint manifest: %v", err)
	}
	lock := &document.Lock{
		SchemaVersion:       document.LockSchemaVersion,
		ManifestFingerprint: fingerprint,
		Server: document.LockedServer{
			Minecraft:   "1.21.4",
			Directory:   "server",
			Product:     serverpkg.ProductMinecraft,
			CoreVersion: "1.21.4",
			Artifact: catalog.Artifact{
				Provider: catalog.ProviderMojang,
				Version:  "1.21.4",
				Filename: "server.jar",
				URL:      "https://example.invalid/server.jar",
				Hashes:   map[string]string{"sha256": installTestDigest(core)},
			},
			Bootstrap: serverpkg.BootstrapMethodVanilla,
			Java:      document.LockedJava{Advisory: 21},
		},
		Packages: []document.Package{{
			Environment: serverpkg.EnvironmentServer,
			Ecosystem:   catalog.EcosystemFabric,
			Artifact: catalog.Artifact{
				Provider:  catalog.ProviderModrinth,
				ProjectID: "alpha",
				Version:   "1.0.0",
				Filename:  "alpha.jar",
				URL:       "https://example.invalid/alpha.jar",
				Hashes:    map[string]string{"sha256": installTestDigest(pkg)},
			},
			Binding: document.BindPackage([]document.RequirementBinding{{
				Reference:   "modrinth:alpha",
				Requirement: document.Requirement{Selector: "1.0.0"},
			}}, nil, document.DependencyDormant),
		}},
	}
	if err := document.LockFile(root).Write(lock); err != nil {
		t.Fatalf("write lock: %v", err)
	}
	manifestBytes := installTestRead(t, root, document.ManifestFilename)
	lockBytes := installTestRead(t, root, document.LockFilename)

	service := installTestService(t)
	materialize := installTestMaterializer(t, map[string][]byte{
		"server.jar": core,
		"alpha.jar":  pkg,
	})
	options := install.Converge{
		Basis: install.Basis{
			Manifest:    manifest,
			Previous:    lock,
			Acquisition: install.Acquisition{Offline: true, Materialize: materialize},
		},
		Locking: install.LockedRefused,
	}
	result, err := service.Sync(t.Context(), root, options)
	if err != nil {
		t.Fatalf("Sync() error = %v", err)
	}
	if _, replayed := result.Outcome.(install.Replayed); !replayed {
		t.Fatalf("Sync() outcome = %T, want %T", result.Outcome, install.Replayed{})
	}
	if result.PublishedLock || result.PublishedManifest {
		t.Fatalf("replay published documents: %+v", result)
	}
	if actual := installTestRead(t, root, "server/server.jar"); !bytes.Equal(actual, core) {
		t.Fatalf("server core = %q, want %q", actual, core)
	}
	if actual := installTestRead(t, root, "server/mods/alpha.jar"); !bytes.Equal(actual, pkg) {
		t.Fatalf("package = %q, want %q", actual, pkg)
	}
	entries := installTestReceipt(t, root)
	if entries["server/server.jar"] != installTestDigest(core) {
		t.Fatalf("receipt core entry = %q, want %q", entries["server/server.jar"], installTestDigest(core))
	}
	if entries["server/mods/alpha.jar"] != installTestDigest(pkg) {
		t.Fatalf("receipt package entry = %q, want %q", entries["server/mods/alpha.jar"], installTestDigest(pkg))
	}
	if !bytes.Equal(installTestRead(t, root, document.ManifestFilename), manifestBytes) {
		t.Fatal("install rewrote the manifest that drove the replay")
	}
	if !bytes.Equal(installTestRead(t, root, document.LockFilename), lockBytes) {
		t.Fatal("install resolved again instead of replaying the lock")
	}

	coreInfo, err := os.Stat(filepath.Join(root, "server", "server.jar"))
	if err != nil {
		t.Fatalf("stat installed core: %v", err)
	}
	again, err := service.Sync(t.Context(), root, options)
	if err != nil {
		t.Fatalf("second Sync() error = %v", err)
	}
	_, replayed := again.Outcome.(install.Replayed)
	if !replayed || again.Files.Created != 0 || again.Files.Replaced != 0 {
		t.Fatalf("a current installation reported changes: %+v", again)
	}
	info, err := os.Stat(filepath.Join(root, "server", "server.jar"))
	if err != nil {
		t.Fatalf("stat installed core: %v", err)
	}
	if !info.ModTime().Equal(coreInfo.ModTime()) {
		t.Fatal("a no-op replay touched the installed core")
	}
	if !bytes.Equal(installTestRead(t, root, document.ManifestFilename), manifestBytes) {
		t.Fatal("a no-op replay rewrote the manifest")
	}
	if !bytes.Equal(installTestRead(t, root, document.LockFilename), lockBytes) {
		t.Fatal("a no-op replay rewrote the lock")
	}
}

func TestExplicitAdoptionThenInstallReplacesOwnedRuntimeAndPreservesAmbientFiles(t *testing.T) {
	isolateInstallHome(t)
	root := t.TempDir()

	core := []byte("fabric loader core bytes\n")
	adoptedServerJar := installTestMiniVanillaJar(t, "1.21.4")
	serverInput := []byte("new server input bytes\n")
	ambient := []byte("ambient package bytes\n")
	extra := []byte("unmanaged note\n")
	loaderRel := "libraries/net/fabricmc/fabric-loader/0.16.9/fabric-loader-0.16.9.jar"
	installTestWrite(t, root, "server/mods/ambient.jar", ambient, 0o644)
	installTestWrite(t, root, "server/mods/extra.jar", extra, 0o644)
	if err := os.MkdirAll(filepath.Join(root, ".lucy"), 0o755); err != nil {
		t.Fatalf("create workspace state directory: %v", err)
	}

	manifest := installTestManifest("0.16.9")
	manifest.Server.Core.Product = serverpkg.ProductFabric
	manifest.Server.Packages[catalog.EcosystemFabric] = map[string]document.Requirement{
		"modrinth:ambient": {Selector: "1.0.0"},
	}
	if err := document.ManifestFile(root).Write(manifest); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	fingerprint, err := manifest.Fingerprint()
	if err != nil {
		t.Fatalf("fingerprint manifest: %v", err)
	}
	adopted := &document.Lock{
		SchemaVersion:       document.LockSchemaVersion,
		ManifestFingerprint: fingerprint,
		Server: document.LockedServer{
			Minecraft:   "1.21.4",
			Directory:   "server",
			Product:     serverpkg.ProductFabric,
			CoreVersion: "0.16.9",
			Artifact: catalog.Artifact{
				Provider:  catalog.ProviderFabric,
				ProjectID: "fabric-loader",
				Version:   "0.16.9",
				Filename:  "fabric-loader-0.16.9.jar",
				URL:       "https://example.invalid/fabric-loader-0.16.9.jar",
				Hashes:    map[string]string{"sha256": installTestDigest(core)},
			},
			Bootstrap: serverpkg.BootstrapMethodFabric,
			Inputs: []catalog.Artifact{{
				Provider:  catalog.ProviderMojang,
				ProjectID: "minecraft",
				Version:   "1.21.4",
				Filename:  "server.jar",
				URL:       "https://example.invalid/server.jar",
				Hashes:    map[string]string{"sha256": installTestDigest(adoptedServerJar)},
			}},
			Java: document.LockedJava{Advisory: 21},
		},
		Packages: []document.Package{{
			Environment: serverpkg.EnvironmentServer,
			Ecosystem:   catalog.EcosystemFabric,
			Artifact: catalog.Artifact{
				Provider:  catalog.ProviderModrinth,
				ProjectID: "ambient",
				Version:   "1.0.0",
				Filename:  "ambient.jar",
				URL:       "https://example.invalid/ambient.jar",
				Hashes:    map[string]string{"sha256": installTestDigest(ambient)},
			},
			Binding: document.BindPackage([]document.RequirementBinding{{
				Reference:   "modrinth:ambient",
				Requirement: document.Requirement{Selector: "1.0.0"},
			}}, nil, document.DependencyDormant),
		}},
	}
	sources := t.TempDir()
	installTestWrite(t, sources, "loader.jar", core, 0o644)
	installTestWrite(t, sources, "server.jar", adoptedServerJar, 0o644)
	if err := bootstrap.PrepareLocked(
		t.Context(), root, adopted.Server,
		filepath.Join(sources, "loader.jar"),
		[]string{filepath.Join(sources, "server.jar")},
		linkmode.Clone,
		"", nil, nil,
	); err != nil {
		t.Fatalf("prepare complete Fabric fixture: %v", err)
	}
	// Explicit adoption is the only path that grants ownership of the existing
	// upstream runtime and identified package. The fixture records the mode it
	// actually wrote, because adoption compares observed modes exactly.
	ambientPath := filepath.Join(root, "server", "mods", "ambient.jar")
	ambientInfo, err := os.Stat(ambientPath)
	if err != nil {
		t.Fatalf("stat adopted package: %v", err)
	}
	service := installTestService(t)
	writer, err := workspacewrite.Lock(root, nil)
	if err != nil {
		t.Fatalf("lock workspace: %v", err)
	}
	image, imageErr := service.RuntimeImage(t.Context(), root, adopted, install.Acquisition{
		Materialize: installTestMaterializer(t, map[string][]byte{
			"fabric-loader-0.16.9.jar": core,
			"server.jar":               adoptedServerJar,
		}),
	})
	if imageErr != nil {
		t.Fatalf("build runtime image: %v", errors.Join(imageErr, writer.Close()))
	}
	_, adoptErr := service.Sync(t.Context(), root, install.Adopt{
		Manifest:    manifest,
		Lock:        adopted,
		Runtime:     install.ClaimedImage{Outputs: image},
		PublishLock: true,
		Packages: []install.AdoptedPackage{{
			Path:           ambientPath,
			PackageID:      "modrinth:ambient",
			ExpectedSHA256: installTestDigest(ambient),
			ExpectedMode:   uint32(ambientInfo.Mode().Perm()),
		}},
	})
	if err := errors.Join(adoptErr, writer.Close()); err != nil {
		t.Fatalf("explicit adoption: %v", err)
	}
	unchanged, err := service.Sync(t.Context(), root, install.Converge{
		Basis: install.Basis{
			Manifest:    manifest,
			Previous:    adopted,
			Acquisition: install.Acquisition{Offline: true},
		},
		Locking: install.LockedRefused,
	})
	if err != nil {
		t.Fatalf("install after adoption: %v", err)
	}
	_, replayed := unchanged.Outcome.(install.Replayed)
	if !replayed ||
		unchanged.Files.Created != 0 || unchanged.Files.Replaced != 0 {
		t.Fatalf("explicit adoption did not establish a current installation: %+v", unchanged)
	}
	if slices.ContainsFunc(unchanged.Phases, func(phase install.Phase) bool {
		return phase.Name == "install"
	}) {
		t.Fatalf("install restaged the adopted runtime: %+v", unchanged.Phases)
	}

	// A later lock pins a new server input, so installation must replace the
	// owned runtime outputs while leaving ambient files alone.
	updated := *adopted
	updated.Server.Inputs = []catalog.Artifact{{
		Provider:  catalog.ProviderMojang,
		ProjectID: "minecraft",
		Version:   "1.21.4",
		Filename:  "server.jar",
		URL:       "https://example.invalid/server.jar",
		Hashes:    map[string]string{"sha256": installTestDigest(serverInput)},
	}}
	if err := document.LockFile(root).Write(&updated); err != nil {
		t.Fatalf("write updated lock: %v", err)
	}
	manifestBytes := installTestRead(t, root, document.ManifestFilename)
	lockBytes := installTestRead(t, root, document.LockFilename)

	materialize := installTestMaterializer(t, map[string][]byte{
		"fabric-loader-0.16.9.jar": core,
		"server.jar":               serverInput,
		"ambient.jar":              ambient,
	})
	options := install.Converge{
		Basis: install.Basis{
			Manifest:    manifest,
			Previous:    &updated,
			Acquisition: install.Acquisition{Offline: true, Materialize: materialize},
		},
		Locking: install.LockedRefused,
	}
	result, err := service.Sync(t.Context(), root, options)
	if err != nil {
		t.Fatalf("Sync() error = %v", err)
	}
	if _, replayed := result.Outcome.(install.Replayed); !replayed {
		t.Fatalf("Sync() outcome = %T, want %T", result.Outcome, install.Replayed{})
	}

	launcher := installTestRead(t, root, "server/fabric-server-launch.jar")
	if !bytes.Equal(installTestRead(t, root, "server/server.jar"), serverInput) {
		t.Fatal("install did not replace the adopted payload it owns")
	}
	if !bytes.Equal(installTestRead(t, root, "server/mods/ambient.jar"), ambient) {
		t.Fatal("install rewrote an adopted package it locked")
	}
	if !bytes.Equal(installTestRead(t, root, "server/mods/extra.jar"), extra) {
		t.Fatal("install pruned an ambient package it never owned")
	}
	run, err := os.Stat(filepath.Join(root, "server", "run.sh"))
	if err != nil {
		t.Fatalf("stat generated launcher script: %v", err)
	}
	if runtime.GOOS != "windows" && run.Mode().Perm()&0o111 == 0 {
		t.Fatalf("generated launcher %s is not executable", run.Mode().Perm())
	}
	if _, err := os.Stat(filepath.Join(root, "server", loaderRel)); err != nil {
		t.Fatalf("generated loader library: %v", err)
	}
	entries := installTestReceipt(t, root)
	for path, want := range map[string]string{
		"server/server.jar":               installTestDigest(serverInput),
		"server/fabric-server-launch.jar": installTestDigest(launcher),
		"server/mods/ambient.jar":         installTestDigest(ambient),
	} {
		if entries[path] != want {
			t.Fatalf("receipt entry %s = %q, want %q", path, entries[path], want)
		}
	}
	if _, owned := entries["server/mods/extra.jar"]; owned {
		t.Fatal("receipt claimed an ambient package the installation never owned")
	}
	if !bytes.Equal(installTestRead(t, root, document.ManifestFilename), manifestBytes) {
		t.Fatal("adoption install rewrote the manifest")
	}
	if !bytes.Equal(installTestRead(t, root, document.LockFilename), lockBytes) {
		t.Fatal("adoption install rewrote the lock")
	}

	launcherInfo, err := os.Stat(filepath.Join(root, "server", "fabric-server-launch.jar"))
	if err != nil {
		t.Fatalf("stat generated launcher: %v", err)
	}
	again, err := service.Sync(t.Context(), root, options)
	if err != nil {
		t.Fatalf("second Sync() error = %v", err)
	}
	if again.Files.Created != 0 || again.Files.Replaced != 0 {
		t.Fatalf("reinstall adopted workspace reported changes: %+v", again)
	}
	current, err := os.Stat(filepath.Join(root, "server", "fabric-server-launch.jar"))
	if err != nil {
		t.Fatalf("stat regenerated launcher: %v", err)
	}
	if !current.ModTime().Equal(launcherInfo.ModTime()) {
		t.Fatal("reinstall regenerated the launcher it already owns")
	}
	if !bytes.Equal(installTestRead(t, root, "server/mods/extra.jar"), extra) {
		t.Fatal("reinstall removed the ambient package")
	}
}

func installTestMiniVanillaJar(t *testing.T, id string) []byte {
	t.Helper()
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	entry, err := writer.Create("version.json")
	if err != nil {
		t.Fatalf("create version.json: %v", err)
	}
	if _, err := entry.Write([]byte(`{"id":"` + id + `","name":"` + id + `"}`)); err != nil {
		t.Fatalf("write version.json: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("seal miniature jar: %v", err)
	}
	return buffer.Bytes()
}

func TestLockedRequirementChangesConvergeWorkspace(t *testing.T) {
	isolateInstallHome(t)
	root := t.TempDir()
	core := []byte("locked core bytes\n")
	alpha := []byte("locked alpha bytes\n")
	beta := []byte("locked beta bytes\n")
	manifest := installTestManifest("1.21.4")
	manifest.Server.Packages[catalog.EcosystemFabric] = map[string]document.Requirement{
		"modrinth:beta": {Selector: "1.0.0"},
	}
	if err := document.ManifestFile(root).Write(manifest); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	fingerprint, err := manifest.Fingerprint()
	if err != nil {
		t.Fatalf("fingerprint manifest: %v", err)
	}
	lock := &document.Lock{
		SchemaVersion:       document.LockSchemaVersion,
		ManifestFingerprint: fingerprint,
		Server: document.LockedServer{
			Minecraft:   "1.21.4",
			Directory:   "server",
			Product:     serverpkg.ProductMinecraft,
			CoreVersion: "1.21.4",
			Artifact: catalog.Artifact{
				Provider: catalog.ProviderMojang,
				Version:  "1.21.4",
				Filename: "server.jar",
				URL:      "https://example.invalid/server.jar",
				Hashes:   map[string]string{"sha256": installTestDigest(core)},
			},
			Bootstrap: serverpkg.BootstrapMethodVanilla,
			Java:      document.LockedJava{Advisory: 21},
		},
		Packages: []document.Package{
			{
				Environment: serverpkg.EnvironmentServer,
				Ecosystem:   catalog.EcosystemFabric,
				Artifact: catalog.Artifact{
					Provider:  catalog.ProviderModrinth,
					ProjectID: "alpha",
					Version:   "1.0.0",
					Filename:  "alpha.jar",
					URL:       "https://example.invalid/alpha.jar",
					Hashes:    map[string]string{"sha256": installTestDigest(alpha)},
				},
			},
			{
				Environment: serverpkg.EnvironmentServer,
				Ecosystem:   catalog.EcosystemFabric,
				Artifact: catalog.Artifact{
					Provider:  catalog.ProviderModrinth,
					ProjectID: "beta",
					Version:   "1.0.0",
					Filename:  "beta.jar",
					URL:       "https://example.invalid/beta.jar",
					Hashes:    map[string]string{"sha256": installTestDigest(beta)},
				},
				Binding: document.BindPackage([]document.RequirementBinding{{
					Reference:   "modrinth:beta",
					Requirement: document.Requirement{Selector: "1.0.0"},
				}}, nil, document.DependencyDormant),
			},
		},
	}
	if err := document.LockFile(root).Write(lock); err != nil {
		t.Fatalf("write initial lock: %v", err)
	}
	added := installTestManifest("1.21.4")
	added.Server.Packages[catalog.EcosystemFabric] = map[string]document.Requirement{
		"modrinth:alpha": {Selector: "1.0.0"},
		"modrinth:beta":  {Selector: "1.0.0"},
	}
	service := installTestService(t)
	options := install.Converge{
		Basis: install.Basis{
			Manifest: added,
			Previous: lock,
			Acquisition: install.Acquisition{Offline: true, Materialize: installTestMaterializer(t, map[string][]byte{
				"server.jar": core,
				"alpha.jar":  alpha,
				"beta.jar":   beta,
			})},
		},
		Locking:           install.LockedRefused,
		RequirementChange: true,
		PublishManifest:   true,
	}
	if _, err := service.Sync(t.Context(), root, options); err != nil {
		t.Fatalf("add locked requirement: %v", err)
	}
	if actual := installTestRead(t, root, "server/mods/alpha.jar"); !bytes.Equal(actual, alpha) {
		t.Fatalf("added package bytes = %q, want %q", actual, alpha)
	}
	declared, err := document.ManifestFile(root).Read()
	if err != nil {
		t.Fatalf("read added declaration: %v", err)
	}
	if requirement, ok := declared.Server.Packages[catalog.EcosystemFabric]["modrinth:alpha"]; !ok || requirement.State == document.RequirementDisabled {
		t.Fatal("added package has no enabled declaration")
	}
	locked, err := document.LockFile(root).Read()
	if err != nil {
		t.Fatalf("read added lock: %v", err)
	}
	bound := false
	for _, pkg := range locked.Packages {
		if pkg.ProjectID != "alpha" {
			continue
		}
		for _, requirement := range pkg.Requirements() {
			if requirement.Reference == "modrinth:alpha" && (requirement.State == document.RequirementEnabled) {
				bound = true
			}
		}
	}
	if !bound {
		t.Fatal("published lock did not bind the added requirement")
	}
	if entry := installTestReceipt(t, root)["server/mods/alpha.jar"]; entry != installTestDigest(alpha) {
		t.Fatalf("added package receipt digest = %q", entry)
	}
	removed := installTestManifest("1.21.4")
	removed.Server.Packages[catalog.EcosystemFabric] = map[string]document.Requirement{
		"modrinth:beta": {Selector: "1.0.0"},
	}
	options.Basis.Manifest = removed
	options.Basis.Previous = locked
	if _, err := service.Sync(t.Context(), root, options); err != nil {
		t.Fatalf("remove locked requirement: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "server", "mods", "alpha.jar")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("removed package still exists: %v", err)
	}
	declared, err = document.ManifestFile(root).Read()
	if err != nil {
		t.Fatalf("read removed declaration: %v", err)
	}
	if _, ok := declared.Server.Packages[catalog.EcosystemFabric]["modrinth:alpha"]; ok {
		t.Fatal("removed package remains declared")
	}
	locked, err = document.LockFile(root).Read()
	if err != nil {
		t.Fatalf("read removed lock: %v", err)
	}
	if len(locked.Packages) != 1 || locked.Packages[0].ProjectID != "beta" {
		t.Fatalf("retained package pins = %+v, want only beta", locked.Packages)
	}
	entries := installTestReceipt(t, root)
	if _, owned := entries["server/mods/alpha.jar"]; owned {
		t.Fatal("receipt still owns the removed package")
	}
	for relative, want := range map[string][]byte{
		"server/server.jar":    core,
		"server/mods/beta.jar": beta,
	} {
		if actual := installTestRead(t, root, relative); !bytes.Equal(actual, want) {
			t.Fatalf("retained bytes at %s = %q, want %q", relative, actual, want)
		}
		if entries[relative] != installTestDigest(want) {
			t.Fatalf("retained receipt digest at %s = %q", relative, entries[relative])
		}
	}
}
