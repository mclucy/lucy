package cache

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestStageUsesCacheWhenEnabled(t *testing.T) {
	t.Parallel()
	client := installNetworkCache(t, DefaultCacheConfig())
	stage, err := client.newStage()
	if err != nil {
		t.Fatalf("create cache stage: %v", err)
	}
	if !stage.cacheable() {
		t.Fatal("enabled cache did not create a cacheable stage")
	}
	content := []byte("cached stage contents\n")
	if _, err := stage.Write(content); err != nil {
		t.Fatalf("write stage: %v", err)
	}
	object, err := stage.Seal()
	if err != nil {
		t.Fatalf("seal stage: %v", err)
	}
	if object.Digest.String() != testDigest(string(content)) {
		t.Fatalf("stage digest = %s", object.Digest)
	}
	if err := stage.Close(); err != nil {
		t.Fatalf("close stage: %v", err)
	}
}

func TestStageUsesTemporaryStoreWhenCacheIsDisabled(t *testing.T) {
	t.Parallel()
	client := New(
		filepath.Join(t.TempDir(), "cache"),
		Config{Enabled: false},
		nil,
		nil,
	)
	stage, err := client.newStage()
	if err != nil {
		t.Fatalf("create fallback stage: %v", err)
	}
	if stage.cacheable() {
		t.Fatal("fallback stage remained cacheable")
	}
	if stage.store == nil || stage.dir == "" {
		t.Fatal("fallback stage has no temporary store")
	}
	content := []byte("fallback download contents\n")
	if _, err := stage.Write(content); err != nil {
		t.Fatalf("write fallback stage: %v", err)
	}
	object, err := stage.Seal()
	if err != nil {
		t.Fatalf("seal fallback stage: %v", err)
	}
	if object.Digest.String() != testDigest(string(content)) {
		t.Fatalf("fallback stage digest = %s", object.Digest)
	}
	if object.Size != int64(len(content)) {
		t.Fatalf("fallback stage size = %d, want %d", object.Size, len(content))
	}
	directory := stage.dir
	if err := stage.Close(); err != nil {
		t.Fatalf("close fallback stage: %v", err)
	}
	if _, err := os.Stat(directory); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("fallback stage left %s behind: %v", directory, err)
	}
	if err := client.Close(); err != nil {
		t.Fatalf("close client: %v", err)
	}
}

func TestStageDegradePreservesWrittenPrefix(t *testing.T) {
	t.Parallel()
	root := filepath.Join(t.TempDir(), "cache")
	client := installNetworkCacheAt(t, root, DefaultCacheConfig())
	stage, err := client.newStage()
	if err != nil {
		t.Fatalf("create cache stage: %v", err)
	}
	if !stage.cacheable() {
		t.Fatal("enabled cache did not create a cacheable stage")
	}
	prefix := []byte("prefix written before the cache failed\n")
	suffix := []byte("suffix written after the cache failed\n")
	if _, err := stage.Write(prefix); err != nil {
		t.Fatalf("write prefix: %v", err)
	}
	if err := stage.degrade(); err != nil {
		t.Fatalf("degrade: %v", err)
	}
	if stage.cacheable() {
		t.Fatal("degraded stage remained cacheable")
	}
	if stage.store == nil {
		t.Fatal("degraded stage has no temporary store")
	}
	if _, err := stage.Write(suffix); err != nil {
		t.Fatalf("write suffix: %v", err)
	}
	object, err := stage.Seal()
	if err != nil {
		t.Fatalf("seal degraded stage: %v", err)
	}
	want := testDigest(string(append(append([]byte{}, prefix...), suffix...)))
	if object.Digest.String() != want {
		t.Fatalf("degraded stage digest = %s, want %s", object.Digest, want)
	}
	directory := stage.dir
	if err := stage.Close(); err != nil {
		t.Fatalf("close degraded stage: %v", err)
	}
	if _, err := os.Stat(directory); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("degraded stage left %s behind: %v", directory, err)
	}
}
