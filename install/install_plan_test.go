package install

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/internal/workspacewrite"
	"github.com/mclucy/lucy/receipt"
	serverpkg "github.com/mclucy/lucy/server"
	versionpkg "github.com/mclucy/lucy/version"
)

func testWorkspace(t *testing.T) (string, *document.Manifest, *document.Lock) {
	t.Helper()
	root := t.TempDir()
	d := &document.Manifest{
		SchemaVersion: document.ManifestSchemaVersion,
		Server: document.ManifestServer{
			Minecraft: versionpkg.Version("1.21.4"),
			Directory: ".",
			Core: document.ManifestCore{
				Product:        serverpkg.ProductFabric,
				ProductVersion: versionpkg.Version("0.16.9"),
			},
			Packages: map[catalog.Ecosystem]map[string]document.Requirement{},
		},
	}
	if err := document.ManifestFile(root).Write(d); err != nil {
		t.Fatalf("manifest.Write() error = %v", err)
	}
	fingerprint, err := d.Fingerprint()
	if err != nil {
		t.Fatalf("manifest.Fingerprint() error = %v", err)
	}
	lock := &document.Lock{
		SchemaVersion:       document.LockSchemaVersion,
		ManifestFingerprint: fingerprint,
		Server: document.LockedServer{
			Directory:   ".",
			Minecraft:   versionpkg.Version("1.21.4"),
			Product:     serverpkg.ProductFabric,
			CoreVersion: versionpkg.Version("0.16.9"),
			Bootstrap:   serverpkg.BootstrapMethodFabric,
			Artifact: catalog.Artifact{
				Version:  versionpkg.Version("0.16.9"),
				Filename: "fabric-loader-0.16.9.jar",
				Modules: []catalog.DescriptorModule{
					{ID: "fabricloader", Version: versionpkg.Version("0.16.9")},
				},
			},
			Java: document.LockedJava{Advisory: 21},
		},
		Packages: []document.Package{},
	}
	if err := document.LockFile(root).Write(lock); err != nil {
		t.Fatalf("lockfile.Write() error = %v", err)
	}
	return root, d, lock
}

func testInstallService(t *testing.T) *Service {
	t.Helper()
	return &Service{artifacts: adoptedTestArtifacts(t)}
}

func TestResolveReplaysUnchangedLock(t *testing.T) {
	root, d, lock := testWorkspace(t)
	holdWorkspaceLock(t, root)
	result, err := testInstallService(t).Sync(context.Background(), root, Resolve{
		Basis: Basis{Manifest: d, Previous: lock},
	})
	if err != nil {
		t.Fatalf("Sync() error = %v", err)
	}
	if _, replayed := result.Outcome.(Replayed); !replayed {
		t.Fatalf("Sync() outcome = %T, want %T", result.Outcome, Replayed{})
	}
	if result.PublishedLock {
		t.Fatal("Resolve() reported a lock publication for a replay")
	}
}

func TestPreflightRejectsExpectedManifestMismatch(t *testing.T) {
	root, d, lock := testWorkspace(t)
	holdWorkspaceLock(t, root)
	_, _, _, err := preflightLocked(
		root,
		d,
		lock,
		false,
		"sha256:not-the-manifest",
		"",
		nil,
	)
	if err == nil || !strings.Contains(err.Error(), "manifest changed") {
		t.Fatalf("preflightLocked() error = %v, want a manifest-change error", err)
	}
}

func TestPreflightRejectsExpectedLockMismatch(t *testing.T) {
	root, d, lock := testWorkspace(t)
	holdWorkspaceLock(t, root)
	_, _, _, err := preflightLocked(
		root,
		d,
		lock,
		false,
		"",
		"sha256:not-the-lock",
		nil,
	)
	if err == nil || !strings.Contains(err.Error(), "lock changed") {
		t.Fatalf("preflightLocked() error = %v, want a lock-change error", err)
	}
}

func TestPreflightAcceptsExpectedFingerprints(t *testing.T) {
	root, d, lock := testWorkspace(t)
	holdWorkspaceLock(t, root)
	manifestFingerprint, err := d.Fingerprint()
	if err != nil {
		t.Fatalf("manifest.Fingerprint() error = %v", err)
	}
	lockFingerprint, err := lock.Fingerprint()
	if err != nil {
		t.Fatalf("lockfile.Fingerprint() error = %v", err)
	}
	if _, _, _, err := preflightLocked(
		root,
		d,
		lock,
		false,
		manifestFingerprint,
		lockFingerprint,
		nil,
	); err != nil {
		t.Fatalf("preflightLocked() error = %v", err)
	}
}

// TestPlanFromResolutionUsesCapturedBase keeps the on-disk baseline distinct
// from intended publication edits, so ApplyPlan does not mistake the intended
// edit for drift. It also pins the checks ApplyPlan performs once against the
// already-decoded capture instead of storing duplicate fingerprints.
func TestPlanFromResolutionUsesCapturedBase(t *testing.T) {
	root, d, lock := testWorkspace(t)
	base, err := CaptureWorkspaceDocuments(root)
	if err != nil {
		t.Fatalf("CaptureWorkspaceDocuments() error = %v", err)
	}
	d.Server.Java = document.SelectJava(17, "")
	finalFingerprint, err := d.Fingerprint()
	if err != nil {
		t.Fatalf("manifest.Fingerprint() error = %v", err)
	}
	resolved := *lock
	resolved.ManifestFingerprint = finalFingerprint
	plan := Preview{
		Base:            base,
		Manifest:        d,
		Previous:        lock,
		Resolved:        &resolved,
		PublishManifest: true,
	}
	if err := checkBaseAt(t, root, plan); err != nil {
		t.Fatalf("checkBase() error = %v, want a plan the workspace satisfies", err)
	}
	if _, err := testInstallService(t).Sync(context.Background(), root, Preview{
		Manifest: d,
		Previous: lock,
		Resolved: &resolved,
	}); err == nil {
		t.Fatal("Sync() accepted a preview without a workspace capture")
	}
	stale := *lock
	stale.ManifestFingerprint = "sha256:stale"
	plan = Preview{
		Base:            base,
		Manifest:        d,
		Previous:        &stale,
		Resolved:        &resolved,
		PublishManifest: true,
	}
	documents, err := CaptureWorkspaceDocuments(root)
	if err != nil {
		t.Fatalf("CaptureWorkspaceDocuments() error = %v", err)
	}
	manifest, currentLock, err := documents.Decode()
	if err != nil {
		t.Fatalf("documents.Decode() error = %v", err)
	}
	if err := plan.checkBase(manifest, currentLock, documents); err == nil {
		t.Fatal("checkBase() accepted a previous lock that is not the captured base")
	}
}

func holdWorkspaceLock(t *testing.T, root string) {
	t.Helper()
	writer, err := workspacewrite.Lock(root, nil)
	if err != nil {
		t.Fatalf("workspacewrite.Lock() error = %v", err)
	}
	t.Cleanup(func() {
		if err := writer.Close(); err != nil {
			t.Errorf("writer.Close() error = %v", err)
		}
	})
}

func testPlanFixture(
	t *testing.T,
	root string,
	d *document.Manifest,
	lock *document.Lock,
) Preview {
	t.Helper()
	base, err := CaptureWorkspaceDocuments(root)
	if err != nil {
		t.Fatalf("CaptureWorkspaceDocuments() error = %v", err)
	}
	return Preview{
		Base:     base,
		Manifest: d,
		Previous: lock,
		Resolved: lock,
	}
}

// checkBaseAt captures the workspace the way ApplyPlan does, so the
// test exercises the same observation the plan check consumes.
func checkBaseAt(t *testing.T, root string, plan Preview) error {
	t.Helper()
	documents, err := CaptureWorkspaceDocuments(root)
	if err != nil {
		t.Fatalf("CaptureWorkspaceDocuments() error = %v", err)
	}
	manifest, lock, err := documents.Decode()
	if err != nil {
		t.Fatalf("documents.Decode() error = %v", err)
	}
	return plan.checkBase(manifest, lock, documents)
}

func TestPlanCheckBaseRejectsChanges(t *testing.T) {
	t.Run("unchanged", func(t *testing.T) {
		root, d, lock := testWorkspace(t)
		plan := testPlanFixture(t, root, d, lock)
		if err := checkBaseAt(t, root, plan); err != nil {
			t.Fatalf("checkBase() error = %v", err)
		}
	})

	for _, name := range []string{document.ManifestFilename, document.LockFilename} {
		t.Run(name+" comment changed", func(t *testing.T) {
			root, d, lock := testWorkspace(t)
			plan := testPlanFixture(t, root, d, lock)
			path := filepath.Join(root, name)
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, append(raw, "\n# edited after planning\n"...), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := checkBaseAt(t, root, plan); err == nil || !strings.Contains(err.Error(), name) {
				t.Fatalf("checkBase() error = %v, want a conflict for %s", err, name)
			}
		})
	}

	t.Run("manifest removed", func(t *testing.T) {
		root, d, lock := testWorkspace(t)
		plan := testPlanFixture(t, root, d, lock)
		if err := os.Remove(filepath.Join(root, document.ManifestFilename)); err != nil {
			t.Fatalf("remove manifest: %v", err)
		}
		if err := checkBaseAt(t, root, plan); err == nil {
			t.Fatal("checkBase() error = nil, want a manifest-disappeared error")
		}
	})

	t.Run("manifest appeared", func(t *testing.T) {
		root, d, lock := testWorkspace(t)
		if err := os.Remove(filepath.Join(root, document.ManifestFilename)); err != nil {
			t.Fatalf("remove manifest: %v", err)
		}
		plan := testPlanFixture(t, root, d, lock)
		if err := document.ManifestFile(root).Write(d); err != nil {
			t.Fatalf("manifest.Write() error = %v", err)
		}
		if err := checkBaseAt(t, root, plan); err == nil {
			t.Fatal("checkBase() error = nil, want a manifest-appeared error")
		}
	})

	t.Run("lock removed", func(t *testing.T) {
		root, d, lock := testWorkspace(t)
		plan := testPlanFixture(t, root, d, lock)
		if err := os.Remove(filepath.Join(root, document.LockFilename)); err != nil {
			t.Fatalf("remove lock: %v", err)
		}
		if err := checkBaseAt(t, root, plan); err == nil {
			t.Fatal("checkBase() error = nil, want a lock-disappeared error")
		}
	})

	t.Run("receipt changed", func(t *testing.T) {
		root, d, lock := testWorkspace(t)
		path := filepath.Join(root, filepath.FromSlash(receipt.Filename))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("create receipt directory: %v", err)
		}
		if err := os.WriteFile(path, []byte("first"), 0o644); err != nil {
			t.Fatalf("write receipt: %v", err)
		}
		plan := testPlanFixture(t, root, d, lock)
		if err := os.WriteFile(path, []byte("second"), 0o644); err != nil {
			t.Fatalf("write receipt: %v", err)
		}
		if err := checkBaseAt(t, root, plan); err == nil {
			t.Fatal("checkBase() error = nil, want a receipt-change error")
		}
	})
}
