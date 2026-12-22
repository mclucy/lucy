package importpack

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/mclucy/lucy/cache"
	"github.com/mclucy/lucy/server"
)

func writeZip(t *testing.T, files map[string]string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "source.zip")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	writer := zip.NewWriter(file)
	for name, content := range files {
		entry, err := writer.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

// inspectPlan reads a source's declarative plan without materializing it.
func inspectPlan(t *testing.T, path string) (*Result, error) {
	t.Helper()
	a, err := openArchive(t.Context(), path)
	if err != nil {
		return nil, err
	}
	defer a.file.Close()
	lay, err := buildLayout(a)
	if err != nil {
		return nil, err
	}
	return &lay.result, nil
}

func writeTarball(t *testing.T, files map[string]string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "source.tar.gz")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(file)
	writer := tar.NewWriter(gz)
	for name, content := range files {
		if err := writer.WriteHeader(&tar.Header{
			Name: name,
			Mode: 0o644,
			Size: int64(len(content)),
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := writer.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestInspectMrpackMapsServerFilesAndLoader(t *testing.T) {
	index := `{
  "formatVersion": 1,
  "game": "minecraft",
  "versionId": "1.2.3",
  "name": "Example Pack",
  "files": [
    {"path":"mods/server.jar","hashes":{"sha512":"00000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000"},"env":{"client":"required","server":"required"},"downloads":["https://example.invalid/server.jar"],"fileSize":10},
    {"path":"mods/optional.jar","hashes":{"sha512":"00000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000"},"env":{"client":"required","server":"optional"},"downloads":["https://example.invalid/optional.jar"],"fileSize":20},
    {"path":"mods/client.jar","hashes":{"sha512":"00000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000"},"env":{"client":"required","server":"unsupported"},"downloads":[],"fileSize":30}
  ],
  "dependencies": {"minecraft":"1.21.4","fabric-loader":"0.16.9"}
}`
	path := writeZip(t, map[string]string{"modrinth.index.json": index})
	plan, err := inspectPlan(t, path)
	if err != nil {
		t.Fatalf("inspectPlan: %v", err)
	}
	if _, ok := plan.Source.(Mrpack); !ok || plan.Minecraft != "1.21.4" ||
		plan.Product != server.ProductFabric || plan.CoreVersion != "0.16.9" {
		t.Fatalf("plan = %+v", plan)
	}
	if plan.ServerFiles != 2 || plan.SkippedClient != 1 || plan.Bytes != 30 {
		t.Fatalf("counts = %+v", plan)
	}
}

func TestInspectRejectsClientPackAndLauncher(t *testing.T) {
	t.Run("client pack", func(t *testing.T) {
		path := writeZip(t, map[string]string{
			"manifest.json":      `{"manifestType":"minecraftModpack"}`,
			"overrides/config/a": "a",
			"overrides/config/b": "b",
		})
		_, err := inspectPlan(t, path)
		var formatErr *FormatError
		if !asFormatError(err, &formatErr) || formatErr.Kind != RejectionClientPack {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("launcher", func(t *testing.T) {
		path := writeZip(t, map[string]string{"mmc-pack.json": "{}", "minecraft/mods/a.jar": "x"})
		_, err := inspectPlan(t, path)
		var formatErr *FormatError
		if !asFormatError(err, &formatErr) || formatErr.Kind != RejectionLauncherInstance {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestCheckDestPathRejectsWorkspaceDocuments(t *testing.T) {
	for _, rel := range []string{
		"lucy.yaml",
		"LUCY-LOCK.YAML",
		"Lucy.Yaml",
		"lucy.yaml/child",
		"Lucy-Lock.Yaml/child",
	} {
		err := checkDestPath(rel)
		if !errors.Is(err, ErrUnsafeEntry) {
			t.Errorf("checkDestPath(%q) = %v, want ErrUnsafeEntry", rel, err)
		}
	}
	for _, rel := range []string{
		"backup/lucy.yaml",
		"mods/lucy-lock.yaml",
		"lucy.yaml.txt",
	} {
		if err := checkDestPath(rel); err != nil {
			t.Errorf("checkDestPath(%q) = %v, want nil", rel, err)
		}
	}
}

func TestInspectRejectsWorkspaceDocumentAtRoot(t *testing.T) {
	path := writeZip(t, map[string]string{
		"lucy.yaml":         "name: server\n",
		"server.properties": "level-name=world\n",
	})
	_, err := inspectPlan(t, path)
	if !errors.Is(err, ErrUnsafeEntry) {
		t.Fatalf("inspectPlan error = %v, want ErrUnsafeEntry", err)
	}
}

func TestMaterializeTreeRejectsTraversalAndCaseCollision(t *testing.T) {
	tests := []struct {
		name  string
		files map[string]string
		want  error
	}{
		{"traversal", map[string]string{"../evil": "x"}, ErrUnsafeEntry},
		{"absolute", map[string]string{"/etc/evil": "x"}, ErrUnsafeEntry},
		{"collision", map[string]string{"mods/A.jar": "a", "mods/a.jar": "b"}, ErrUnsafeEntry},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := writeZip(t, tt.files)
			dest := t.TempDir()
			_, err := Materialize(context.Background(), path, dest, nil, nil)
			if !errors.Is(err, tt.want) {
				t.Fatalf("err = %v, want error matching %v", err, tt.want)
			}
			if _, statErr := os.Stat(filepath.Join(filepath.Dir(dest), "evil")); statErr == nil {
				t.Fatal("traversal wrote outside destination")
			}
		})
	}
}

func TestMaterializeTreeFlattensSingleRoot(t *testing.T) {
	path := writeZip(t, map[string]string{
		"pack/server.properties": "online-mode=false\n",
		"pack/mods/example.jar":  "jar",
	})
	dest := t.TempDir()
	result, err := Materialize(context.Background(), path, dest, nil, nil)
	if err != nil {
		t.Fatalf("Materialize: %v", err)
	}
	if _, ok := result.Source.(ServerTree); !ok || result.ServerFiles != 2 {
		t.Fatalf("result = %+v", result)
	}
	if _, err := os.Stat(filepath.Join(dest, "server.properties")); err != nil {
		t.Fatalf("flattened server.properties: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dest, "pack")); !os.IsNotExist(err) {
		t.Fatalf("wrapper directory remains: %v", err)
	}
}

// TestMaterializeKeepsServerRootWrapper checks that a lone top-level folder
// that is itself a server root keeps its name, while a folder that only holds
// a server root is removed.
func TestMaterializeKeepsServerRootWrapper(t *testing.T) {
	tests := []struct {
		name  string
		files map[string]string
		want  []string
		gone  []string
	}{
		{
			name:  "mods folder of jars",
			files: map[string]string{"mods/a.jar": "a", "mods/b.jar": "b"},
			want:  []string{"mods/a.jar", "mods/b.jar"},
			gone:  []string{"a.jar"},
		},
		{
			name:  "plugins folder of jars",
			files: map[string]string{"plugins/a.jar": "a"},
			want:  []string{"plugins/a.jar"},
			gone:  []string{"a.jar"},
		},
		{
			name: "config wrapper holding a server root",
			files: map[string]string{
				"config/server.properties": "online-mode=false\n",
				"config/mods/a.jar":        "a",
			},
			want: []string{"server.properties", "mods/a.jar"},
			gone: []string{"config/server.properties"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dest := t.TempDir()
			result, err := Materialize(
				context.Background(),
				writeZip(t, tt.files),
				dest,
				nil,
				nil,
			)
			if err != nil {
				t.Fatalf("Materialize: %v", err)
			}
			if _, ok := result.Source.(ServerTree); !ok {
				t.Fatalf("source = %T, want ServerTree", result.Source)
			}
			for _, rel := range tt.want {
				if _, err := os.Stat(filepath.Join(dest, filepath.FromSlash(rel))); err != nil {
					t.Errorf("%s: %v", rel, err)
				}
			}
			for _, rel := range tt.gone {
				if _, err := os.Stat(filepath.Join(dest, filepath.FromSlash(rel))); !os.IsNotExist(err) {
					t.Errorf("%s should not exist", rel)
				}
			}
		})
	}
}

func TestMaterializeTarball(t *testing.T) {
	path := writeTarball(t, map[string]string{
		"root/server.properties": "online-mode=false\n",
		"root/mods/a.jar":        "jar",
	})
	dest := t.TempDir()
	result, err := Materialize(context.Background(), path, dest, nil, nil)
	if err != nil {
		t.Fatalf("Materialize: %v", err)
	}
	if result.ServerFiles != 2 {
		t.Fatalf("ServerFiles = %d, want 2", result.ServerFiles)
	}
	if _, err := os.Stat(filepath.Join(dest, "server.properties")); err != nil {
		t.Fatal(err)
	}
}

func TestMaterializeMrpackSkipsClientAndAppliesServerOverrides(t *testing.T) {
	index := `{
  "formatVersion": 1,
  "game": "minecraft",
  "versionId": "1",
  "name": "Pack",
  "files": [
    {"path":"mods/client.jar","hashes":{"sha512":"00000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000"},"env":{"client":"required","server":"unsupported"},"downloads":[]}
  ],
  "dependencies": {"minecraft":"1.21.4","neoforge":"21.1.80"}
}`
	path := writeZip(t, map[string]string{
		"modrinth.index.json":                  index,
		"overrides/config/example.toml":        "shared",
		"server-overrides/config/example.toml": "server",
	})
	dest := t.TempDir()
	result, err := Materialize(context.Background(), path, dest, nil, nil)
	if err != nil {
		t.Fatalf("Materialize: %v", err)
	}
	if result.Product != server.ProductNeoForge || result.CoreVersion != "21.1.80" {
		t.Fatalf("plan = %+v", result)
	}
	if len(result.Skipped) != 1 || result.Skipped[0] != "mods/client.jar" {
		t.Fatalf("skipped = %v", result.Skipped)
	}
	data, err := os.ReadFile(filepath.Join(dest, "config", "example.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "server" {
		t.Fatalf("override = %q, want server", data)
	}
	if result.Overrides != 1 {
		t.Fatalf("overrides = %d, want 1", result.Overrides)
	}
}

func TestInspectRejectsPlainText(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(path, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := inspectPlan(t, path)
	var formatErr *FormatError
	if !asFormatError(err, &formatErr) {
		t.Fatalf("err = %v, want FormatError", err)
	}
}

func asFormatError(err error, target **FormatError) bool {
	for err != nil {
		if typed, ok := err.(*FormatError); ok {
			*target = typed
			return true
		}
		unwrapper, ok := err.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		err = unwrapper.Unwrap()
	}
	return false
}

func TestTarScanHonorsContextCancellation(t *testing.T) {
	path := writeTarball(t, map[string]string{"a.txt": "a", "b.txt": "b"})

	cancelled, cancelNow := context.WithCancel(t.Context())
	cancelNow()
	if _, err := openArchive(cancelled, path); !errors.Is(err, context.Canceled) {
		t.Fatalf("openArchive error = %v, want context.Canceled", err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	a, err := openArchive(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer a.file.Close()
	calls := 0
	err = a.visit(ctx, false, func(_ entry, _ io.Reader) error {
		calls++
		cancel()
		return nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("visit error = %v, want context.Canceled", err)
	}
	if calls != 1 {
		t.Fatalf("visit callbacks = %d, want 1 after cancellation", calls)
	}
}

func newImportCache(t *testing.T) *cache.Client {
	t.Helper()
	client := cache.New(
		filepath.Join(t.TempDir(), "cache"),
		cache.DefaultCacheConfig(),
		http.DefaultClient,
		nil,
	)
	t.Cleanup(func() { _ = client.Close() })
	return client
}

// mrpackDownload returns an index download that expects payload's SHA-512.
func mrpackDownload(rel string, payload []byte, urls ...string) *item {
	sum := sha512.Sum512(payload)
	return &item{
		rel:  rel,
		mode: 0o644,
		size: int64(len(payload)),
		download: &mrpackFile{
			urls:      urls,
			algorithm: cache.HashSHA512,
			digest:    hex.EncodeToString(sum[:]),
		},
	}
}

func TestFetchTriesAnotherMirrorAfterTruncatedResponse(t *testing.T) {
	var mirrorHits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/truncated":
			w.Header().Set("Content-Length", "8")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("partial"))
		case "/mirror":
			mirrorHits.Add(1)
			_, _ = w.Write([]byte("x"))
		}
	}))
	defer srv.Close()

	m, err := newMaterializer(t.Context(), t.TempDir(), newImportCache(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer m.cleanup()
	if err := m.ensureStage(); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(m.dest, "mods"), dirMode); err != nil {
		t.Fatal(err)
	}
	download := mrpackDownload(
		"mods/mirror.jar",
		[]byte("x"),
		srv.URL+"/truncated",
		srv.URL+"/mirror",
	)
	if err := m.fetch(t.Context(), download, 0); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(m.dest, download.rel))
	if err != nil || string(data) != "x" || mirrorHits.Load() != 1 {
		t.Fatalf("verified mirror file = %q, error = %v, mirror requests = %d", data, err, mirrorHits.Load())
	}
}
