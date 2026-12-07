package cache

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mclucy/lucy/cas"
)

func TestCacheEvictionCountsSharedObjectsOnce(t *testing.T) {
	cfg := DefaultCacheConfig()
	cfg.DownloadMaxSize = 250
	h := installNetworkCache(t, cfg)
	shared := bytes.Repeat([]byte("shared"), 20)
	unique := bytes.Repeat([]byte("unique"), 20)
	newest := bytes.Repeat([]byte("newest"), 20)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/shared/"):
			_, _ = w.Write(shared)
		case r.URL.Path == "/unique":
			_, _ = w.Write(unique)
		case r.URL.Path == "/newest":
			_, _ = w.Write(newest)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)

	aliases := []string{
		server.URL + "/shared/a",
		server.URL + "/shared/b",
		server.URL + "/shared/c",
	}
	for i, alias := range aliases {
		if _, err := h.CachedGetBytes(
			context.Background(),
			alias,
			BytesRequestOptions{
				Kind: KindArtifact,
				TTL:  time.Duration(i+1) * time.Hour,
			},
		); err != nil {
			t.Fatalf("cache alias %s: %v", alias, err)
		}
	}
	uniqueURL := server.URL + "/unique"
	if _, err := h.CachedGetBytes(
		context.Background(),
		uniqueURL,
		BytesRequestOptions{Kind: KindArtifact, TTL: 5 * time.Hour},
	); err != nil {
		t.Fatalf("cache the unique entry: %v", err)
	}
	for _, alias := range aliases {
		hit, data, _, err := h.cache().getBytesContext(context.Background(), alias)
		if err != nil || !hit || !bytes.Equal(data, shared) {
			t.Fatalf("shared object within quota lost alias %s (hit=%v, err=%v, data=%q)", alias, hit, err, data)
		}
	}

	newestURL := server.URL + "/newest"
	if _, err := h.CachedGetBytes(
		context.Background(),
		newestURL,
		BytesRequestOptions{Kind: KindArtifact, TTL: 6 * time.Hour},
	); err != nil {
		t.Fatalf("cache the entry exceeding physical quota: %v", err)
	}
	for _, alias := range aliases {
		if hit, _, _, _, _ := h.cache().get(alias); hit {
			t.Fatalf("alias %s survived after its object was selected for eviction", alias)
		}
	}
	for _, test := range []struct {
		key  string
		data []byte
	}{{uniqueURL, unique}, {newestURL, newest}} {
		hit, data, _, err := h.cache().getBytesContext(context.Background(), test.key)
		if err != nil || !hit || !bytes.Equal(data, test.data) {
			t.Fatalf("retained object %s is unreadable (hit=%v, err=%v, data=%q)", test.key, hit, err, data)
		}
	}
	objects := cacheObjects(t, h)
	if len(objects) != 2 {
		t.Fatalf("cache store holds %d objects, want the two retained objects", len(objects))
	}
}

func TestCacheClearReportsUniqueObjectsAndKeepsProjectStore(t *testing.T) {
	fixture := newCacheFixture(t)
	h := installNetworkCache(t, DefaultCacheConfig())
	for _, url := range []string{
		fixture.duplicateURL("shared-a.jar"),
		fixture.duplicateURL("shared-b.jar"),
		fixture.artifactURL("unique.jar"),
		fixture.artifactURL("empty.jar"),
	} {
		result, err := h.CachedDownload(
			context.Background(), url, t.TempDir(), DownloadOptions{Kind: KindArtifact},
		)
		if err != nil {
			t.Fatalf("download %s: %v", url, err)
		}
		_ = result.File.Close()
	}
	if entries := h.All(); len(entries) != 4 {
		t.Fatalf("index holds %d entries, want 4", len(entries))
	}
	objects := cacheObjects(t, h)
	if len(objects) != 3 {
		t.Fatalf("cache store holds %d objects, want 3 including the empty blob", len(objects))
	}
	var uniqueBytes int64
	for _, object := range objects {
		uniqueBytes += object.Size
	}

	// A project-local store lives outside the cache root and is owned by the
	// workspace, so clearing the download cache must not reach it.
	projectRoot := t.TempDir()
	project, err := cas.New(filepath.Join(projectRoot, ".lucy"))
	if err != nil {
		t.Fatalf("open the project store: %v", err)
	}
	projectBytes := []byte("project tracked file bytes")
	object, err := project.Put(bytes.NewReader(projectBytes), nil)
	if err != nil {
		t.Fatalf("store project bytes: %v", err)
	}
	if err := project.Close(); err != nil {
		t.Fatalf("close the project store: %v", err)
	}
	if rel, err := filepath.Rel(h.cache().dir, projectRoot); err == nil &&
		!strings.HasPrefix(rel, "..") {
		t.Fatalf("project store %s lives inside the cache root %s", projectRoot, h.cache().dir)
	}

	report, err := h.ClearAll()
	if err != nil {
		t.Fatalf("clear the cache: %v", err)
	}
	if report.FileCount != len(objects) {
		t.Fatalf("clear removed %d files, want %d unique objects", report.FileCount, len(objects))
	}
	if report.TotalFreedSize != uniqueBytes {
		t.Fatalf(
			"clear freed %d bytes, want %d",
			report.TotalFreedSize,
			uniqueBytes,
		)
	}
	if entries := h.All(); len(entries) != 0 {
		t.Fatalf("index holds %d entries after clearing, want 0", len(entries))
	}
	if remaining := cacheObjects(t, h); len(remaining) != 0 {
		t.Fatalf("cache store holds %d objects after clearing, want 0", len(remaining))
	}

	reopened, err := cas.New(filepath.Join(projectRoot, ".lucy"))
	if err != nil {
		t.Fatalf("reopen the project store: %v", err)
	}
	defer reopened.Close()
	reader, err := reopened.Open(object.Digest)
	if err != nil {
		t.Fatalf("read the project object: %v", err)
	}
	data, err := io.ReadAll(reader)
	if closeErr := reader.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		t.Fatalf("read the project object: %v", err)
	}
	if !bytes.Equal(data, projectBytes) {
		t.Fatalf("project object holds %q, want %q", data, projectBytes)
	}
}
