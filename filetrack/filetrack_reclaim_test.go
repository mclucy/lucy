package filetrack

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/mclucy/lucy/cas"
	"github.com/mclucy/lucy/internal/workspacewrite"
)

func writePendingJournal(t *testing.T, root string, journal workspacewrite.Journal) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(root, ".lucy"), 0o700); err != nil {
		t.Fatalf("create workspace state: %v", err)
	}
	if err := workspacewrite.PublishJournal(root, &journal); err != nil {
		t.Fatalf("write pending journal: %v", err)
	}
}

func behaviorDigestPresent(t *testing.T, data []byte) workspacewrite.Present {
	t.Helper()
	digest, err := cas.ParseDigest(behaviorDigest(data))
	if err != nil {
		t.Fatalf("parse digest: %v", err)
	}
	return workspacewrite.Present{Digest: digest, Mode: 0o644}
}

func TestReferencesIncludesPendingJournal(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	before := behaviorDigestPresent(t, []byte("before"))
	after := behaviorDigestPresent(t, []byte("after"))
	writePendingJournal(t, root, workspacewrite.Journal{
		Storage: workspacewrite.Objects{Root: ".lucy"},
		Entries: []workspacewrite.JournalEntry{{
			Path:   "a.txt",
			Before: before,
			Effect: workspacewrite.Replace{After: after},
		}},
	})
	files, err := os.OpenRoot(root)
	if err != nil {
		t.Fatalf("open workspace: %v", err)
	}
	defer files.Close()
	referenced, err := references(root, files)
	if err != nil {
		t.Fatalf("references: %v", err)
	}
	for _, digest := range []cas.Digest{before.Digest, after.Digest} {
		if _, ok := referenced[digest]; !ok {
			t.Fatalf("references lost %s", digest)
		}
	}
}

func TestReferencesFailsClosedOnUnreadableState(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		setup func(t *testing.T, root string)
	}{
		{
			name: "malformed journal",
			setup: func(t *testing.T, root string) {
				t.Helper()
				if err := os.MkdirAll(filepath.Join(root, ".lucy"), 0o700); err != nil {
					t.Fatalf("create workspace state: %v", err)
				}
				if err := os.WriteFile(
					filepath.Join(root, workspacewrite.JournalName),
					[]byte("{"),
					0o600,
				); err != nil {
					t.Fatalf("write malformed journal: %v", err)
				}
			},
		},
		{
			name: "malformed pending digest",
			setup: func(t *testing.T, root string) {
				t.Helper()
				if err := os.MkdirAll(filepath.Join(root, ".lucy"), 0o700); err != nil {
					t.Fatalf("create workspace state: %v", err)
				}
				if err := os.WriteFile(
					filepath.Join(root, workspacewrite.JournalName),
					[]byte("storage:\n  objects: .lucy\nentries:\n  - path: a.txt\n    before:\n      sha256: not-a-digest\n    after:\n      sha256: 00\n      mode: 420\n"),
					0o600,
				); err != nil {
					t.Fatalf("write malformed journal: %v", err)
				}
			},
		},
		{
			name: "malformed history",
			setup: func(t *testing.T, root string) {
				t.Helper()
				if err := os.MkdirAll(filepath.Join(root, ".lucy", "history"), 0o700); err != nil {
					t.Fatalf("create history directory: %v", err)
				}
				if err := os.WriteFile(
					filepath.Join(root, historyName),
					[]byte("{bad}\n"),
					0o600,
				); err != nil {
					t.Fatalf("write malformed history: %v", err)
				}
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			test.setup(t, root)
			files, err := os.OpenRoot(root)
			if err != nil {
				t.Fatalf("open workspace: %v", err)
			}
			defer files.Close()
			if _, err := references(root, files); err == nil {
				t.Fatal("references accepted an unknowable reference set")
			}
		})
	}
}

func TestReclaimObjectsKeepsReferencesAndExcludesOwnState(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	store, err := cas.New(filepath.Join(root, ".lucy"))
	if err != nil {
		t.Fatalf("open workspace store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	keep := []byte("referenced object")
	discard := []byte("unreferenced object")
	own := []byte("own working object")
	keepObject, err := store.Put(bytes.NewReader(keep), nil)
	if err != nil {
		t.Fatalf("store retained object: %v", err)
	}
	discardObject, err := store.Put(bytes.NewReader(discard), nil)
	if err != nil {
		t.Fatalf("store discarded object: %v", err)
	}
	ownObject, err := store.Put(bytes.NewReader(own), nil)
	if err != nil {
		t.Fatalf("store own object: %v", err)
	}
	writePendingJournal(t, root, workspacewrite.Journal{
		Storage: workspacewrite.Objects{Root: ".lucy"},
		Entries: []workspacewrite.JournalEntry{{
			Path:   "a.txt",
			Before: workspacewrite.Absent{},
			Effect: workspacewrite.Replace{After: workspacewrite.Present{
				Digest: keepObject.Digest,
				Mode:   0o644,
			}},
		}},
	})
	files, err := os.OpenRoot(root)
	if err != nil {
		t.Fatalf("open workspace: %v", err)
	}
	defer files.Close()

	reclaimed, err := reclaimObjects(root, files, store, map[cas.Digest]struct{}{
		ownObject.Digest: {},
	})
	if err != nil {
		t.Fatalf("reclaimObjects: %v", err)
	}
	if reclaimed.Objects != 1 || reclaimed.Bytes != int64(len(discard)) {
		t.Fatalf("reclaimed = %+v, want only the unreferenced object", reclaimed)
	}
	if _, err := store.Open(keepObject.Digest); err != nil {
		t.Fatalf("reclaimed a referenced object: %v", err)
	}
	if _, err := store.Open(discardObject.Digest); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("kept an unreferenced object: %v", err)
	}
	if _, err := store.Open(ownObject.Digest); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("kept an unreferenced own object: %v", err)
	}
}
