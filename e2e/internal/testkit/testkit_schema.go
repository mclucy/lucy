//go:build e2e

package testkit

import (
	"bytes"
	"errors"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/mclucy/lucy/cmd"
	"github.com/mclucy/lucy/internal/cli"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

// ValidateJSON checks the output of an exited machine-mode command against the
// committed schema, not against the schema returned by the binary under test.
func ValidateJSON(t *testing.T, args []string, stdout, stderr []byte, runErr error) {
	t.Helper()
	path, machine := cmd.JSONInvocation(args)
	if !machine {
		return
	}
	data, other := stdout, stderr
	if runErr != nil {
		if _, exited := errors.AsType[*exec.ExitError](runErr); !exited {
			return
		}
		path, data, other = "_error", stderr, stdout
	}
	if len(other) != 0 {
		t.Fatalf("lucy %v: unexpected output on the other stream: %s", args, other)
	}
	value, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("lucy %v: invalid JSON: %v\n%s", args, err, data)
	}
	schema, err := jsonschema.NewCompiler().Compile(filepath.Join(
		RepoRoot(t), "internal", "cli", "schema", cli.SchemaFilename(path),
	))
	if err != nil {
		t.Fatalf("load %s JSON schema: %v", path, err)
	}
	if err := schema.Validate(value); err != nil {
		t.Fatalf("lucy %v: output violates the %s schema: %v\n%s", args, path, err, data)
	}
}
