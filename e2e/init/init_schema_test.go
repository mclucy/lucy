//go:build e2e

package init

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/mclucy/lucy/e2e/internal/testkit"
)

func TestJSONContracts(t *testing.T) {
	root := t.TempDir()
	runner := commandRunner{
		binary: testkit.Lucy(t),
		home:   filepath.Join(root, "home"),
	}
	for _, args := range [][]string{
		{"schema", "--json-compact"},
		{"schema", "status", "--json-compact"},
		{"schema", "--error", "--json-compact"},
		{"config", "create", "--json-compact"},
		{"config", "get", "--json-compact"},
		{"config", "get", "store", "--json-compact"},
		{"config", "get", "java.home", "--json-compact"},
	} {
		if _, _, err := runner.execute(t, root, args...); err != nil {
			t.Fatal(err)
		}
	}
	_, stderr, err := runner.execute(t, root, "status", "--from-lock", "--json-compact")
	if err == nil || !strings.Contains(stderr, "no lucy-lock.yaml to render") {
		t.Fatalf("status without a lock: %v\nstderr: %s", err, stderr)
	}
}
